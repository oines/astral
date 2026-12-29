package computers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/domain"
	"gopkg.in/yaml.v3"
)

const EnvironmentDiscoveryCapability = "environment.discover"

// Use a distinct method so a legacy peer can never silently scan its defaults
// when the host specified a different set of directories.
const customDiscoveryCapability = "environment.discover.custom"
const extendedDiscoveryCapability = "environment.discover.extend"

func discoveryMethod(options *schema.DiscoveryOptions) string {
	if options == nil {
		return EnvironmentDiscoveryCapability
	}
	if options.IncludeDefaults {
		return extendedDiscoveryCapability
	}
	return customDiscoveryCapability
}

const (
	maxDiscoveryFileBytes = 1 << 20
	maxDiscoveryReadBytes = 16 << 20
	maxDiscoveryEntries   = 8192
	maxDiscoveryDepth     = 32
)

type DiscoveredSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Scope       string `json:"scope"`
	SHA256      string `json:"sha256"`
}

type DiscoveryRoot struct {
	Path   string `json:"path"`
	Scope  string `json:"scope"`
	Status string `json:"status"`
}

type DiscoveryDocument struct {
	Path    string `json:"path,omitempty"`
	Status  string `json:"status"`
	Content string `json:"content,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

type DiscoveryIssue struct {
	Path    string `json:"path,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// EnvironmentDiscovery contains only facts read on the bound Computer. Missing
// roots are normal; partial/unsupported/unavailable states never imply emptiness.
type EnvironmentDiscovery struct {
	ComputerID string              `json:"computer_id,omitempty"`
	CWD        string              `json:"cwd,omitempty"`
	Status     string              `json:"status"`
	SkillRoots []DiscoveryRoot     `json:"skill_roots"`
	Skills     []DiscoveredSkill   `json:"skills"`
	AgentsMD   DiscoveryDocument   `json:"agents_md"`
	Guidance   []DiscoveryDocument `json:"guidance,omitempty"`
	Issues     []DiscoveryIssue    `json:"issues,omitempty"`
}

func UnavailableDiscovery(status, message string) EnvironmentDiscovery {
	return EnvironmentDiscovery{Status: status, SkillRoots: []DiscoveryRoot{}, Skills: []DiscoveredSkill{}, AgentsMD: DiscoveryDocument{Status: status}, Issues: []DiscoveryIssue{{Code: status, Message: message}}}
}

type environmentScanner struct {
	ctx     context.Context
	result  EnvironmentDiscovery
	entries int
	bytes   int
	managed *managedSkills
}

func (s *environmentScanner) guidance(path string) DiscoveryDocument {
	document := DiscoveryDocument{Path: path, Status: "missing"}
	if data, err := s.read(path); err == nil {
		document = DiscoveryDocument{Path: path, Status: "ok", Content: string(data), SHA256: fileDigest(data)}
	} else if !errors.Is(err, os.ErrNotExist) {
		document.Status = "unreadable"
		s.issue(path, "agents_unreadable", err.Error())
	}
	return document
}

func emptyDiscovery(b domain.ExecutionBinding) EnvironmentDiscovery {
	return EnvironmentDiscovery{ComputerID: b.ComputerID, CWD: b.CWD, Status: "ok",
		Skills: []DiscoveredSkill{}, SkillRoots: []DiscoveryRoot{}, AgentsMD: DiscoveryDocument{Status: "disabled"}}
}

func (s *environmentScanner) discover(home string, b domain.ExecutionBinding, includeManaged bool, options *schema.DiscoveryOptions) (EnvironmentDiscovery, error) {
	s.result = emptyDiscovery(b)
	if options != nil {
		if len(options.SkillRoots)+len(options.GuidanceFiles) > maxDiscoveryEntries {
			return EnvironmentDiscovery{}, domain.Invalid("too many discovery sources")
		}
		for _, paths := range [][]string{options.SkillRoots, options.GuidanceFiles} {
			for _, path := range paths {
				if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
					return EnvironmentDiscovery{}, domain.Invalid("discovery paths must be absolute on the target Computer")
				}
			}
		}
	}
	if options == nil || options.IncludeDefaults {
		// Only this exact file is workspace guidance. Never walk parents.
		s.result.AgentsMD = s.guidance(filepath.Join(b.CWD, "AGENTS.md"))
		s.scanRoot(DiscoveryRoot{Path: filepath.Join(home, ".agents", "skills"), Scope: "global", Status: "ok"})
		s.scanRoot(DiscoveryRoot{Path: filepath.Join(b.CWD, ".agents", "skills"), Scope: "workspace", Status: "ok"})
		if includeManaged && s.managed != nil {
			installed, err := s.managed.discoveryRoots(b.AgentID)
			if err != nil {
				s.issue(s.managed.root, "managed_skills_unavailable", err.Error())
			}
			for _, root := range installed {
				s.scanRoot(root)
			}
		}
		sort.Slice(s.result.Skills, func(i, j int) bool {
			a, b := s.result.Skills[i], s.result.Skills[j]
			if a.Scope != b.Scope {
				return a.Scope < b.Scope
			}
			if a.Name != b.Name {
				return a.Name < b.Name
			}
			return a.Path < b.Path
		})
	}
	if options != nil {
		for _, path := range options.GuidanceFiles {
			if err := s.ctx.Err(); err != nil {
				return EnvironmentDiscovery{}, err
			}
			if options.IncludeDefaults && filepath.Clean(path) == s.result.AgentsMD.Path {
				continue
			}
			s.result.Guidance = append(s.result.Guidance, s.guidance(path))
		}
		var defaults map[string]bool
		if options.IncludeDefaults && len(options.SkillRoots) > 0 {
			defaults = make(map[string]bool, len(s.result.SkillRoots))
			for _, root := range s.result.SkillRoots {
				defaults[root.Path] = true
			}
		}
		for _, path := range options.SkillRoots {
			if err := s.ctx.Err(); err != nil {
				return EnvironmentDiscovery{}, err
			}
			if defaults != nil && defaults[filepath.Clean(path)] {
				continue
			}
			s.scanRoot(DiscoveryRoot{Path: path, Scope: "host", Status: "ok"})
		}
	}
	if err := s.ctx.Err(); err != nil {
		return EnvironmentDiscovery{}, err
	}
	sort.Slice(s.result.Issues, func(i, j int) bool {
		a, b := s.result.Issues[i], s.result.Issues[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		return a.Message < b.Message
	})
	return s.result, nil
}

func (s *environmentScanner) scanRoot(root DiscoveryRoot) {
	before := len(s.result.Issues)
	var err error
	if root.Scope == builtinSkillScope {
		s.managed.builtinMu.RLock()
		defer s.managed.builtinMu.RUnlock()
		err = s.managed.directory(root.Path, false)
	} else if root.Scope == sharedSkillScope {
		s.managed.sharedMu.RLock()
		defer s.managed.sharedMu.RUnlock()
		err = s.managed.directory(root.Path, false)
	} else if info, statErr := os.Stat(root.Path); statErr != nil {
		err = statErr
	} else if !info.IsDir() {
		root.Status = "invalid"
		s.issue(root.Path, "root_invalid", "Skills root must be a directory.")
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		root.Status = "missing"
	case err != nil:
		root.Status = "unreadable"
		s.issue(root.Path, "root_unreadable", err.Error())
	case root.Status == "ok":
		s.walk(root.Path, root.Scope, 0, map[string]bool{})
		if len(s.result.Issues) > before {
			root.Status = "partial"
		}
	}
	s.result.SkillRoots = append(s.result.SkillRoots, root)
}

func (s *environmentScanner) issue(path, code, message string) {
	s.result.Status = "partial"
	s.result.Issues = append(s.result.Issues, DiscoveryIssue{Path: path, Code: code, Message: message})
}

func (s *environmentScanner) read(path string) ([]byte, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	return s.readFile(path, info)
}

func (s *environmentScanner) readFile(path string, info os.FileInfo) ([]byte, error) {
	if !info.Mode().IsRegular() {
		return nil, errors.New("discovery only reads regular files")
	}
	if info.Size() > maxDiscoveryFileBytes {
		return nil, errors.New("discovery file exceeds 1 MiB")
	}
	if s.bytes >= maxDiscoveryReadBytes {
		return nil, errors.New("discovery read limit exceeded")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxDiscoveryFileBytes+1))
	if err != nil {
		return nil, err
	}
	s.bytes += len(data)
	if len(data) > maxDiscoveryFileBytes || s.bytes > maxDiscoveryReadBytes {
		return nil, errors.New("discovery read limit exceeded")
	}
	if !utf8.Valid(data) {
		return nil, errors.New("discovery file must be UTF-8 text")
	}
	return data, nil
}

