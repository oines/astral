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

func TestAgentHandoffAndIntelligentUIDefaultOffAndPersistPerBot(t *testing.T) {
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
	const persona = "Answer in Chinese"
	bot := save(map[string]string{"name": "New", "persona": persona})
	check := func(handoff, intelligentUI bool) {
		t.Helper()
		if bot.HandoffEnabled != handoff || bot.IntelligentUIEnabled != intelligentUI || bot.Persona != persona {
			t.Fatalf("saved settings: handoff=%t intelligent_ui=%t persona=%q", bot.HandoffEnabled, bot.IntelligentUIEnabled, bot.Persona)
		}
		res := request(t, p.Context, server, http.MethodGet, "/api/v1/agents", nil, true)
		defer res.Body.Close()
		type settings struct {
			ID            string `json:"id"`
			Persona       string `json:"persona"`
			Handoff       *bool  `json:"handoff_enabled"`
			IntelligentUI *bool  `json:"intelligent_ui_enabled"`
		}
		var bots []settings
		if err := json.NewDecoder(res.Body).Decode(&bots); err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("list: status=%d err=%v", res.StatusCode, err)
		}
		values := make(map[string]settings)
		for _, b := range bots {
			values[b.ID] = b
		}
		if got := values[bot.ID].Persona; got != persona {
			t.Fatalf("reloaded persona = %q, want %q", got, persona)
		}
		for _, id := range []string{bot.ID, legacy.ID, p.Agent.ID} {
			if got, want := values[id].Handoff, id == bot.ID && handoff; got == nil || *got != want {
				t.Fatalf("missing or incorrect handoff_enabled for %s, want %t", id, want)
			}
			if got, want := values[id].IntelligentUI, id == bot.ID && intelligentUI; got == nil || *got != want {
				t.Fatalf("missing or incorrect intelligent_ui_enabled for %s, want %t", id, want)
			}
		}
	}
	check(false, false)
	bot.HandoffEnabled = true
	bot = save(bot)
	check(true, false)
	bot.IntelligentUIEnabled = true
	bot = save(bot)
	check(true, true)
	bot.HandoffEnabled = false
	bot = save(bot)
	check(false, true)
	bot.IntelligentUIEnabled = false
	bot = save(bot)
	check(false, false)
}
