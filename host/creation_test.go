//go:build !daemon

package host_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/host"
)

func TestCreationCallbacksBeforeSessionPublication(t *testing.T) {
	ctx := t.Context()
	var configured, tools, descriptions atomic.Int32
	failure := errors.New("unavailable host configuration")
	w := open(t, host.Config{
		Directory: t.TempDir(), Services: host.Services{Computers: true},
		HTTP: host.HTTP{Authorize: authorized, Routes: host.Routes{Models: true, Sessions: true}},
		ConfigureSession: func(_ context.Context, scope host.SessionScope) (host.SessionConfig, error) {
			if scope.SessionID == "" || scope.RootSessionID != scope.SessionID || scope.BotID != "bot" {
				t.Errorf("wrong creation scope: %+v", scope)
			}
			if configured.Add(1) == 1 {
				return host.SessionConfig{}, failure
			}
			return host.SessionConfig{Tools: func(context.Context) ([]core.Tool, error) {
				if tools.Add(1) == 1 {
					return nil, failure
				}
				return nil, nil
			}}, nil
		},
		DescribeComputer: func(context.Context, host.ComputerScope) (host.ComputerEnvironment, error) {
			switch descriptions.Add(1) {
			case 1:
				return host.ComputerEnvironment{}, failure
			case 2:
				return host.ComputerEnvironment{DefaultCWD: "relative"}, nil
			default:
				return host.ComputerEnvironment{DefaultCWD: "/tmp"}, nil
			}
		},
	})
	server := httptest.NewServer(w)
	defer server.Close()
	setupModel(t, server.URL, "http://localhost:9876", "fixture")
	device, err := w.RegisterComputer(ctx, host.ComputerRegistration{Name: "device", ServerURL: server.URL, OS: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	bot, err := w.CreateBot(ctx, host.Bot{Meta: host.Meta{ID: "bot"}, Name: "demo", DefaultModelID: "model",
		AllowedComputers: []string{device.ComputerID}, DefaultComputerID: device.ComputerID})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if id, err := w.CreateSession(ctx, bot.ID, "retry"); !errors.Is(err, failure) || id != "" {
			t.Fatalf("unexpected callback result: %q %v", id, err)
		}
	}
	for _, status := range []int{500, 400} {
		request(t, server.URL, "POST", "sessions", `{"agent_id":"bot","title":"retry"}`, status)
	}
	id, err := w.CreateSession(ctx, bot.ID, "retry")
	if err != nil {
		t.Fatal(err)
	}
	if configured.Load() != 5 || tools.Load() != 4 || descriptions.Load() != 3 {
		t.Fatalf("repeated creation callbacks: configure=%d tools=%d describe=%d", configured.Load(), tools.Load(), descriptions.Load())
	}
	var sessions []struct{ ID string }
	if err := json.Unmarshal([]byte(request(t, server.URL, "GET", "sessions", "", 200)), &sessions); err != nil || len(sessions) != 1 || sessions[0].ID != id {
		t.Fatalf("unexpected visible sessions: %+v %v", sessions, err)
	}
}
