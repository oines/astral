package harness

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/computers"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/modelbridge"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/search"
)

const environmentKind = "astral.environment"
const environmentSnapshotHeading = "Current Astral environment snapshot:"
const modelContextKind = "astral.model"

type environmentMetadata struct {
	Version            int                          `json:"version"`
	SessionID          string                       `json:"session_id,omitempty"`
	Fingerprint        string                       `json:"fingerprint"`
	CompactionID       string                       `json:"compaction_id,omitempty"`
	Model              modelbridge.ModelDescription `json:"model"`
	ComputerID         string                       `json:"computer_id,omitempty"`
	BootID             string                       `json:"boot_id,omitempty"`
	SkillHashes        map[string]string            `json:"skill_hashes,omitempty"`
	TemporaryComputers map[string]string            `json:"temporary_computers,omitempty"`
}

type modelContextMetadata struct {
	Version int                          `json:"version"`
	Model   modelbridge.ModelDescription `json:"model"`
}

type inspectContextKey struct{}

// InitializeSession is an explicit creation/binding operation. Reopening or
// inspecting history does not call it.
func (s *Service) InitializeSession(ctx context.Context, id string) error {
	r, err := s.openAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	defer r.mu.Unlock()
	var record domain.Session
	if err = s.Store.Get(ctx, "sessions", id, &record); err != nil {
		return err
	}
	if r.usesComputers() && record.ComputerID != "" && record.CWD == "" {
		var computer domain.Computer
		if err = s.Store.Get(ctx, "computers", record.ComputerID, &computer); err == nil && !computer.Revoked {
			if s.Hub.Status(computer).Online {
				if _, err = r.currentBinding(ctx); err != nil {
					return err
				}
			} else if s.options.DescribeComputer != nil {
				// Initialize the directory used by the UI without starting a
				// disconnected Computer. The Daemon validates it on first use.
				env, err := r.computerDefaults(ctx, record.ComputerID)
				if err != nil {
					return err
				}
				if cwd := env.DefaultCWD; cwd != "" {
					if err := validateDefaultCWD(computer, cwd); err != nil {
						return err
					}
					record.CWD = cwd
					if err := s.Store.Save(ctx, "sessions", &record.Meta, &record); err != nil {
						return err
					}
				}
			}
		}
	}
	return r.refreshEnvironment(ctx)
}

// collectContext returns passive changes at Core's request boundary. Model-only
// changes do not replace the Computer environment. After compaction, the full
// snapshot carries the effective model even if a prior notice was summarized.
func (r *runtime) collectContext(ctx context.Context, boundary core.ContextBoundary) ([]core.Message, error) {
	identity, err := r.identityContext(ctx, boundary)
	if err != nil {
		return nil, err
	}
	zone, location, err := r.service.Timezone.NameAndLocation(ctx)
	if err != nil {
		return nil, err
	}
	var environment []core.Message
	if r.usesComputers() || r.usesSearch() {
		environment, err = r.collectEnvironmentContext(ctx, boundary, zone)
	}
	if err != nil {
		return nil, err
	}
	batch := append(identity, environment...)
	if boundary.Reason == "boundary" || boundary.Reason == "after_compact" {
		var runID string
		// Snapshot deep-copies the last tool batch, including media. Prefer
		// the Run ID already observed at commit, also for child sessions.
		if active := r.runProgress.Load(); active != nil {
			runID = active.runID
		} else if session := r.core.Load(); session != nil {
			// A lost commit response can be confirmed via LookupCommit
			// without the Host seeing the start record.
			runID = session.Snapshot().RunID
		}
		batch = appendTimeUpdate(batch, boundary, runID, zone, time.Now().In(location))
	}
	return batch, nil
}

