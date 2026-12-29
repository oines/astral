package gateway_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oines/astral/internal/channels"
	"github.com/oines/astral/internal/computers"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/gateway"
	"github.com/oines/astral/internal/skills"
	"github.com/oines/astral/internal/testkit"
)

func TestManagedSkillsPublishAndSyncAcrossComputers(t *testing.T) {
	p := testkit.NewWithHub(t, 3, func(context.Context, int, map[string]any) any {
		return testkit.Text("unused")
	}, func(p *testkit.Platform) {
		var err error
		p.Hub.Skills, err = skills.New(p.Store, p.Store.Directory)
		if err != nil {
			t.Fatal(err)
		}
	})
	ctx, cancel := context.WithTimeout(p.Context, 20*time.Second)
	defer cancel()
	c := channels.New(p.Store, p.Harness)
	p.Hub.Gateway = gateway.New(p.Harness, c).Handle

	call := func(t *testing.T, client *http.Client, method, url string, headers http.Header, want int) []byte {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, method, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if headers != nil {
			request.Header = headers.Clone()
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != want {
			t.Fatalf("%s %s: %d, want %d; %s (%v)", method, url, response.StatusCode, want, raw, err)
		}
		return raw
	}

	var bindings []domain.ExecutionBinding
	var clients []*http.Client
	for i, d := range p.Daemons {
		b, err := p.Hub.Bind(ctx, p.Agent.ID, p.Session.ID, d.Credentials.ComputerID, "")
		if err != nil {
			t.Fatal(err)
		}
		bindings = append(bindings, b)
		if i < 2 {
			clients = append(clients, testkit.ComputerAPI(t, p, b))
		}
	}
	otherBot := domain.Agent{
		Name:              "Second Bot",
		DefaultModelID:    p.Profile.ID,
		DefaultComputerID: bindings[0].ComputerID,
		AllowedComputers:  []string{bindings[0].ComputerID, bindings[1].ComputerID},
	}
	if err := p.Harness.SaveAgent(ctx, &otherBot); err != nil {
		t.Fatal(err)
	}
	otherSession, err := p.Harness.CreateSession(ctx, otherBot.ID, "Second Bot Session")
	if err != nil {
		t.Fatal(err)
	}
	otherSource, err := p.Hub.Bind(ctx, otherBot.ID, otherSession.ID, bindings[0].ComputerID, "")
	if err != nil {
		t.Fatal(err)
	}
	otherDestination, err := p.Hub.Bind(ctx, otherBot.ID, otherSession.ID, bindings[1].ComputerID, "")
	if err != nil {
		t.Fatal(err)
	}
	otherClient := testkit.ComputerAPI(t, p, otherSource)
	var readOnly domain.Computer
	if err := p.Store.Get(ctx, "computers", bindings[2].ComputerID, &readOnly); err != nil {
		t.Fatal(err)
	}
	t.Run("disabled API", func(t *testing.T) {
		client := testkit.ComputerAPI(t, p, bindings[2])
		disabled := true
		if _, err := p.Hub.UpdateComputer(ctx, readOnly.ID, readOnly.Revision, nil, &disabled); err != nil {
			t.Fatal(err)
		}
		url := bindings[2].APIURL + "/v1/skills"
		call(t, client, "GET", url, nil, http.StatusForbidden)
		call(t, client, "POST", url+"/shared/code-review/publish", http.Header{"Idempotency-Key": {"disabled-publish"}}, http.StatusForbidden)
		call(t, client, "DELETE", url+"/shared/code-review", http.Header{"Idempotency-Key": {"disabled-delete"}}, http.StatusForbidden)
	})

	waitForSkill := func(binding domain.ExecutionBinding, name, scope, body string) string {
		t.Helper()
		var path string
		testkit.Await(t, ctx, func() bool {
			result, err := p.Hub.Discover(ctx, binding)
			if err != nil {
				return false
			}
			for _, item := range result.Skills {
				if item.Name == name && item.Scope == scope {
					data, err := os.ReadFile(item.Path)
					if err == nil && strings.Contains(string(data), body) {
						path = item.Path
						return true
					}
				}
			}
			return false
		})
		return path
	}
	for _, name := range []string{"skill-creator", "session-history", "astral-api", "swarm-it"} {
		path := waitForSkill(bindings[2], name, "astral-builtin", "")
		if name == "astral-api" {
			cli := filepath.Join(filepath.Dir(path), "scripts", "astral_api.py")
			if info, err := os.Stat(cli); err != nil || !info.Mode().IsRegular() {
				t.Fatalf("bundled CLI missing on API-disabled Computer: %v", err)
			}
		}
	}
	readStatus := func(client *http.Client, binding domain.ExecutionBinding) gateway.ManagedSkillsView {
		t.Helper()
		var view gateway.ManagedSkillsView
		raw := call(t, client, "GET", binding.APIURL+"/v1/skills", nil, http.StatusOK)
		if err := json.Unmarshal(raw, &view); err != nil {
			t.Fatal(err)
		}
		return view
	}
	status := func(computer int) gateway.ManagedSkillsView { return readStatus(clients[computer], bindings[computer]) }
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(filepath.Dir(path))
		if err := os.WriteFile(path, []byte("---\nname: "+name+"\ndescription: Review a patch.\n---\n"+body+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mutate := func(client *http.Client, binding domain.ExecutionBinding, method, suffix, intent string, want int) skills.Version {
		t.Helper()
		raw := call(t, client, method, binding.APIURL+"/v1/skills/shared/code-review"+suffix,
			http.Header{"Idempotency-Key": {intent}}, want)
		var version skills.Version
		if want == http.StatusOK {
			if err := json.Unmarshal(raw, &version); err != nil {
				t.Fatal(err)
			}
		}
		return version
	}
	mutateFirstBot := func(method, suffix, intent string) skills.Version {
		t.Helper()
		return mutate(clients[0], bindings[0], method, suffix, intent, http.StatusOK)
	}
	waitForRevision := func(revision int64) {
		t.Helper()
		testkit.Await(t, ctx, func() bool {
			for _, item := range status(0).Local.Shared {
				if item.Name == "code-review" && item.Revision == revision {
					return true
				}
			}
			return false
		})
	}

	write(filepath.Join(p.Daemons[0].Root, "skills", "astral-shared", "legacy", "SKILL.md"), "old global skill")
	pathA := filepath.Join(status(0).Local.SharedRoot, "code-review", "SKILL.md")
	write(pathA, "initial revision")
	first := mutateFirstBot("POST", "/publish", "initial")
	if first.Revision != 1 || mutateFirstBot("POST", "/publish", "initial") != first {
		t.Fatal("publish retry did not return the initial revision")
	}
	waitForRevision(first.Revision)
	pathB := waitForSkill(bindings[1], "code-review", "astral-shared", "initial revision")
	pathC := waitForSkill(bindings[2], "code-review", "astral-shared", "initial revision")
	otherStatus := readStatus(otherClient, otherSource)
	if otherStatus.Local.SharedRoot == status(0).Local.SharedRoot || len(otherStatus.Local.Shared) != 0 || len(otherStatus.Manifest.Shared) != 0 {
		t.Fatalf("second Bot received the first Bot's skills: %+v", otherStatus)
	}
	otherDiscovery, err := p.Hub.Discover(ctx, otherSource)
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range otherDiscovery.Skills {
		if skill.Scope == "astral-shared" {
			t.Fatalf("second Bot discovered another Bot's or a legacy skill: %+v", skill)
		}
	}
	otherPath := filepath.Join(otherStatus.Local.SharedRoot, "code-review", "SKILL.md")
	write(otherPath, "second Bot wording")
	otherPublished := mutate(otherClient, otherSource, "POST", "/publish", "initial", http.StatusOK)
	if otherPublished.Revision != 1 || otherPublished.Digest == first.Digest {
		t.Fatalf("second Bot did not get its own first revision: %+v", otherPublished)
	}
	otherSynced := waitForSkill(otherDestination, "code-review", "astral-shared", "second Bot wording")
	if otherSynced == pathB {
		t.Fatal("both Bots share the same skill path on the same Computer")
	}
	if view := status(0); len(view.Manifest.Shared) != 1 || view.Manifest.Shared[0] != first {
		t.Fatalf("second Bot affected the first Bot's manifest: %+v", view.Manifest)
	}
	localOnly := filepath.Join(filepath.Dir(filepath.Dir(pathB)), "local-only", "SKILL.md")
	write(localOnly, "never published")
	write(pathB, "unpublished B edit")
	write(pathA, "new published files")
	second := mutateFirstBot("POST", "/publish", "second")
	if second.Revision != 2 {
		t.Fatalf("unexpected second revision: %+v", second)
	}
	if waitForSkill(bindings[2], "code-review", "astral-shared", "new published files") != pathC {
		t.Fatal("remote sync changed the path of C's unmodified copy")
	}
	if waitForSkill(bindings[1], "code-review", "astral-shared", "new published files") != pathB {
		t.Fatal("remote sync changed the path of B's edited copy")
	}
	waitForRevision(second.Revision)
	if err := p.Daemons[2].Close(ctx); err != nil {
		t.Fatal(err)
	}
	write(pathB, "unpublished edit before deletion")
	deleted := mutateFirstBot("DELETE", "", "delete")
	if deleted.Revision != 3 || len(status(0).Manifest.Shared) != 0 {
		t.Fatalf("unexpected deletion: %+v", deleted)
	}
	waitForRemoval := func(path string) {
		t.Helper()
		testkit.Await(t, ctx, func() bool {
			_, err := os.Stat(filepath.Dir(path))
			return os.IsNotExist(err)
		})
	}
	waitForRemoval(pathA)
	waitForRemoval(pathB)
	if view := readStatus(otherClient, otherSource); len(view.Manifest.Shared) != 1 || view.Manifest.Shared[0] != otherPublished {
		t.Fatalf("first Bot's deletion affected the second Bot's manifest: %+v", view.Manifest)
	}
	if data, err := os.ReadFile(otherSynced); err != nil || !strings.Contains(string(data), "second Bot wording") {
		t.Fatalf("first Bot's deletion affected the second Bot's file: %s %v", data, err)
	}
	if _, err := os.Stat(localOnly); err != nil {
		t.Fatalf("sync removed an unpublished Skill: %v", err)
	}
	if _, err := os.Stat(pathC); err != nil {
		t.Fatalf("offline Computer changed before reconnecting: %v", err)
	}
	reconnected, err := computers.NewDaemon(p.Daemons[2].Root, p.Daemons[2].Credentials)
	if err != nil {
		t.Fatal(err)
	}
	reconnected.Hello.Home = p.Daemons[2].Hello.Home
	p.Daemons[2] = reconnected
	go func() { _ = reconnected.Connect(ctx) }()
	waitForRemoval(pathC)
	bindings[2], err = p.Hub.Bind(ctx, p.Agent.ID, p.Session.ID, readOnly.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	write(pathA, "published again")
	recreated := mutateFirstBot("POST", "/publish", "recreate")
	if recreated.Revision != 4 || mutateFirstBot("DELETE", "", "delete") != deleted {
		t.Fatalf("unexpected recreation or deletion retry: %+v", recreated)
	}
	waitForSkill(bindings[2], "code-review", "astral-shared", "published again")
	otherRelativePath, err := filepath.Rel(p.Daemons[0].Root, otherPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.Daemons[2].Root, otherRelativePath)); !os.IsNotExist(err) {
		t.Fatalf("a Computer outside the second Bot's grants received its skill: %v", err)
	}
	if _, err := p.Hub.Bind(ctx, otherBot.ID, otherSession.ID, bindings[2].ComputerID, ""); err == nil {
		t.Fatal("the second Bot bound a Computer outside its grants")
	}
	otherBot.AllowedComputers = append(otherBot.AllowedComputers, bindings[2].ComputerID)
	if err := p.Harness.SaveAgent(ctx, &otherBot); err != nil {
		t.Fatal(err)
	}
	newlyGranted, err := p.Hub.Bind(ctx, otherBot.ID, otherSession.ID, bindings[2].ComputerID, "")
	if err != nil {
		t.Fatal(err)
	}
	waitForSkill(newlyGranted, "code-review", "astral-shared", "second Bot wording")
	if p.Requests.Load() != 0 {
		t.Fatal("managed skill operations invoked a model")
	}
}
