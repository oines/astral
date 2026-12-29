package computers_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/computers"
)

func TestDiscoveryRPCPinsAuthorizationAndDaemonBoot(t *testing.T) {
	s := fixture(t, 1)
	binding := s.bind(t, 0)
	if err := os.WriteFile(filepath.Join(binding.CWD, "AGENTS.md"), []byte("from the selected Computer"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := s.hub.Discover(s.ctx, binding)
	if err != nil || result.Status != "ok" || result.AgentsMD.Content != "from the selected Computer" || result.ComputerID != binding.ComputerID {
		t.Fatalf("discovery RPC: %+v, %v", result, err)
	}
	forged := binding
	forged.AgentID = "forged-agent"
	if _, err = s.hub.Discover(s.ctx, forged); err == nil {
		t.Fatal("discovery accepted a forged authorization")
	}
	replacement, err := computers.NewDaemon(t.TempDir(), s.daemons[0].Credentials)
	if err != nil {
		t.Fatal(err)
	}
	replacement.Hello.Home = t.TempDir()
	replacement.Hello.Capabilities = nil // An older daemon has no discovery RPC.
	s.daemons = append(s.daemons, replacement)
	go func() { _ = replacement.Connect(s.ctx) }()
	waitOnline(t, s, binding.ComputerID, replacement.Hello.BootID)
	if _, err = s.hub.Discover(s.ctx, binding); err == nil {
		t.Fatal("discovery silently rebound a stale boot")
	}
	binding = s.bind(t, 0)
	result, err = s.hub.Discover(s.ctx, binding)
	if err != nil || result.Status != "unsupported" || len(result.Skills) != 0 || result.AgentsMD.Content != "" {
		t.Fatalf("old daemon did not report unsupported: %+v, %v", result, err)
	}
	s.agent.AllowedComputers = nil
	if err = s.store.Save(s.ctx, "agents", &s.agent.Meta, &s.agent); err != nil {
		t.Fatal(err)
	}
	if _, err = s.hub.Discover(s.ctx, binding); err == nil {
		t.Fatal("discovery ignored revoked Agent access")
	}
}

func TestDiscoveryRPCWithManagedSkillsDisabled(t *testing.T) {
	s := fixture(t, 1)
	root, home := t.TempDir(), t.TempDir()
	localSkill := func(dir, name string) {
		t.Helper()
		path := filepath.Join(dir, name, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + name + "\ndescription: Test discovery.\n---\n"
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	builtin := filepath.Join(root, "skills", "astral-builtin")
	localSkill(builtin, "test-builtin")
	marker := strings.Repeat("a", 64)
	if err := os.WriteFile(filepath.Join(builtin, ".astral-builtin-digest"), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	// A machine previously synced with a managed workspace. Connecting to
	// a workspace with no managed Skills must neither scan nor remove them.
	localSkill(filepath.Join(root, "skills", "astral-shared-bots", s.agent.ID), "legacy-shared")
	localSkill(filepath.Join(home, ".agents", "skills"), "test-user")

	replacement, err := computers.NewDaemon(root, s.daemons[0].Credentials)
	if err != nil {
		t.Fatal(err)
	}
	replacement.Hello.Home = home
	s.daemons = append(s.daemons, replacement)
	go func() { _ = replacement.Connect(s.ctx) }()
	waitOnline(t, s, replacement.Credentials.ComputerID, replacement.Hello.BootID)

	binding := s.bind(t, 0)
	localSkill(filepath.Join(binding.CWD, ".agents", "skills"), "test-workspace")
	peer, err := s.hub.Peer(s.ctx, binding)
	if err != nil {
		t.Fatal(err)
	}
	var raw computers.EnvironmentDiscovery
	if err = peer.JSON(s.ctx, computers.EnvironmentDiscoveryCapability, computers.Call{Binding: binding}, &raw); err != nil ||
		len(raw.Skills) != 2 || len(raw.SkillRoots) != 2 {
		t.Fatalf("Daemon scanned dormant managed roots: %+v, %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(builtin, "test-builtin", "SKILL.md")); err != nil {
		t.Fatal("existing skills should be left intact", err)
	}
	result, err := s.hub.Discover(s.ctx, binding)
	if err != nil {
		t.Fatal(err)
	}
	var names, scopes []string
	for _, skill := range result.Skills {
		names = append(names, skill.Name)
	}
	for _, skillRoot := range result.SkillRoots {
		scopes = append(scopes, skillRoot.Scope)
	}
	slices.Sort(names)
	slices.Sort(scopes)
	if !slices.Equal(names, []string{"test-user", "test-workspace"}) ||
		!slices.Equal(scopes, []string{"global", "workspace"}) {
		t.Fatalf("discovery returned the wrong skills or roots: %+v", result)
	}
}

func TestDiscoveryOptionsReplaceDefaultsAndKeepSourceOrder(t *testing.T) {
	s := fixture(t, 1)
	binding := s.bind(t, 0)
	skill := func(dir, name string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "SKILL.md")
		if err := os.WriteFile(path, []byte("---\nname: "+name+"\ndescription: selected\n---\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	skill(filepath.Join(binding.CWD, ".agents", "skills", "ignored"), "ignored")
	skill(filepath.Join(s.daemons[0].Hello.Home, ".agents", "skills", "ignored"), "ignored")
	if err := os.WriteFile(filepath.Join(binding.CWD, "AGENTS.md"), []byte("ignored"), 0600); err != nil {
		t.Fatal(err)
	}
	roots := []string{t.TempDir(), t.TempDir()}
	paths := []string{skill(roots[0], "z"), skill(roots[1], "a")}
	guides := []string{filepath.Join(roots[0], "RULES.md"), filepath.Join(roots[1], "project.md")}
	for _, path := range guides {
		if err := os.WriteFile(path, []byte(filepath.Base(path)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := &schema.DiscoveryOptions{SkillRoots: roots, GuidanceFiles: guides}
	result, err := s.hub.DiscoverWithOptions(s.ctx, binding, opts)
	if err != nil || result.Status != "ok" || result.AgentsMD.Status != "disabled" || len(result.Skills) != 2 || len(result.Guidance) != 2 {
		t.Fatalf("unexpected custom discovery: %+v, %v", result, err)
	}
	for i, path := range paths {
		if result.Skills[i].Path != path || result.Skills[i].Scope != "host" || result.Guidance[i].Path != guides[i] || result.Guidance[i].Content != filepath.Base(guides[i]) {
			t.Fatalf("lost source order or provenance: %+v", result)
		}
	}

	extended := *opts
	extended.IncludeDefaults = true
	result, err = s.hub.DiscoverWithOptions(s.ctx, binding, &extended)
	if err != nil || len(result.Skills) != 4 || result.AgentsMD.Content != "ignored" || len(result.Guidance) != 2 {
		t.Fatalf("extended discovery lost a source: %+v %v", result, err)
	}
	// A legacy Daemon supports default discovery but cannot honor custom roots.
	legacy, err := computers.NewDaemon(t.TempDir(), s.daemons[0].Credentials)
	if err != nil {
		t.Fatal(err)
	}
	legacy.Hello.Home = t.TempDir()
	legacy.Hello.Capabilities = []string{computers.EnvironmentDiscoveryCapability}
	s.daemons = append(s.daemons, legacy)
	go func() { _ = legacy.Connect(s.ctx) }()
	waitOnline(t, s, binding.ComputerID, legacy.Hello.BootID)
	binding = s.bind(t, 0)
	result, err = s.hub.DiscoverWithOptions(s.ctx, binding, &extended)
	if err != nil || result.Status != "unsupported" {
		t.Fatalf("silently ignored an extension: %+v %v", result, err)
	}
	result, err = s.hub.DiscoverWithOptions(s.ctx, binding, opts)
	if err != nil || result.Status != "unsupported" || len(result.SkillRoots) != 0 {
		t.Fatalf("legacy Daemon must not fall back: %+v, %v", result, err)
	}
	result, err = s.hub.DiscoverWithOptions(s.ctx, binding, &schema.DiscoveryOptions{})
	if err != nil || result.Status != "ok" || result.AgentsMD.Status != "disabled" || len(result.SkillRoots) != 0 {
		t.Fatalf("disabled discovery should not need daemon support: %+v, %v", result, err)
	}
}