func (s *environmentScanner) walk(path, scope string, depth int, ancestors map[string]bool) {
	if s.ctx.Err() != nil {
		return
	}
	if depth > maxDiscoveryDepth || s.entries >= maxDiscoveryEntries || s.bytes >= maxDiscoveryReadBytes {
		s.issue(path, "scan_limit", "Skills discovery limit reached; catalog is incomplete.")
		return
	}
	s.entries++
	managed := scope == builtinSkillScope || scope == sharedSkillScope
	if managed {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			if err != nil {
				s.issue(path, "path_unreadable", err.Error())
			}
			return
		}
	} else {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			s.issue(path, "path_unreadable", err.Error())
			return
		}
		if s.managed != nil {
			if relative, err := filepath.Rel(s.managed.canonicalRoot, real); err == nil && filepath.IsLocal(relative) {
				return // Managed generations are only discovered through their selected roots.
			}
		}
		if ancestors[real] {
			s.issue(path, "symlink_cycle", "Skipped a cyclic skill directory link.")
			return
		}
		info, err := os.Stat(real)
		if err != nil {
			s.issue(path, "path_unreadable", err.Error())
			return
		}
		if !info.IsDir() {
			return
		}
		ancestors[real] = true
		defer delete(ancestors, real)
	}
	dir, err := os.Open(path)
	if err != nil {
		s.issue(path, "directory_unreadable", err.Error())
		return
	}
	children, readErr := dir.ReadDir(maxDiscoveryEntries - s.entries + 1)
	_ = dir.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		s.issue(path, "directory_unreadable", readErr.Error())
		return
	}
	if len(children) > maxDiscoveryEntries-s.entries {
		s.issue(path, "scan_limit", "Skills directory contains too many entries; catalog is incomplete.")
		return
	}
	s.entries += len(children)
	sort.Slice(children, func(i, j int) bool { return children[i].Name() < children[j].Name() })
	for _, child := range children {
		if child.Name() != "SKILL.md" {
			continue
		}
		skillPath := filepath.Join(path, child.Name())
		if managed && child.Type()&os.ModeSymlink != 0 {
			s.issue(skillPath, "skill_invalid", "Managed skill entry points must be ordinary files.")
			return
		}
		skill, code, err := s.readSkill(skillPath, scope)
		if err != nil {
			s.issue(skillPath, code, err.Error())
			return
		}
		s.result.Skills = append(s.result.Skills, skill)
		// A skill directory is a package. Its examples/assets are not other skills.
		return
	}
	if scope == sharedSkillScope {
		return // This root is a single shared package, not a category directory.
	}
	for _, child := range children {
		if child.IsDir() || !managed && child.Type()&os.ModeSymlink != 0 {
			if s.entries >= maxDiscoveryEntries || s.bytes >= maxDiscoveryReadBytes {
				s.issue(path, "scan_limit", "Skills discovery limit reached; catalog is incomplete.")
				break
			}
			s.walk(filepath.Join(path, child.Name()), scope, depth+1, ancestors)
		}
	}
}

