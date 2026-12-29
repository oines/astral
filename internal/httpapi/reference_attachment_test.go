package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/computers"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/testkit"
)

func localReferenceFixture(t *testing.T, p *testkit.Platform) ReferenceAttachmentInput {
	t.Helper()
	var computer domain.Computer
	if err := p.Store.Get(p.Context, "computers", p.Session.ComputerID, &computer); err != nil {
		t.Fatal(err)
	}
	computer.Local, computer.Kind = true, "local"
	if err := p.Store.Save(p.Context, "computers", &computer.Meta, &computer); err != nil {
		t.Fatal(err)
	}
	return ReferenceAttachmentInput{ComputerID: computer.ID, BootID: p.Hub.Status(computer).BootID}
}

func postReference(t *testing.T, p *testkit.Platform, server *httptest.Server, in ReferenceAttachmentInput, status int) UploadedAttachment {
	t.Helper()
	resp := request(t, p.Context, server, "POST", "/api/v1/sessions/"+p.Session.ID+"/attachments/reference", bytes.NewReader(testkit.JSON(in)), true)
	defer resp.Body.Close()
	if resp.StatusCode != status {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("reference: got %d, want %d: %s", resp.StatusCode, status, data)
	}
	var out UploadedAttachment
	if status == 200 {
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if out.File.SourceBootID != in.BootID || out.File.ComputerID != in.ComputerID || out.File.Version == "" ||
			out.File.AgentID != p.Agent.ID || out.File.ID == "" || out.URI != "astral-file://"+in.ComputerID+"/"+out.File.ID {
			t.Fatalf("bad original reference: %+v", out)
		}
	}
	return out
}

