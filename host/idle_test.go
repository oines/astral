//go:build !daemon

package host

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/oines/astral-core/models/integration"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/schedule"
)

func TestIdleCloseAndOwnership(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := Config{Directory: t.TempDir(), Lifetime: ctx, Services: Services{Schedules: true}}
	w := openWorkspace(t, c)
	_, leave, err := w.enter(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, closed, err := w.TryCloseIdle(ctx); closed || err != nil {
		t.Fatalf("busy request: %v %v", closed, err)
	}
	leave()
	bot, err := w.CreateBot(ctx, Bot{Name: "scheduled"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(time.Hour).UTC()
	_, err = w.runtime.Harness.Schedules.Create(ctx, bot.ID, schedule.Input{SessionMode: "new", Title: "later", Prompt: "next", Enabled: true, Timing: domain.ScheduleTiming{Kind: "once", At: &at}})
	if err != nil {
		t.Fatal(err)
	}
	next, closed, err := w.TryCloseIdle(ctx)
	if !closed || err != nil || !next.Equal(at) {
		t.Fatalf("idle close: %v %v %v", next, closed, err)
	}
	if _, err = w.GetBot(ctx, bot.ID); err == nil {
		t.Fatal("admitted after idle close")
	}
	c.ResumeFromIdle = true
	w = openWorkspace(t, c)
	cancel()
	if _, err = w.GetBot(t.Context(), bot.ID); err == nil {
		t.Fatal("admitted after revocation")
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	c.Lifetime = nil
	w = openWorkspace(t, c)
	if _, err = w.GetBot(t.Context(), bot.ID); err != nil {
		t.Fatal(err)
	}
}

func TestIdleCloseCannotCancelAcceptedRun(t *testing.T) {
	ctx := t.Context()
	entered := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	srv := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		out.Header().Set("Content-Type", "application/json")
		fmt.Fprint(out, `{"id":"answer","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"completed"}}]}`)
	}))
	defer srv.Close()
	w := openWorkspace(t, Config{Directory: t.TempDir()})
	defer unblock()
	p, err := w.SaveProvider(ctx, Provider{Name: "fixture", Config: integration.ProviderConfig{Protocol: "openai-completions", Dialect: "openai", BaseURL: srv.URL}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m, err := w.SaveModel(ctx, ModelProfile{Name: "fixture", ProviderID: p.ID, Config: integration.ModelConfig{ModelID: "fixture", Recommendations: map[string]json.RawMessage{"context_window": []byte("32768"), "max_output_tokens": []byte("2048"), "streaming": []byte("false")}}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := w.CreateBot(ctx, Bot{Name: "demo", DefaultModelID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	id, err := w.CreateSession(ctx, b.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err := w.Submit(ctx, id, Input{ID: "one", Text: "hi"}); err != nil || receipt.Error != "" {
		t.Fatalf("submit %+v %v", receipt, err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("model not called")
	}
	if _, closed, err := w.TryCloseIdle(ctx); err != nil || closed {
		t.Fatalf("closed busy workspace %v %v", closed, err)
	}
	unblock()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		_, closed, err := w.TryCloseIdle(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if closed {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("completed workspace did not become idle")
}

func TestIdleCloseRetainsTemporaryGrace(t *testing.T) {
	w := openWorkspace(t, Config{Directory: t.TempDir(), Services: Services{Computers: true}})
	w.runtime.Hub.ArmTemporaryTimers("test", time.Now().Add(time.Hour))
	if _, closed, err := w.TryCloseIdle(t.Context()); err != nil || closed {
		t.Fatalf("lost temporary clock %v %v", closed, err)
	}
	w.runtime.Hub.Forget("test")
	if _, closed, err := w.TryCloseIdle(t.Context()); err != nil || !closed {
		t.Fatalf("empty runtime retained %v %v", closed, err)
	}
}

func TestExpiredOwnerNeverStarts(t *testing.T) {
	life, end := context.WithCancel(t.Context())
	end()
	if w, err := Open(t.Context(), Config{Lifetime: life}); err != context.Canceled || w != nil {
		t.Fatalf("got %v %v", w, err)
	}
}

func TestIdleCheckDoesNotBlockAdmissionOrShutdown(t *testing.T) {
	pool := sharedPool(t)
	pool.SetMaxOpenConns(1)
	w := openWorkspace(t, Config{Directory: t.TempDir(), Postgres: &Postgres{
		Pool: pool, Namespace: rand.Text(), Key: make([]byte, 32),
	}})
	conn, err := pool.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waits := pool.Stats().WaitCount
	done := make(chan error, 1)
	go func() {
		_, _, err := w.TryCloseIdle(t.Context())
		done <- err
	}()
	for deadline := time.Now().Add(2 * time.Second); pool.Stats().WaitCount == waits; {
		if time.Now().After(deadline) {
			t.Fatal("idle check never waited for a connection")
		}
		time.Sleep(time.Millisecond)
	}
	joined := make(chan error, 1)
	go func() {
		_, leave, err := w.enter(t.Context())
		if err == nil {
			leave()
			err = w.Close()
		}
		joined <- err
	}()
	select {
	case err := <-joined:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("idle check blocked admission or shutdown")
	}
	if err := <-done; err == nil {
		t.Fatal("shutdown should cancel the blocked query")
	}
}
