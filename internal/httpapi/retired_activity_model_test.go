package httpapi

import (
	"context"
	"testing"

	"github.com/oines/astral/internal/testkit"
)

func TestRetiredActivityModelDoesNotCountAsInUse(t *testing.T) {
	p := testkit.New(t, 0, func(context.Context, int, map[string]any) any { t.Error("unexpected model request"); return nil })
	api, _ := apiFixture(t, p)
	bot := p.Agent
	bot.ActivitySummaryMode, bot.ActivitySummaryModelID = "model", "retired"
	if err := p.Store.Save(p.Context, "agents", &bot.Meta, &bot); err != nil {
		t.Fatal(err)
	}
	usage, err := api.usage(p.Context, "models", "retired")
	if err != nil || len(usage.Agents) != 0 {
		t.Fatalf("unused summary selection retained a reference: %+v %v", usage.Agents, err)
	}
	usage, err = api.usage(p.Context, "models", bot.DefaultModelID)
	if err != nil || len(usage.Agents) == 0 {
		t.Fatalf("active model reference lost: %v", err)
	}
}
