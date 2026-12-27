//go:build !daemon

package host

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/oines/astral-core/store/postgres"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/filestream"
	"github.com/oines/astral/internal/persistence"
)

func sharedPool(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("ASTRAL_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set ASTRAL_TEST_POSTGRES for the PostgreSQL integration suite")
	}
	pool, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := InitializePostgres(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return pool
}
func openWorkspace(t *testing.T, c Config) *Workspace {
	t.Helper()
	w, err := Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if pg := c.Postgres; pg != nil {
		t.Cleanup(func() {
			ctx := context.Background()
			if err := errors.Join(postgres.DeleteNamespace(ctx, pg.Pool, pg.Namespace), persistence.DeletePostgresNamespace(ctx, pg.Pool, pg.Namespace)); err != nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	return w
}

func TestSharedServer(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { sharedServer(t, nil) })
	t.Run("PostgreSQL", func(t *testing.T) { sharedServer(t, sharedPool(t)) })
}

func sharedServer(t *testing.T, pool *sql.DB) {
	ctx := t.Context()
	root := t.TempDir()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	var workspaces [2]*Workspace
	var configs [2]Config
	var revoke [2]context.CancelFunc
	for i, name := range []string{"acme", "globex"} {
		identity, expire := context.WithCancel(ctx)
		revoke[i] = expire
		t.Cleanup(expire)
		c := Config{Directory: filepath.Join(root, name), Services: Services{Computers: true}, HTTP: HTTP{
			Routes: Routes{Overview: true, Sessions: true, Attachments: true, Files: true, ListBots: true, Models: true, Computers: true},
			Authorize: func(r *http.Request) context.Context {
				if r.Header.Get("Authorization") != "Bearer "+name {
					return nil
				}
				return identity
			},
		}}
		if pool != nil {
			c.Directory = root
			c.Postgres = &Postgres{Pool: pool, Namespace: rand.Text(), Key: bytes.Repeat([]byte{byte(i + 1)}, 32)}
		}
		configs[i] = c
		w := openWorkspace(t, c)
		workspaces[i] = w
		prefix := "/" + name
		mux.Handle(prefix+"/", http.StripPrefix(prefix, w))
		provider := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer key-"+name {
				t.Errorf("%s received wrong credential", name)
			}
			out.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(out, `{"id":"answer","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"reply-%s"}}]}`, name)
		}))
		t.Cleanup(provider.Close)
		rt := &w.runtime
		p := domain.Provider{Meta: domain.Meta{ID: "same"}, Dialect: "openai", Protocol: "openai-completions", BaseURL: provider.URL, Name: name}
		key := "key-" + name
		if err := rt.Harness.Models.SaveProvider(ctx, &p, &key, nil); err != nil {
			t.Fatal(err)
		}
		profile := domain.ModelProfile{Meta: domain.Meta{ID: "same"}, Name: name, ModelID: "fixture", ProviderID: p.ID, Recommendations: map[string]json.RawMessage{"context_window": []byte("32768"), "max_output_tokens": []byte("1024"), "streaming": []byte("false")}}
		if err := rt.Harness.Models.SaveProfile(ctx, &profile); err != nil {
			t.Fatal(err)
		}
		pc := domain.Computer{Meta: domain.Meta{ID: "pc"}, Name: name}
		if err := rt.Store.Save(ctx, "computers", &pc.Meta, &pc); err != nil {
			t.Fatal(err)
		}
		bot := Bot{Meta: Meta{ID: "bot"}, Name: name, DefaultModelID: profile.ID}
		if i == 0 {
			bot.AllowedComputers = []string{pc.ID}
		}
		if _, err := w.CreateBot(ctx, bot); err != nil {
			t.Fatal(err)
		}
		session := domain.Session{Meta: domain.Meta{ID: "same"}, Title: name, AgentID: "bot", Source: "web"}
		if err := rt.Store.Save(ctx, "sessions", &session.Meta, &session); err != nil {
			t.Fatal(err)
		}
		if err := rt.Harness.InitializeSession(ctx, session.ID); err != nil {
			t.Fatal(err)
		}
		ref := domain.FileRef{Meta: domain.Meta{ID: "file"}, AgentID: "bot", ComputerID: "pc", Path: "/" + name}
		if err := rt.Store.Save(ctx, "files", &ref.Meta, &ref); err != nil {
			t.Fatal(err)
		}
	}
	client := &http.Client{Timeout: 15 * time.Second}
	get := func(target, who, path string, status int) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", server.URL+"/"+target+"/api/v1/"+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+who)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status {
			resp.Body.Close()
			t.Fatalf("get %s as %s = %d", path, who, resp.StatusCode)
		}
		return resp
	}
	get("globex", "acme", "agents", 401).Body.Close()
	get("globex", "acme", "files/file/content?session_id=same", 401).Body.Close()
	watcher := workspaces[0].runtime.Store.Watch(persistence.ChangeKey{Kind: "files", ID: "file"})
	defer watcher.Close()
	var submit sync.WaitGroup
	for i, name := range []string{"acme", "globex"} {
		w := workspaces[i]
		ref, err := w.runtime.Harness.Files.Get(ctx, "bot", filestream.URL(domain.FileRef{Meta: domain.Meta{ID: "file"}, ComputerID: "pc"}))
		if err != nil || ref.Path != "/"+name {
			t.Fatalf("file %+v %v", ref, err)
		}
		if i == 1 {
			ref.Size = 42
			if err = w.runtime.Store.Save(ctx, "files", &ref.Meta, &ref); err != nil {
				t.Fatal(err)
			}
		}
		_, err = w.runtime.Hub.Bind(ctx, "bot", "same", "pc", "")
		var problem *domain.Error
		if !errors.As(err, &problem) || (i == 0 && problem.Status != 503) || (i == 1 && problem.Status != 403) {
			t.Fatalf("grant %s %v", name, err)
		}
		submit.Go(func() {
			if _, err := w.Submit(ctx, "same", Input{ID: "event", Text: "input-" + name}); err != nil {
				t.Error(err)
			}
		})
	}
	submit.Wait()
	select {
	case <-watcher.Changes():
		t.Fatal("cross-workspace notification")
	default:
	}
	for i, name := range []string{"acme", "globex"} {
		other := []string{"globex", "acme"}[i]
		for deadline := time.Now().Add(10 * time.Second); ; {
			resp := get(name, name, "sessions/same/snapshot", 200)
			data, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || bytes.Contains(data, []byte(other)) {
				t.Fatalf("bad snapshot %.400s %v", data, err)
			}
			if bytes.Contains(data, []byte("reply-"+name)) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("missing reply %.600s", data)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	stream := get("acme", "acme", "sessions/same/events", 200)
	defer stream.Body.Close()
	reader := bufio.NewReader(stream.Body)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data:") {
			if strings.Contains(line, "globex") || !strings.Contains(line, "reply-acme") {
				t.Fatal("incorrect SSE snapshot")
			}
			break
		}
	}
	revoke[0]()
	if _, err := io.Copy(io.Discard, reader); err != nil {
		t.Fatalf("revocation did not finish the stream cleanly: %v", err)
	}
	get("acme", "acme", "agents", 401).Body.Close()
	if err := workspaces[0].Close(); err != nil {
		t.Fatal(err)
	}
	bad := configs[0]
	if pool != nil {
		wrong := *bad.Postgres
		wrong.Key = make([]byte, 32)
		bad.Postgres = &wrong
		if other, err := Open(ctx, bad); err == nil {
			other.Close()
			t.Fatal("wrong key accepted")
		}
	}
	reopened := openWorkspace(t, configs[0])
	if got, err := reopened.Receipt(ctx, "same", "event"); err != nil || got.InputID != "event" {
		t.Fatalf("reopen %#v %v", got, err)
	}
	get("globex", "globex", "agents", 200).Body.Close()
	if _, err := Open(ctx, configs[0]); err == nil {
		t.Fatal("duplicate open succeeded")
	}
	if _, err := workspaces[1].Receipt(ctx, "same", "event"); err != nil {
		t.Fatal(err)
	}
}

