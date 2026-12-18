package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/testkit"
)

func TestAgentHandoffDefaultsOffAndPersistsPerBot(t *testing.T) {
	p := testkit.New(t, 0, func(context.Context, int, map[string]any) any {
		t.Error("changing a Bot setting started inference")
		return testkit.Text("unexpected")
	})
	_, server := apiFixture(t, p)
	legacy := domain.Meta{ID: "legacy"}
	if err := p.Store.Save(p.Context, "agents", &legacy, map[string]string{"name": "Legacy"}); err != nil {
		t.Fatal(err)
	}
	save := func(input any) domain.Agent {
		t.Helper()
		res := request(t, p.Context, server, http.MethodPost, "/api/v1/agents", bytes.NewReader(testkit.JSON(input)), true)
		defer res.Body.Close()
		var bot domain.Agent
		if err := json.NewDecoder(res.Body).Decode(&bot); err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("save: status=%d err=%v", res.StatusCode, err)
		}
		return bot
	}
	bot := save(map[string]string{"name": "New"})
	if bot.HandoffEnabled {
		t.Fatal("new Bot enabled handoff by default")
	}
	check := func(enabled bool) {
		t.Helper()
		res := request(t, p.Context, server, http.MethodGet, "/api/v1/agents", nil, true)
		defer res.Body.Close()
		var bots []struct {
			ID      string `json:"id"`
			Handoff *bool  `json:"handoff_enabled"`
		}
		if err := json.NewDecoder(res.Body).Decode(&bots); err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("list: status=%d err=%v", res.StatusCode, err)
		}
		values := make(map[string]*bool)
		for _, b := range bots {
			values[b.ID] = b.Handoff
		}
		for id, want := range map[string]bool{bot.ID: enabled, legacy.ID: false, p.Agent.ID: false} {
			if got := values[id]; got == nil || *got != want {
				t.Fatalf("missing or incorrect handoff_enabled for %s, want %t", id, want)
			}
		}
	}
	check(false)
	for _, enabled := range []bool{true, false} {
		bot.HandoffEnabled = enabled
		bot = save(bot)
		check(enabled)
	}
}