func TestDesktopOriginalIsNotCopiedAndVisionHistoryIsIndependent(t *testing.T) {
	requests := make(chan string, 2)
	p := testkit.New(t, 1, func(_ context.Context, _ int, body map[string]any) any {
		requests <- string(testkit.JSON(body["messages"]))
		return testkit.Text("seen")
	})
	_, server := apiFixture(t, p)
	in := localReferenceFixture(t, p)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, name := range []string{"数据 + #.bin", "large.png"} {
		in.Path = filepath.Join(dir, name)
		if err = os.WriteFile(in.Path, []byte("must stay on disk"), 0600); err != nil {
			t.Fatal(err)
		}
		const size = (20 << 20) + 1
		if err = os.Truncate(in.Path, size); err != nil {
			t.Fatal(err)
		}
		out := postReference(t, p, server, in, 200)
		if out.File.Path != in.Path || out.File.Size != size || !strings.HasPrefix(out.File.Version, "stat:") {
			t.Fatalf("did not retain local path and metadata: %+v", out.File)
		}
		files = append(files, out.URI)
	}
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aK7kAAAAASUVORK5CYII="
	image, _ := base64.StdEncoding.DecodeString(png)
	in.Path = filepath.Join(dir, "tiny.png")
	if err := os.WriteFile(in.Path, image, 0600); err != nil {
		t.Fatal(err)
	}
	out := postReference(t, p, server, in, 200)
	input := harness.InputRequest{ID: "see", Files: append(files, out.URI)}
	if _, err = p.Harness.Submit(p.Context, p.Session.ID, input); err != nil {
		t.Fatal(err)
	}
	p.Idle(t, p.Session.ID)
	var body string
	select {
	case body = <-requests:
	default:
		t.Fatal("model did not receive references")
	}
	for _, want := range []string{in.ComputerID, "数据 + #.bin", "large.png", "tiny.png", "data:image/png;base64," + png} {
		if !strings.Contains(body, want) {
			t.Errorf("model missing %q", want)
		}
	}
	if strings.Count(body, "data:image/") != 1 || strings.Contains(body, "must stay on disk") {
		t.Fatal("unexpected model pixels or regular file contents")
	}
	uploads := filepath.Join(p.Daemons[0].Root, "agents", p.Agent.ID, "home", ".astral", "attachments")
	if items, err := os.ReadDir(uploads); len(items) != 0 || err != nil && !os.IsNotExist(err) {
		t.Fatalf("unexpected copy in attachment directory: %v, %v", items, err)
	}
	// A restarted local Daemon can preview the same original, but cannot
	// silently accept a draft prepared before the restart.
	old := p.Daemons[0]
	if err := old.Close(p.Context); err != nil {
		t.Fatal(err)
	}
	next, err := computers.NewDaemon(old.Root, old.Credentials)
	if err != nil {
		t.Fatal(err)
	}
	next.Hello.Home = old.Hello.Home
	p.Daemons = append(p.Daemons, next)
	go func() { _ = next.Connect(p.Context) }()
	testkit.Await(t, p.Context, func() bool {
		return p.Hub.Status(domain.Computer{Meta: domain.Meta{ID: in.ComputerID}}).BootID == next.Hello.BootID
	})
	if _, err := p.Harness.Submit(p.Context, p.Session.ID, harness.InputRequest{ID: "stale", Files: []string{out.URI}}); err == nil {
		t.Fatal("stale draft followed a restarted Daemon")
	}
	_, _, stream, err := p.Harness.Files.Read(p.Context, p.Agent.ID, p.Session.ID, out.URI, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(stream)
	stream.Close()
	if err != nil || !bytes.Equal(data, image) {
		t.Fatal("restarted Daemon lost access to the unchanged original")
	}
	originalContent := "/api/v1/files/" + out.File.ID + "/content?session_id=" + p.Session.ID
	response := request(t, p.Context, server, "GET", originalContent, nil, true)
	data, err = io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || !bytes.Equal(image, data) {
		t.Fatalf("preview after restart: HTTP %d, %v", response.StatusCode, err)
	}
	if err = os.Remove(in.Path); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Harness.Submit(p.Context, p.Session.ID, input); err != nil || p.Requests.Load() != 1 {
		t.Fatalf("retry read a vanished original or ran another turn: %v", err)
	}
	response = request(t, p.Context, server, "GET", originalContent, nil, true)
	response.Body.Close()
	if response.StatusCode != 404 {
		t.Fatalf("deleted original returned %d", response.StatusCode)
	}
	session, release, err := p.Harness.Core(p.Context, p.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	history, err := session.History().Scan(p.Context, core.Query{Kind: core.EntryMessage, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range history.Entries {
		if e.Message.Role != core.RoleUser {
			continue
		}
		if len(e.Message.Content) != 2 || !strings.Contains(e.Message.Content[0].Text, in.Path) || string(e.Message.Content[1].Data) != `"`+png+`"` {
			t.Fatal("history did not retain the original path and model pixels")
		}
		return
	}
	t.Fatal("missing input in history")
}

func TestDesktopOriginalUsesExactSelectedPath(t *testing.T) {
	p := testkit.New(t, 1, func(context.Context, int, map[string]any) any { return testkit.Text("seen") })
	_, server := apiFixture(t, p)
	in := localReferenceFixture(t, p)
	dir := t.TempDir()
	// Equally sized files can differ only in the kind of space in the name.
	// An OS picker selects one exact path, even when a shell spelling exists.
	in.Path = filepath.Join(dir, "记录\u3000表.txt")
	for name, contents := range map[string]string{in.Path: "picked", filepath.Join(dir, "记录 表.txt"): "decoy!"} {
		if err := os.WriteFile(name, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	out := postReference(t, p, server, in, 200)
	if out.File.Path != in.Path {
		t.Fatalf("registered %q, selected %q", out.File.Path, in.Path)
	}
	if _, err := p.Harness.Submit(p.Context, p.Session.ID, harness.InputRequest{ID: "literal", Files: []string{out.URI}}); err != nil {
		t.Fatal(err)
	}
	p.Idle(t, p.Session.ID)
	content := "/api/v1/files/" + out.File.ID + "/content?session_id=" + p.Session.ID
	response := request(t, p.Context, server, "GET", content, nil, true)
	data, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || string(data) != "picked" {
		t.Fatalf("preview: HTTP %d, %q, %v", response.StatusCode, data, err)
	}
	if err := os.Remove(in.Path); err != nil {
		t.Fatal(err)
	}
	response = request(t, p.Context, server, "GET", content, nil, true)
	response.Body.Close()
	if response.StatusCode != 404 {
		t.Fatalf("removed original: HTTP %d", response.StatusCode)
	}
	postReference(t, p, server, in, 404)
	// A missing ASCII apostrophe must not resolve to a nearby typographic one.
	if err := os.WriteFile(filepath.Join(dir, "O’Brien.txt"), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	in.Path = filepath.Join(dir, "O'Brien.txt")
	postReference(t, p, server, in, 404)
}

func TestDesktopOriginalRejectsWrongTargetAndStaleDraft(t *testing.T) {
	p := testkit.New(t, 2, func(context.Context, int, map[string]any) any { return testkit.Text("unused") })
	api, server := apiFixture(t, p)
	in := ReferenceAttachmentInput{ComputerID: p.Session.ComputerID, BootID: p.Daemons[0].Hello.BootID, Path: filepath.Join(t.TempDir(), "work.txt")}
	if err := os.WriteFile(in.Path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	postReference(t, p, server, in, 403) // a remote Daemon, even on the same filesystem
	local := localReferenceFixture(t, p)
	local.Path = in.Path
	if err := api.Config.Auth.Setup(p.Context, "owner", "correct-horse-battery"); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/auth/", api.AuthHandler())
	mux.Handle("/api/v1/", api)
	web := httptest.NewServer(mux)
	defer web.Close()
	client := browser(t, web)
	signIn(t, client, web)
	reply := authRequest(t, client, web, http.MethodPost, "/api/v1/sessions/"+p.Session.ID+"/attachments/reference", string(testkit.JSON(local)))
	reply.Body.Close()
	if reply.StatusCode != 403 {
		t.Fatalf("web owner could register Desktop paths: %d", reply.StatusCode)
	}
	bad := local
	bad.Path = "relative"
	postReference(t, p, server, bad, 400)
	bad.Path = filepath.Dir(in.Path)
	postReference(t, p, server, bad, 400)
	bad = local
	bad.BootID = "stale"
	postReference(t, p, server, bad, 409)
	bad = local
	bad.ComputerID = p.Daemons[1].Credentials.ComputerID
	postReference(t, p, server, bad, 409)
	row := postReference(t, p, server, local, 200)
	input := harness.InputRequest{ID: "stale", Files: []string{row.URI}}
	if err := p.Harness.SelectComputer(p.Context, p.Session.ID, bad.ComputerID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Harness.Submit(p.Context, p.Session.ID, input); err == nil {
		t.Fatal("draft followed the new Computer")
	}
	if err := p.Harness.SelectComputer(p.Context, p.Session.ID, local.ComputerID, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local.Path, []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Harness.Submit(p.Context, p.Session.ID, input); err == nil {
		t.Fatal("draft used a replaced file")
	}
	p.Agent.AllowedComputers = nil
	if err := p.Store.Save(p.Context, "agents", &p.Agent.Meta, &p.Agent); err != nil {
		t.Fatal(err)
	}
	postReference(t, p, server, local, 403)
	if p.Requests.Load() != 0 {
		t.Fatal("invalid attachment reached model")
	}
}