// A client may stall inside JSON decoding and never send the rest of its body.
// Closing the workspace must also drain this request before releasing the lock.
func TestCloseWhileRequestBodyStalled(t *testing.T) {
	entered := make(chan struct{})
	c := Config{Directory: t.TempDir(), HTTP: HTTP{Routes: Routes{CreateBots: true}, Authorize: func(r *http.Request) context.Context { close(entered); return r.Context() }}}
	w := openWorkspace(t, c)
	server := httptest.NewServer(w)
	defer server.Close()
	conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = io.WriteString(conn, "POST /api/v1/agents HTTP/1.1\r\nHost: localhost\r\nContent-Length: 800\r\nContent-Type: application/json\r\n\r\n{"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("missing authorization")
	}
	closed := make(chan error, 1)
	go func() { closed <- w.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown waits for the sender")
	}
	openWorkspace(t, c)
}

func TestPostgresComputerIdentityFollowsWorkspace(t *testing.T) {
	c := Config{Directory: t.TempDir(), Services: Services{Computers: true}, Postgres: &Postgres{Pool: sharedPool(t), Namespace: rand.Text(), Key: bytes.Repeat([]byte{1}, 32)}}
	register := func() string {
		w := openWorkspace(t, c)
		creds, err := w.RegisterComputer(t.Context(), ComputerRegistration{Name: "test", ServerURL: "https://example.test"})
		if err != nil {
			t.Fatal(err)
		}
		if err = w.Close(); err != nil {
			t.Fatal(err)
		}
		return creds.ServerPin
	}
	initial := register()
	c.Directory = t.TempDir()
	if initial == "" || register() != initial {
		t.Fatal("pin changed with worker directory")
	}
	c.Postgres = &Postgres{Pool: c.Postgres.Pool, Namespace: rand.Text(), Key: bytes.Repeat([]byte{2}, 32)}
	if register() == initial {
		t.Fatal("workspaces shared identity")
	}
}