func (r *runtime) collectEnvironmentContext(ctx context.Context, boundary core.ContextBoundary, zone string) ([]core.Message, error) {
	r.environmentMu.Lock()
	defer r.environmentMu.Unlock()
	snapshot, err := r.collectEnvironment(ctx)
	if err != nil {
		return nil, err
	}
	snapshot["timezone"] = zone
	model, err := r.service.Models.DescribeModel(ctx, boundary.Context.Request.ModelID)
	if err != nil {
		return nil, err
	}
	latest, previousModel := environmentState(boundary.Context.Request.Messages)
	sum := sha256.Sum256(encode(snapshot))
	fingerprint := hex.EncodeToString(sum[:])
	// A shared fork may already contain the exact environment. The fresh
	// scan above checks this child's grants, directory, skills and API access.
	inherited := r.subagent != nil && r.subagent.InheritContext && latest.SessionID == r.prefixRootID && previousModel == model
	if latest.Version == 3 && (latest.SessionID == r.id || inherited) && latest.Fingerprint == fingerprint &&
		(boundary.CompactionID == "" || latest.CompactionID == boundary.CompactionID) {
		return modelChange(previousModel, model), nil
	}
	metadata := environmentMetadata{Version: 3, SessionID: r.id, Fingerprint: fingerprint, CompactionID: boundary.CompactionID, Model: model, SkillHashes: map[string]string{}, TemporaryComputers: map[string]string{}}
	if computer, ok := snapshot["current_computer"].(map[string]any); ok {
		metadata.ComputerID, _ = computer["id"].(string)
		metadata.BootID, _ = computer["boot_id"].(string)
	}
	if r.usesComputers() {
		for _, computer := range snapshot["allowed_computers"].([]map[string]any) {
			if temp, _ := computer["temporary"].(bool); temp {
				id, _ := computer["id"].(string)
				name, _ := computer["name"].(string)
				if id != "" {
					metadata.TemporaryComputers[id] = name
				}
			}
		}
		for _, skill := range snapshot["discovery"].(computers.EnvironmentDiscovery).Skills {
			metadata.SkillHashes[skill.Path] = skill.SHA256
		}
	}
	if metadata.CompactionID == "" {
		metadata.CompactionID = latest.CompactionID
	}
	visible := snapshot
	if r.usesComputers() {
		visible = modelEnvironment(snapshot, latest, metadata, boundary.Reason == "after_compact")
	}
	visible["current_model"] = model
	message := core.Message{Role: core.RoleUser, ContextKind: environmentKind, Metadata: encode(metadata), Content: core.Text(environmentSnapshotHeading + "\n" + string(encode(visible)))}
	return []core.Message{message}, nil
}

func environmentState(messages []core.Message) (environmentMetadata, modelbridge.ModelDescription) {
	var model modelbridge.ModelDescription
	foundModel := false
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		switch message.ContextKind {
		case environmentKind:
			var candidate environmentMetadata
			if json.Unmarshal(message.Metadata, &candidate) == nil && candidate.Version >= 1 && candidate.Version <= 3 && candidate.Fingerprint != "" {
				if !foundModel {
					model = candidate.Model
				}
				return candidate, model
			}
		case modelContextKind:
			if foundModel {
				continue
			}
			var candidate modelContextMetadata
			if json.Unmarshal(message.Metadata, &candidate) == nil && candidate.Version == 1 {
				model, foundModel = candidate.Model, true
			}
		}
	}
	return environmentMetadata{}, model
}

func visibleDocument(doc computers.DiscoveryDocument) map[string]string {
	value := map[string]string{"path": doc.Path}
	if doc.Status == "ok" {
		value["content"] = doc.Content
	} else {
		value["status"] = doc.Status
	}
	return value
}

