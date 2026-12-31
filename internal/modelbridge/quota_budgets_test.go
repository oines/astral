package modelbridge

import (
	"testing"

	"github.com/oines/astral/internal/domain"
)

func TestProviderQuotaKeyBudgets(t *testing.T) {
	for _, tt := range []struct {
		name      string
		parse     func([]byte) domain.ProviderQuota
		body      string
		period    string
		unit      string
		remaining float64
		total     float64
		percent   float64
		at        int64
		kind      string
	}{
		{"OpenRouter uses the enforced budget", openRouterQuota, `{"data":{"limit":300,"limit_remaining":120,"effective_budget":{"limit_usd":50,"remaining_usd":10,"reset_interval":"weekly","resets_at":"2026-01-01T00:00:00Z"}}}`, "1w", "USD", 10, 50, 20, 1767225600, "reset"},
		{"OpenRouter legacy per-key budget", openRouterQuota, `{"data":{"limit":50,"limit_remaining":0,"usage":525,"limit_reset":"daily"}}`, "1d", "USD", 0, 50, 0, 0, "reset"},
		{"LiteLLM current spend only", liteLLMQuota, `{"info":{"max_budget":50,"spend":5,"total_spend":117,"budget_duration":"1mo","budget_reset_at":"2026-01-01T00:00:00Z"}}`, "1mo", "USD", 45, 50, 90, 1767225600, "reset"},
		{"LiteLLM lifetime cap", liteLLMQuota, `{"info":{"max_budget":500,"spend":501}}`, "budget", "USD", 0, 500, 0, 0, "reset"},
		{"LiteLLM windows without a simple cap", liteLLMQuota, `{"info":{"spend":5,"max_budget":null,"budget_limits":[{"budget_duration":"24h","max_budget":10}],"budget_limits_usage":{"24h":{"current_spend":0}}}}`, "1d", "USD", 10, 10, 100, 0, "reset"},
		{"New API explicit expiry", newAPIQuota, `{"code":true,"data":{"total_granted":15000,"total_available":15000,"expires_at":1767225600,"unlimited_quota":false}}`, "budget", "quota", 15000, 15000, 100, 1767225600, "expiry"},
		{"Ollama included period", ollamaQuota, `{"included":{"allowance_usd":100,"balance_usd":72.5,"period":{"until":"2026-01-01T00:00:00Z"}}}`, "1mo", "USD", 72.5, 100, 72.5, 1767225600, "reset"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			q := tt.parse([]byte(tt.body))
			if len(q.Windows) != 1 || len(q.Balances) != 0 {
				t.Fatalf("quota = %+v", q)
			}
			w := q.Windows[0]
			if w.Label != tt.period || w.Unit != tt.unit || w.Remaining == nil || *w.Remaining != tt.remaining ||
				w.Total == nil || *w.Total != tt.total || w.RemainingPercent != tt.percent || w.ResetKind != tt.kind {
				t.Fatalf("window = %+v", w)
			}
			if (w.ResetsAt == nil) != (tt.at == 0) || w.ResetsAt != nil && w.ResetsAt.Unix() != tt.at {
				t.Fatalf("reset time = %v", w.ResetsAt)
			}
		})
	}
}

func TestProviderQuotaLiteLLMIndependentWindows(t *testing.T) {
	q := liteLLMQuota([]byte(`{"info":{
		"max_budget":500,"spend":100,"total_spend":890,
		"budget_limits":[
			{"budget_duration":"5h","max_budget":2,"reset_at":"2026-01-01T00:00:00Z"},
			{"budget_duration":"24h","max_budget":10},
			{"budget_duration":"7d","max_budget":50},
			{"budget_duration":"30d","max_budget":100,"reset_at":"2026-02-01T00:00:00Z"}
		],
		"budget_limits_usage":{
			"30d":{"current_spend":75},
			"5h":{"current_spend":3},
			"7d":{"current_spend":20}
		}
	}}`))
	// A missing counter must not inherit the key spend or appear as a full window.
	if q.Status != "" || len(q.Windows) != 4 {
		t.Fatalf("quota = %+v", q)
	}
	for i, want := range []struct {
		label string
		left  float64
		at    int64
	}{
		{"budget", 400, 0},
		{"5h", 0, 1767225600},
		{"1w", 30, 0},
		{"1mo", 25, 1769904000},
	} {
		w := q.Windows[i]
		if w.Label != want.label || w.Unit != "USD" || w.Remaining == nil || *w.Remaining != want.left ||
			(w.ResetsAt == nil) != (want.at == 0) || w.ResetsAt != nil && w.ResetsAt.Unix() != want.at {
			t.Errorf("window %d = %+v", i, w)
		}
	}
}