func (s *environmentScanner) readSkill(path, scope string) (DiscoveredSkill, string, error) {
	skill := DiscoveredSkill{Path: path, Scope: scope}
	info, err := os.Stat(path)
	if err != nil {
		return skill, "skill_unreadable", err
	}
	key, cacheable := cacheableFileVersion(info)
	if cacheable && s.managed != nil {
		if cached, ok := s.managed.metadata.cachedFile(key); ok {
			s.bytes += int(info.Size())
			if s.bytes > maxDiscoveryReadBytes {
				return skill, "skill_unreadable", errors.New("discovery read limit exceeded")
			}
			skill.Name, skill.Description, skill.SHA256 = cached.name, cached.description, cached.digest
			return skill, "", nil
		}
	}
	data, err := s.readFile(path, info)
	if err != nil {
		return skill, "skill_unreadable", err
	}
	skill.SHA256 = fileDigest(data)
	if s.managed == nil {
		skill.Name, skill.Description, err = skillFrontmatter(data)
	} else {
		skill.Name, skill.Description, err = s.managed.metadata.frontmatter(skill.SHA256, data)
	}
	if err != nil {
		return skill, "skill_invalid", err
	}
	if cacheable && s.managed != nil {
		if after, statErr := os.Stat(path); statErr == nil && sameFileVersion(info, after) {
			s.managed.metadata.rememberFile(key, discoveredSkillMetadata{skill.Name, skill.Description, skill.SHA256})
		}
	}
	return skill, "", nil
}

func skillFrontmatter(data []byte) (string, string, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	first, rest, found := bytes.Cut(data, []byte{'\n'})
	if !found || !bytes.Equal(bytes.TrimSpace(first), []byte("---")) {
		return "", "", errors.New("SKILL.md needs YAML frontmatter with name and description")
	}
	body := rest
	for {
		line, next, found := bytes.Cut(rest, []byte{'\n'})
		marker := bytes.TrimSpace(line)
		if bytes.Equal(marker, []byte("---")) || bytes.Equal(marker, []byte("...")) {
			body = body[:len(body)-len(rest)]
			break
		}
		if !found {
			return "", "", errors.New("SKILL.md frontmatter is not closed")
		}
		rest = next
	}
	var metadata struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal(body, &metadata); err != nil {
		return "", "", fmt.Errorf("invalid skill frontmatter: %w", err)
	}
	name, description := strings.TrimSpace(metadata.Name), strings.TrimSpace(metadata.Description)
	if name == "" || description == "" {
		return "", "", errors.New("skill name and description must be non-empty")
	}
	return name, description, nil
}

func fileDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
