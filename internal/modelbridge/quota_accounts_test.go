package modelbridge

import (
	"net/http"
	"testing"

	"github.com/oines/astral/internal/domain"
)

func TestProviderQuotaAccountBalances(t *testing.T) {
	for _, test := range []struct {
		id, url, body, currency string
		amount                  float64
	}{
		{"opencode", "https://opencode.ai/console/api/billing/status", `{"availableMicroCents":"4250000000","balanceMicroCents":"1000000000"}`, "USD", 42.5},
		{"huggingface", "https://huggingface.co/api/settings/billing/credits", `{"balanceUsd":0}`, "USD", 0},
		{"zhipu", "https://open.bigmodel.cn/api/biz/account/query-customer-account-report", `{"code":200,"data":{"balance":30,"availableBalance":22.45,"frozenBalance":"7.55"}}`, "CNY", 22.45},
	} {
		t.Run(test.id, func(t *testing.T) {
			p := domain.Provider{PresetID: test.id, BaseURL: FindPreset(test.id).BaseURL}
			e, ok := providerQuotaEndpoint(p)
			if !ok || e.rawAuth || e.url != test.url {
				t.Fatalf("account endpoint: %s", e.url)
			}
			q := e.parse([]byte(test.body))
			if len(q.Balances) == 0 || q.Balances[0] != (domain.QuotaBalance{Label: "available", Amount: test.amount, Currency: test.currency}) || len(q.Windows) != 0 {
				t.Fatalf("unexpected quota: %+v", q)
			}
			if test.id == "opencode" && (len(q.Balances) != 2 || q.Balances[1] != (domain.QuotaBalance{Label: "prepaid", Amount: 10, Currency: "USD"})) {
				t.Fatalf("prepaid balance mixed with credit line: %+v", q)
			}
			if q := e.parse([]byte(`{"code":403,"error":"forbidden"}`)); len(q.Balances) != 0 {
				t.Fatalf("missing amount reported as zero: %+v", q)
			}
			p.BaseURL = "https://proxy.example.com/v1"
			if _, ok := providerQuotaEndpoint(p); ok {
				t.Fatal("must not send a proxy key to the upstream account")
			}
		})
	}
	if _, ok := providerQuotaEndpoint(domain.Provider{PresetID: "huggingface", BaseURL: FindPreset("huggingface").BaseURL, HeaderNames: []string{"x-hf-bill-to"}}); ok {
		t.Fatal("organization billed to personal account")
	}
}

func TestProviderQuotaMistral(t *testing.T) {
	q := mistralQuota([]byte(`{
		"api_keys":[{"limits":[
			{"amount":"100","used":"42.17","currency":"EUR","product":"api","period":"month","period_count":"1","resets_at":"2027-01-01T00:00:00Z"},
			{"amount":"50","used":"50","currency":"EUR","product":"vibe_code","period":"none"}
		]}],
		"user":{"limits":[
			{"amount":60,"used":60,"currency":"EUR","product":"all","products":["vibe_code"],"period":"none"},
			{"amount":50,"used":75,"currency":"EUR","product":"all","products":["api","vibe_code"],"period":"none"}
		]}
	}`))
	if len(q.Windows) != 2 || q.Windows[0].Label != "key:1mo" || *q.Windows[0].Remaining != 57.83 || q.Windows[0].ResetsAt == nil || q.Windows[1].Label != "account" || q.Windows[1].RemainingPercent != 0 {
		t.Fatalf("API and owner limits: %+v", q)
	}
}

func TestProviderQuotaMistralSharedLimit(t *testing.T) {
	q := mistralQuota([]byte(`{
		"api_keys":[{"limits":[{"amount":40,"used":10,"currency":"USD","product":"api","period":"none"}]}],
		"blocked":{"api":{"reason":"spend_limit_workspace","limit":{"amount":500,"currency":"USD","resets_at":"2027-01-01T00:00:00Z"}}}
	}`))
	if len(q.Windows) != 2 || q.Windows[0].RemainingPercent != 75 || q.Windows[1].Label != "budget" || q.Windows[1].RemainingPercent != 0 || *q.Windows[1].Total != 500 || q.Windows[1].ResetsAt == nil {
		t.Fatalf("shared budget did not constrain the API key: %+v", q)
	}
	for _, body := range []string{
		`{"api_keys":[],"blocked":{"vibe":{"reason":"spend_limit_org","limit":{"amount":10,"currency":"EUR"}}}}`,
		`{"api_keys":[],"blocked":{"api":{"reason":"spend_limit_org","limit":null}}}`,
		`{"api_keys":[],"blocked":{"api":{"reason":"billing_hold","limit":{"amount":10,"currency":"EUR"}}}}`,
	} {
		if q := mistralQuota([]byte(body)); q.Status != "unsupported" || len(q.Windows) != 0 {
			t.Fatalf("reported a refusal as an exhausted API allowance: %+v", q)
		}
	}
}

func TestProviderQuotaMistralIncludedBudget(t *testing.T) {
	b := testBridge(t)
	p := domain.Provider{PresetID: "mistral", BaseURL: FindPreset("mistral").BaseURL, CredentialID: quotaFixtureKey(t, b, "fixture")}
	calls := 0
	b.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatal("expected the existing API key")
		}
		switch r.URL.String() {
		case "https://api.mistral.ai/v1/billing/spending-limits/me":
			return authResponse(200, `{"api_keys":[],"user":null}`), nil
		case "https://api.mistral.ai/v1/billing/budget":
			return authResponse(200, `{
				"api_budget":{"included":"true","usage_percentage":"42.5","reset_at":"2027-01-01T00:00:00Z",
					"windows":[{"name":"month","included":true,"usage_percentage":42.5},
					           {"name":"week","included":true,"usage_percentage":0,"resets_at":null}]},
				"vibe_budget":{"included":true,"usage_percentage":99}
			}`), nil
		default:
			t.Fatalf("unexpected billing route: %s", r.URL)
			return nil, nil
		}
	})}
	q, err := b.FetchProviderQuota(t.Context(), p)
	if err != nil || calls != 2 || len(q.Windows) != 2 || q.Windows[0].Label != "1w" || q.Windows[0].RemainingPercent != 100 || q.Windows[0].ResetsAt != nil ||
		q.Windows[1].Label != "1mo" || q.Windows[1].RemainingPercent != 57.5 || q.Windows[1].ResetsAt == nil {
		t.Fatalf("unexpected plan usage: %+v %v", q, err)
	}
	if q := mistralBudget([]byte(`{"api_budget":{"included":false,"usage_percentage":0}}`)); q.Status != "unsupported" || len(q.Windows) != 0 {
		t.Fatalf("missing allowance reported as full: %+v", q)
	}
	calls = 0
	b.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return authResponse(403, ""), nil
	})}
	if q, err := b.FetchProviderQuota(t.Context(), p); err != nil || calls != 1 || q.Status != "forbidden" {
		t.Fatalf("unexpected second request after authentication denial: %+v %v", q, err)
	}
}