// The scanner and execution binding retain their full internal data. Only this
// projection becomes model text; fingerprints are computed before projecting.
func modelEnvironment(snapshot map[string]any, previous, current environmentMetadata, afterCompact bool) map[string]any {
	visible := maps.Clone(snapshot)
	if computer, ok := snapshot["current_computer"].(map[string]any); ok {
		computer = maps.Clone(computer)
		delete(computer, "boot_id")
		visible["current_computer"] = computer
	}
	allowed := []map[string]any{}
	for _, computer := range snapshot["allowed_computers"].([]map[string]any) {
		computer = maps.Clone(computer)
		delete(computer, "kind")
		delete(computer, "arch")
		allowed = append(allowed, computer)
	}
	visible["allowed_computers"] = allowed
	discovery := snapshot["discovery"].(computers.EnvironmentDiscovery)
	view := map[string]any{"status": discovery.Status}
	if discovery.Status == "ok" || discovery.Status == "partial" {
		skills := []map[string]string{}
		for _, skill := range discovery.Skills {
			skills = append(skills, map[string]string{"name": skill.Name, "description": skill.Description, "path": skill.Path, "scope": skill.Scope})
		}
		view["skills"] = skills
		if discovery.AgentsMD.Status != "disabled" {
			view["agents_md"] = visibleDocument(discovery.AgentsMD)
		}
		if len(discovery.Guidance) != 0 {
			docs := make([]map[string]string, 0, len(discovery.Guidance))
			for _, doc := range discovery.Guidance {
				docs = append(docs, visibleDocument(doc))
			}
			view["guidance"] = docs
		}
		roots := []computers.DiscoveryRoot{}
		for _, root := range discovery.SkillRoots {
			// Custom locations cannot be inferred from the Computer's home or
			// workspace. Keep them discoverable even before the first skill exists.
			if root.Status != "ok" || root.Scope == "host" {
				roots = append(roots, root)
			}
		}
		if len(roots) > 0 {
			view["skill_roots"] = roots
		}
	}
	if len(discovery.Issues) > 0 {
		issues := []map[string]string{}
		for _, issue := range discovery.Issues {
			value := map[string]string{"message": issue.Message}
			if issue.Path != "" {
				value["path"] = issue.Path
			}
			issues = append(issues, value)
		}
		view["issues"] = issues
	}
	visible["discovery"] = view
	var updates []string
	if current.ComputerID != "" && previous.ComputerID == current.ComputerID {
		if previous.BootID != "" && current.BootID != "" && previous.BootID != current.BootID {
			updates = append(updates, "The selected Computer restarted; earlier process handles may no longer be available.")
		}
		// Preserve a useful signal when only the Skill body changed. Hash values
		// are durable Host metadata, not something the model needs to compare.
		for _, skill := range discovery.Skills {
			if hash := previous.SkillHashes[skill.Path]; hash != "" && hash != skill.SHA256 {
				updates = append(updates, "Skill content changed; read this SKILL.md again before using it: "+skill.Path)
			}
		}
	}
	if previous.Fingerprint != "" {
		addedIDs := []string{}
		for id := range current.TemporaryComputers {
			if _, existed := previous.TemporaryComputers[id]; !existed {
				addedIDs = append(addedIDs, id)
			}
		}
		sort.Strings(addedIDs)
		for _, id := range addedIDs {
			updates = append(updates, temporaryComputerNotice(current.TemporaryComputers[id], id, true))
		}
		removedIDs := []string{}
		for id := range previous.TemporaryComputers {
			if _, exists := current.TemporaryComputers[id]; !exists {
				removedIDs = append(removedIDs, id)
			}
		}
		sort.Strings(removedIDs)
		for _, id := range removedIDs {
			updates = append(updates, temporaryComputerNotice(previous.TemporaryComputers[id], id, false))
		}
	}
	if afterCompact {
		if api, _ := snapshot["local_api"].(map[string]string); len(api) > 0 {
			guidance := "Check local_api.capabilities_url for the Computer API history capability when you need details from earlier messages or saved tool results."
			for _, skill := range discovery.Skills {
				if skill.Name == "session-history" {
					guidance = "Use the session-history skill to retrieve specific details from earlier messages or saved tool results when needed."
					break
				}
			}
			updates = append(updates, guidance)
		}
	}
	if len(updates) > 0 {
		visible["updates"] = updates
	}
	return visible
}

func modelChange(previous, current modelbridge.ModelDescription) []core.Message {
	if previous == current {
		return nil
	}
	notice := "Host model configuration updated."
	if previous.ID == "" {
		notice = "Host current model information."
	} else if previous.ID != current.ID || previous.Name != current.Name {
		notice = fmt.Sprintf("Host model switched from %s (%s) to %s (%s).", previous.Name, previous.ID, current.Name, current.ID)
	}
	return []core.Message{{Role: core.RoleUser, ContextKind: modelContextKind,
		Metadata: encode(modelContextMetadata{Version: 1, Model: current}),
		Content:  core.Text(notice + "\nCurrent model (context_window is the token limit; vision describes image input):\n" + string(encode(current)))}}
}

