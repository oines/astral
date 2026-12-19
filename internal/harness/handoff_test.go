package harness

import (
	"context"
	"strings"
	"testing"

	"github.com/oines/astral/internal/computers"
)

func TestHandoffBotToggleAndContinuation(t *testing.T) {
	f := newFixture(t, 0, func(_ context.Context, n int, request map[string]any) any {
		hasTool := strings.Contains(string(encode(request["tools"])), `"name":"handoff"`)
		if hasTool != (n == 2 || n == 3) {
			t.Errorf("handoff exposure on request %d = %t", n, hasTool)
		}
		if n == 2 {
			return toolReply("h", "handoff", map[string]any{"summary": "resume at step two", "keep_recent": false})
		}
		if n == 3 {
			if len(wireMessagesStartingWith(request, "<current_time>")) != 1 {
				t.Error("handoff should supply a fresh time update")
			}
			body := string(encode(request["messages"]))
			if strings.Count(body, "resume at step two") != 1 || strings.Contains(body, "old details") || strings.Contains(body, "session-history") ||
				strings.Contains(body, "Handoff prepared") || !strings.Contains(body, "same session and run") {
				t.Error("incorrect handoff continuation")
			}
		}
		return textReply("done")
	})
	run := func(id string) {
		t.Helper()
		if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: id, Text: "old details"}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, f.session.ID)
	}
	run("disabled")
	for _, enabled := range []bool{true, false} {
		f.agent.HandoffEnabled = enabled
		if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
			t.Fatal(err)
		}
		rt, err := f.service.open(f.ctx, f.session.ID)
		if err != nil {
			t.Fatal(err)
		}
		p, err := rt.resolveHandoff(f.ctx)
		if err != nil || (p != nil) != enabled || enabled && (len(p.Reminders) != 1 || p.Reminders[0].Threshold != .8 || strings.Contains(p.Reminders[0].Prompt, "history") || !strings.Contains(p.Reminders[0].Prompt, "If the user has asked you to avoid proactive handoffs, continue without using it.")) {
			t.Fatalf("policy: %+v %v", p, err)
		}
		if rt.coreConfig(f.session).MaxParallelTools != 114514 {
			t.Fatal("unexpected host parallelism")
		}
		if enabled {
			run("enabled")
		} else {
			run("disabled-again")
		}
	}
	if f.count() != 4 {
		t.Fatalf("expected three inputs plus one continuation, got %d", f.count())
	}
}

func TestHandoffHistoryGuidanceMatchesCapabilities(t *testing.T) {
	for _, tt := range []struct {
		api, skill bool
		want       string
	}{
		{false, false, ""}, {false, true, ""}, {true, false, "local_api.capabilities_url"}, {true, true, "Use the session-history skill"},
	} {
		discovery := computers.EnvironmentDiscovery{Status: "ok"}
		if tt.skill {
			discovery.Skills = []computers.DiscoveredSkill{{Name: "session-history"}}
		}
		snapshot := map[string]any{"discovery": discovery, "allowed_computers": []map[string]any{}}
		if tt.api {
			snapshot["local_api"] = map[string]string{"capabilities_url": "http://computer/v1/capabilities"}
		}
		for _, after := range []bool{false, true} {
			updates, _ := modelEnvironment(snapshot, environmentMetadata{}, environmentMetadata{}, after)["updates"].([]string)
			if after && tt.want != "" {
				if len(updates) != 1 || !strings.Contains(updates[0], tt.want) {
					t.Fatalf("%+v updates=%v", tt, updates)
				}
			} else if len(updates) != 0 {
				t.Fatalf("unavailable history guidance: %+v", updates)
			}
		}
	}
}
