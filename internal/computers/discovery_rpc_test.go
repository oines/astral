package computers_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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

func TestDiscoveryRPCIgnoresLegacySharedSkills(t *testing.T) {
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
	// Run the existing discovery RPC but advertise the legacy sync protocol.
	// The server sees the same scope entries an old Daemon would report.
	localSkill(filepath.Join(root, "skills", "astral-shared-bots", s.agent.ID), "legacy-shared")
	localSkill(filepath.Join(home, ".agents", "skills"), "test-user")

	older, err := computers.NewDaemon(root, s.daemons[0].Credentials)
	if err != nil {
		t.Fatal(err)
	}
	older.Hello.Home = home
	older.Hello.Capabilities = append(slices.DeleteFunc(older.Hello.Capabilities, func(capability string) bool {
		return capability == computers.ManagedSkillsCapability
	}), "skills.v1")
	s.daemons = append(s.daemons, older)
	go func() { _ = older.Connect(s.ctx) }()
	waitOnline(t, s, older.Credentials.ComputerID, older.Hello.BootID)

	binding := s.bind(t, 0)
	localSkill(filepath.Join(binding.CWD, ".agents", "skills"), "test-workspace")
	peer, err := s.hub.Peer(s.ctx, binding)
	if err != nil {
		t.Fatal(err)
	}
	var raw computers.EnvironmentDiscovery
	if err = peer.JSON(s.ctx, computers.EnvironmentDiscoveryCapability, computers.Call{Binding: binding}, &raw); err != nil ||
		!slices.ContainsFunc(raw.Skills, func(skill computers.DiscoveredSkill) bool { return skill.Name == "legacy-shared" }) {
		t.Fatalf("Daemon did not report the legacy entry: %+v, %v", raw, err)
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
	if !slices.Equal(names, []string{"test-builtin", "test-user", "test-workspace"}) ||
		!slices.Equal(scopes, []string{"astral-builtin", "global", "workspace"}) {
		t.Fatalf("discovery returned the wrong skills or roots: %+v", result)
	}
}