// Idle selections are persisted with InjectContext without waking the model.
// During a run, CollectContext inserts the same notice at the first request
// boundary using that request's model. A separate queued notice could race the
// boundary and duplicate, or describe a selection already superseded there.

func (r *runtime) refreshEnvironment(ctx context.Context) error {
	if err := r.syncIdlePrefix(ctx); err != nil {
		return err
	}
	view, err := r.core.Load().InspectContext(context.WithValue(ctx, inspectContextKey{}, true))
	if err != nil {
		return err
	}
	batch, err := r.collectContext(ctx, core.ContextBoundary{SessionID: r.id, Reason: "environment_changed", Context: view})
	if err != nil || len(batch) == 0 {
		return err
	}
	_, err = r.injectPassiveLocked(ctx, core.Input{ID: domain.ID("context"), Contexts: batch}, false)
	return err
}

func (r *runtime) collectEnvironment(ctx context.Context) (map[string]any, error) {
	s := r.service
	var agent domain.Agent
	if err := s.Store.Get(ctx, "agents", r.agentID, &agent); err != nil {
		return nil, err
	}
	info := make(map[string]any)
	if r.usesSearch() {
		// Fingerprint just the model-visible search capabilities. Switching
		// equivalent connections must not replay the whole workspace.
		webSearch := struct {
			Configured bool   `json:"configured"`
			FilterHint string `json:"filter_hint,omitempty"`
		}{Configured: agent.SearchProviderID != ""}
		if webSearch.Configured {
			var provider struct {
				Adapter string `json:"adapter"`
			}
			if err := s.Store.Get(ctx, "search", agent.SearchProviderID, &provider); err == nil {
				webSearch.FilterHint = search.FilterHint(provider.Adapter)
			}
		}

		info["web_search"] = webSearch
	}
	if !r.usesComputers() {
		return info, nil
	}
	var record domain.Session
	if err := s.Store.Get(ctx, "sessions", r.id, &record); err != nil {
		return nil, err
	}
	allowed := []map[string]any{}
	var currentComputer map[string]any
	var localAPI map[string]string
	discovery := computers.UnavailableDiscovery("not_selected", "Select a Computer to discover its skills and workspace guidance.")
	candidateIDs := append([]string{}, agent.AllowedComputers...)
	seenIDs := map[string]bool{}
	for _, id := range candidateIDs {
		seenIDs[id] = true
	}
	rootID := domain.RootSessionID(record)
	allComputers, listErr := s.Store.List(ctx, "computers")
	byID := make(map[string]domain.Computer, len(allComputers))
	if listErr == nil {
		now := time.Now()
		for _, item := range allComputers {
			var c domain.Computer
			if json.Unmarshal(item.Data, &c) != nil {
				continue
			}
			byID[item.ID] = c
			if !c.Temporary || c.Revoked {
				continue
			}
			if c.ExpiresAt != nil && now.After(*c.ExpiresAt) {
				continue
			}
			if c.OwnerSessionID == rootID && c.OwnerAgentID == record.AgentID && !seenIDs[c.ID] {
				seenIDs[c.ID] = true
				candidateIDs = append(candidateIDs, c.ID)
			}
		}
	}
	for _, id := range candidateIDs {
		computer, exists := byID[id]
		if listErr != nil {
			exists = s.Store.Get(ctx, "computers", id, &computer) == nil
		}
		if !exists {
			allowed = append(allowed, map[string]any{"id": id, "status": "unavailable"})
			continue
		}
		status := s.Hub.Status(computer)
		var env schema.ComputerEnvironment
		if s.options.DescribeComputer != nil && domain.ComputerAllowedForSession(agent, record, computer) {
			var err error
			env, err = r.describeComputer(ctx, id)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if id == record.ComputerID {
					return nil, err
				}
				allowed = append(allowed, map[string]any{"id": id, "status": "unavailable"})
				continue
			}
		}
		value := map[string]any{"id": id, "name": computer.Name, "kind": computer.Kind, "os": status.OS, "arch": status.Arch, "online": status.Online, "revoked": computer.Revoked}
		if env.Available != nil {
			delete(value, "online")
			value["available"] = *env.Available
		}
		if computer.Temporary {
			value["temporary"] = true
			value["computer_api_disabled"] = true
			if status.InitialCWD != "" {
				value["initial_cwd"] = status.InitialCWD
			}
			if computer.ExpiresAt != nil {
				value["expires_at"] = computer.ExpiresAt.UTC().Format(time.RFC3339)
			}
		}
		allowed = append(allowed, value)
		if id == record.ComputerID {
			cwd := cmp.Or(record.CWD, env.DefaultCWD)
			currentComputer = maps.Clone(value)
			delete(currentComputer, "initial_cwd")
			currentComputer["cwd"], currentComputer["shell"] = cwd, status.Shell
			if env.Instructions != "" {
				currentComputer["instructions"] = env.Instructions
			}
			discovery = computers.UnavailableDiscovery("unavailable", "The selected Computer is offline or access was revoked.")
			if env.Available != nil && *env.Available && !status.Online {
				discovery = computers.EnvironmentDiscovery{Status: "not_scanned"}
			}
			if status.Online && !computer.Revoked {
				scanCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				binding, bindErr := s.Hub.Bind(scanCtx, r.agentID, r.id, record.ComputerID, cwd)
				if bindErr == nil {
					currentComputer["cwd"], currentComputer["agent_home"], currentComputer["shell"], currentComputer["boot_id"] = binding.CWD, binding.AgentHome, binding.Shell, binding.BootID
					if !computer.ComputerAPIDisabled && !computer.Temporary && binding.APIURL != "" {
						localAPI = map[string]string{"base_url": binding.APIURL, "capabilities_url": binding.APIURL + "/v1/capabilities"}
					}
					discovery, bindErr = s.Hub.DiscoverWithOptions(scanCtx, binding, env.Discovery)
				}
				cancel()
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if bindErr != nil {
					discovery = computers.UnavailableDiscovery("unavailable", bindErr.Error())
				}
			}
		}
	}
	if record.ComputerID != "" && currentComputer == nil {
		currentComputer = map[string]any{"id": record.ComputerID, "cwd": record.CWD, "status": "unavailable_or_access_revoked"}
		discovery = computers.UnavailableDiscovery("unavailable", "The selected Computer is unavailable or no longer authorized.")
	}
	sort.Slice(allowed, func(i, j int) bool { return allowed[i]["id"].(string) < allowed[j]["id"].(string) })
	info["current_computer"] = currentComputer
	info["allowed_computers"] = allowed
	info["discovery"] = discovery
	info["local_api"] = localAPI
	return info, nil
}

func validateDefaultCWD(computer domain.Computer, cwd string) error {
	if cwd != "" && computer.OS != "" && !computers.AbsoluteTargetPath(computer.OS, cwd) {
		return domain.Invalid("default working directory must be absolute on the target Computer")
	}
	return nil
}

func (r *runtime) rememberBinding(ctx context.Context, previousCWD string, binding domain.ExecutionBinding) error {
	return r.service.Store.Update(ctx, func(tx *persistence.Tx) error {
		var record domain.Session
		if err := tx.Get(ctx, "sessions", r.id, &record); err != nil {
			return err
		}
		// The target Daemon normalizes the requested path on its own OS.
		// Compare against the original selection before adopting that path.
		if record.ComputerID != binding.ComputerID || record.CWD != previousCWD && record.CWD != binding.CWD {
			return domain.Conflict("Session environment changed while binding its Computer")
		}
		if record.CWD == binding.CWD {
			return nil
		}
		record.CWD = binding.CWD
		return tx.Save(ctx, "sessions", &record.Meta, &record)
	})
}
