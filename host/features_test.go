//go:build !daemon

package host

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/gateway"
	"github.com/oines/astral/internal/schedule"
	"github.com/oines/astral/internal/wake"
)

func owner(r *http.Request) context.Context { return r.Context() }

func TestSchedulesAndWakeEndpointsAreIndependent(t *testing.T) {
	dir := t.TempDir()
	// Keep real data across all combinations, including disabled services.
	initial := openWorkspace(t, Config{Directory: dir, Services: Services{Schedules: true}})
	bot, err := initial.CreateBot(t.Context(), Bot{Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(time.Hour)
	_, err = initial.runtime.Harness.Schedules.Create(t.Context(), bot.ID, schedule.Input{Title: "saved schedule", Prompt: "check", SessionMode: "new", Enabled: true, Timing: domain.ScheduleTiming{Kind: "once", At: &at}})
	if err != nil {
		t.Fatal(err)
	}
	pc := domain.Computer{Meta: Meta{ID: "saved-computer"}}
	if err := initial.runtime.Store.Save(t.Context(), "computers", &pc.Meta, &pc); err != nil {
		t.Fatal(err)
	}
	if err = initial.Close(); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name                        string
		schedules, wake, management bool
	}{
		{"off", false, false, true},
		{"schedules only", true, false, true},
		{"wake only", false, true, true},
		{"private workers", true, true, false},
		{"both", true, true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := Config{Directory: dir, Services: Services{Computers: true, Schedules: test.schedules, WakeEndpoints: test.wake}, HTTP: HTTP{
				Authorize: owner, Routes: Routes{Overview: true, BotAPI: true, Computers: test.management, Schedules: test.management, WakeEndpoints: test.management}}}
			w := openWorkspace(t, c)
			h := w.runtime.Harness
			if (h.Schedules != nil) != test.schedules || (h.WakeEndpoints != nil) != test.wake || (w.runtime.Hub.Wake != nil) != test.wake {
				t.Fatal("worker or tunnel does not match selected services")
			}
			api := gateway.New(h, nil)
			for path, want := range map[string]bool{"/v1/sessions/{id}": true, "/v1/schedules": test.schedules, "/v1/wake-endpoints": test.wake, "/hooks/{id}": test.wake} {
				if _, ok := api.Contract.Paths[path]; ok != want {
					t.Errorf("Computer route %s present=%t", path, ok)
				}
			}
			for path, enabled := range map[string]bool{"/schedules": test.schedules, "/wake-endpoints": test.wake} {
				mounted := enabled && test.management
				for _, target := range []string{"/api/v1" + path, "/api/v1" + path + "/events", "/api/v1/bot" + path} {
					if _, ok := w.api.Contract.Paths[target]; ok != mounted {
						t.Errorf("HTTP route %s present=%t", target, ok)
					}
				}
				list := httptest.NewRecorder()
				w.ServeHTTP(list, httptest.NewRequest("GET", "/api/v1"+path, nil))
				want := http.StatusNotFound
				if mounted {
					want = http.StatusOK
				}
				if list.Code != want {
					t.Errorf("GET %s: got %d, want %d: %s", path, list.Code, want, list.Body)
				}
			}
			out := httptest.NewRecorder()
			w.ServeHTTP(out, httptest.NewRequest("GET", "/api/v1/bootstrap", nil))
			var view struct {
				Computers []domain.OwnerComputerStatus `json:"computers"`
				Schedules []domain.Schedule            `json:"schedules"`
			}
			wantSchedules, wantComputers := 0, 0
			if test.management {
				wantComputers = 1
				if test.schedules {
					wantSchedules = 1
				}
			}
			if err := json.Unmarshal(out.Body.Bytes(), &view); err != nil || out.Code != 200 ||
				view.Schedules == nil || len(view.Schedules) != wantSchedules || view.Computers == nil || len(view.Computers) != wantComputers {
				t.Fatalf("bootstrap %d: %s", out.Code, out.Body)
			}
		})
	}
}