func TestProviderQuotaMissingBudgetIsNotZero(t *testing.T) {
	for _, tt := range []struct {
		parse        func([]byte) domain.ProviderQuota
		body, status string
	}{
		{openRouterQuota, `{"data":{"usage":12,"limit":null,"limit_remaining":null}}`, "unsupported"},
		{openRouterQuota, `{"data":{"limit":12,"limit_remaining":null}}`, ""},
		{openRouterCredits, `{"data":{"total_credits":10}}`, ""},
		{liteLLMQuota, `{"info":{"max_budget":null,"spend":0}}`, "unsupported"},
		{liteLLMQuota, `{"info":{"max_budget":42}}`, ""},
		{liteLLMQuota, `{"info":{"max_budget":null,"spend":0,"budget_limits":[{"budget_duration":"24h","max_budget":42}]}}`, "unsupported"},
		{newAPIQuota, `{"data":{"unlimited_quota":true,"total_granted":0,"total_available":0}}`, "unlimited"},
		{newAPIQuota, `{"success":false,"data":{"total_granted":10,"total_available":1}}`, ""},
		{ollamaQuota, `{"included":{"session":{"resets_at":"2026-01-01T00:00:00Z"}}}`, ""},
	} {
		q := tt.parse([]byte(tt.body))
		if q.Status != tt.status || len(q.Windows)+len(q.Balances) > 0 {
			t.Errorf("result for %s = %+v", tt.body, q)
		}
	}
}

func TestProviderQuotaNewAPIOptionalAccountBalance(t *testing.T) {
	q := newAPIQuota([]byte(`{"code":true,"data":{"unlimited_quota":true,"total_granted":0,"total_available":0,"user_quota":{"total_available":1400,"total_used":2300}}}`))
	if q.Status != "" || len(q.Windows) != 0 || len(q.Balances) != 1 ||
		q.Balances[0] != (domain.QuotaBalance{Label: "account", Currency: "quota", Amount: 1400}) {
		t.Fatalf("uncapped key = %+v", q)
	}
	q = newAPIQuota([]byte(`{"code":true,"data":{"unlimited_quota":false,"total_granted":100,"total_available":80,"user_quota":{"total_available":0}}}`))
	if len(q.Windows) != 1 || q.Windows[0].RemainingPercent != 80 || len(q.Balances) != 1 || q.Balances[0].Amount != 0 {
		t.Fatalf("separate key cap and account balance = %+v", q)
	}
}

func TestProviderQuotaPurchasedCredits(t *testing.T) {
	q := ollamaQuota([]byte(`{"included":{"session":{"remaining_percent":75,"resets_at":"2026-01-01T00:00:00Z"},"weekly":{"remaining_percent":0}},"purchased":{"balance_usd":25}}`))
	if len(q.Windows) != 2 || q.Windows[0].Label != "session" || q.Windows[0].RemainingPercent != 75 ||
		q.Windows[0].ResetsAt == nil || q.Windows[1].Label != "1w" || q.Windows[1].RemainingPercent != 0 ||
		len(q.Balances) != 1 || q.Balances[0] != (domain.QuotaBalance{Label: "cash", Currency: "USD", Amount: 25}) {
		t.Fatalf("legacy plan = %+v", q)
	}
	credit := openRouterCredits([]byte(`{"data":{"total_credits":101,"total_usage":105}}`))
	if len(credit.Windows) != 0 || len(credit.Balances) != 1 || credit.Balances[0] != (domain.QuotaBalance{Label: "available", Currency: "USD", Amount: -4}) {
		t.Fatalf("account balance = %+v", credit)
	}
}
