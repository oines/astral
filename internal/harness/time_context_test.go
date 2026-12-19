package harness

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

func TestTimeUpdateBoundaries(t *testing.T) {
	start := time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)
	midnight := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, run, zone, reason string
		from, now               time.Time
		want                    bool
	}{
		{"short run", "a", "UTC", "boundary", start, start.Add(5*time.Minute - time.Nanosecond), false},
		{"five minutes", "a", "UTC", "boundary", start, start.Add(5 * time.Minute), true},
		{"next run", "b", "UTC", "boundary", start, start, true},
		{"same offset different zone", "a", "Africa/Abidjan", "boundary", start, start, true},
		{"new day", "a", "UTC", "boundary", midnight.Add(-time.Second), midnight, true},
		{"post compact", "a", "UTC", "after_compact", start, start, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := core.ContextBoundary{Reason: "boundary"}
			prev := appendTimeUpdate(nil, b, "a", "UTC", tc.from)
			b.Context.Request.Messages = append(prev, core.User("unrelated"))
			b.Reason = tc.reason
			for range 2 { // Discarded candidates never consume the update.
				got := appendTimeUpdate(nil, b, tc.run, tc.zone, tc.now)
				if (len(got) == 1) != tc.want || len(got) > 1 {
					t.Fatalf("unexpected time updates: %+v", got)
				}
			}
		})
	}
}

func TestTimeUpdateFollowsRunAndTimezoneAcrossRestart(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("done") })
	setFixtureTimezone(t, f, "Asia/Shanghai")
	for i, id := range []string{"initial", "resumed"} {
		if i == 1 {
			f.restart(t)
		}
		if err := f.service.InitializeSession(f.ctx, f.session.ID); err != nil {
			t.Fatal(err)
		}
		before, err := f.service.InspectContext(f.ctx, f.session.ID)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, m := range before.Request.Messages {
			if m.ContextKind == timeContextKind {
				count++
			}
		}
		if count != i || f.count() != i {
			t.Fatal("idle inspection or refresh should not produce time updates or requests")
		}
		if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: id, Text: "now"}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, f.session.ID)
		state, err := f.coreStore.LoadState(f.ctx, f.session.ID)
		if err != nil {
			t.Fatal(err)
		}
		messages := subagentTestRequest(t, f, f.session.ID).Messages
		last := messages[len(messages)-2]
		var u timeUpdate
		if last.ContextKind != timeContextKind || last.Role != core.RoleUser || json.Unmarshal(last.Metadata, &u) != nil || u.RunID == "" || u.RunID != state.LastRun.ID || u.Zone != "Asia/Shanghai" || last.Content[0].Text != "<current_time>"+u.At.Format(time.RFC3339)+"</current_time>" || !strings.HasSuffix(last.Content[0].Text, "+08:00</current_time>") {
			t.Fatalf("missing time before new input for run %s: %+v", state.LastRun.ID, last)
		}
	}
}

func TestEnvironmentSearchHintsFollowVisibleLimits(t *testing.T) {
	f := newFixture(t, 1, func(context.Context, int, map[string]any) any { return textReply("done") })
	writeEnvironmentFile(t, filepath.Join(f.session.CWD, "AGENTS.md"), "Read this workspace once")
	for i, adapter := range []string{"duckduckgo", "duckduckgo", "searxng"} {
		provider := domain.SearchProvider{Name: "private-provider", Adapter: adapter, BaseURL: "https://example.invalid"}
		if err := f.service.Search.Save(f.ctx, &provider, nil); err != nil {
			t.Fatal(err)
		}
		f.agent.SearchProviderID = provider.ID
		if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
			t.Fatal(err)
		}
		if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: domain.ID("input"), Text: "check"}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, f.session.ID)
		request := subagentTestRequest(t, f, f.session.ID)
		want, hint := 1, "1, 7, 30 or 365"
		if i == 2 {
			want, hint = 2, "1, 30 or 365"
		}
		var latest string
		got := 0
		for _, m := range request.Messages {
			if m.ContextKind != environmentKind {
				continue
			}
			latest = m.Content[0].Text
			if strings.Contains(latest, "Read this workspace once") {
				got++
			}
		}
		if got != want || !strings.Contains(latest, hint) || strings.Contains(latest, provider.ID) || strings.Contains(latest, provider.Name) {
			t.Fatalf("wrong visible search state for %s, workspace copies %d, want %d", adapter, got, want)
		}
	}
}

func TestInheritedChildReusesOnlyMatchingEnvironment(t *testing.T) {
	f := newFixture(t, 1, func(context.Context, int, map[string]any) any { return textReply("done") })
	path := filepath.Join(f.session.CWD, "AGENTS.md")
	writeEnvironmentFile(t, path, "shared guidance")
	parent := subagentTestSeed(t, f)
	for _, changed := range []bool{false, true} {
		if changed {
			writeEnvironmentFile(t, path, "updated guidance")
		}
		child := subagentTestSpawn(t, f, parent, domain.ID("exec"), "Inspect the workspace.", true)
		subagentTestFinished(t, f, child.SessionID)
		r := subagentTestRequest(t, f, child.SessionID)
		body := string(encode(r.Messages))
		if strings.Count(body, "shared guidance") != 1 || strings.Contains(body, "updated guidance") != changed {
			t.Fatal("inherited environment was duplicated or updates were lost")
		}
		for _, kind := range []string{timeContextKind, identityKind} {
			n := 0
			for _, m := range r.Messages {
				if m.ContextKind == kind {
					n++
				}
			}
			if n < 2 {
				t.Fatalf("child did not get its own %s", kind)
			}
		}
	}
}