func TestSeparateHTTPEntryPoints(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		// The scopes can be mounted independently in either direction.
		c := Config{Directory: t.TempDir(), Services: Services{Computers: true}, HTTP: HTTP{Authorize: owner, Routes: Routes{
			Sessions: !enabled, Attachments: enabled, Files: enabled, Diagnostics: enabled, BotAPI: !enabled, ACP: !enabled, BotTokens: enabled, ACPTokens: enabled,
		}}}
		w := openWorkspace(t, c)
		for path, want := range map[string]bool{
			"/sessions/{id}/events": !enabled, "/sessions/{id}/entries/{entry}/images/{index}": !enabled,
			"/files/{id}/content": enabled, "/computers/{id}/files/directory": enabled, "/sessions/{id}/attachments": enabled,
			"/sessions/{id}/attempts/{attempt}/request": enabled, "/sessions/{id}/rollout": enabled,
			"/agents/{id}/bot-api-tokens": enabled, "/agents/{id}/acp-tokens": enabled,
		} {
			if _, ok := w.api.Contract.Paths["/api/v1"+path]; ok != want {
				t.Errorf("route %s present=%t", path, ok)
			}
		}
		for _, path := range []string{"/acp", "/api/v1/bot/self"} {
			out := httptest.NewRecorder()
			w.ServeHTTP(out, httptest.NewRequest("GET", path, nil))
			want := 401
			if enabled {
				want = 404
			}
			if out.Code != want {
				t.Errorf("protocol %s status %d, want %d", path, out.Code, want)
			}
		}
	}
}

func TestComputerSelectionRoutes(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		computers, sessions, selectComputer bool
	}{
		{"sessions without selection", true, true, false},
		{"selection alone", true, false, true},
		{"no service", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := openWorkspace(t, Config{Directory: t.TempDir(), Services: Services{Computers: tc.computers}, HTTP: HTTP{
				Authorize: owner, Routes: Routes{BotAPI: true, Sessions: tc.sessions, Computers: tc.sessions, SelectComputer: tc.selectComputer},
			}})
			for _, prefix := range []string{"/api/v1", "/api/v1/bot"} {
				for path, want := range map[string]bool{
					"/sessions/{id}/computer": tc.computers && tc.selectComputer,
					"/sessions/{id}/model":    tc.sessions,
				} {
					if _, ok := w.api.Contract.Paths[prefix+path]; ok != want {
						t.Errorf("route %s%s present=%t", prefix, path, ok)
					}
				}
			}
		})
	}
}

func TestDeletingComputerStillCleansDormantEndpoints(t *testing.T) {
	w := openWorkspace(t, Config{Directory: t.TempDir(), Services: Services{Computers: true}})
	ctx := t.Context()
	pc := domain.Computer{Meta: Meta{ID: "revoked"}, Revoked: true}
	if err := w.runtime.Store.Save(ctx, "computers", &pc.Meta, &pc); err != nil {
		t.Fatal(err)
	}
	endpoint := domain.WakeEndpoint{Meta: Meta{ID: "existing"}, AgentID: "bot", ComputerID: pc.ID, SessionID: "former"}
	if err := w.runtime.Store.Save(ctx, wake.Kind, &endpoint.Meta, &endpoint); err != nil {
		t.Fatal(err)
	}
	if err := w.runtime.Harness.DeleteComputer(ctx, pc.ID, pc.Revision); err != nil {
		t.Fatal(err)
	}
	if err := w.runtime.Store.Get(ctx, wake.Kind, endpoint.ID, &endpoint); !domain.IsMissing(err) {
		t.Fatalf("endpoint survived deletion: %v", err)
	}
}

func TestIndependentContentRoutes(t *testing.T) {
	for _, files := range []bool{false, true} {
		w := openWorkspace(t, Config{Directory: t.TempDir(), Services: Services{Computers: true}, HTTP: HTTP{Authorize: owner, Routes: Routes{
			Sessions: !files, Diagnostics: files, BotAPI: true, Attachments: !files, Files: files, Models: files, ModelUsage: !files,
		}}})
		for _, prefix := range []string{"/api/v1", "/api/v1/bot"} {
			for path, want := range map[string]bool{
				"/sessions/{id}/history": files, "/sessions/{id}/entries/{entry}": files,
				"/sessions/{id}/attachments": !files, "/files/{id}/content": !files,
				"/computers/{id}/files/directory": files, "/sessions/{id}/computers/{computer}/files/content": files,
			} {
				if _, ok := w.api.Contract.Paths[prefix+path]; ok != want {
					t.Errorf("route %s%s present=%t", prefix, path, ok)
				}
			}
		}
		for path, want := range map[string]bool{"/providers": files, "/usage/models": !files} {
			if _, ok := w.api.Contract.Paths["/api/v1"+path]; ok != want {
				t.Errorf("route %s present=%t", path, ok)
			}
		}
	}
}
