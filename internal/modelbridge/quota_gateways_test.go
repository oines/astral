package modelbridge

import (
	"net/http"
	"testing"

	"github.com/oines/astral/internal/domain"
)

func TestProviderQuotaMagpieOnlySharedKeyLimits(t *testing.T) {
	b := testBridge(t)
	p := domain.Provider{PresetID: "magpie", BaseURL: "https://gateway.example/office/v1", CredentialID: quotaFixtureKey(t, b, "fixture")}
	b.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://gateway.example/office/v1/magpie/limit" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatalf("unexpected gateway route: %s", r.URL)
		}
		return authResponse(200, `{"limited":true,"limits":[
			{"period":"hours","hours":5,"tokenLimit":2000,"tokensLeft":800,"reset":"2027-02-01T06:00:00Z"},
			{"period":"week","models":["codex/*"],"tokenLimit":2000,"tokensLeft":0}
		],"issuerLimits":[{"period":"month","costLimit":20,"costLeft":5}]}`), nil
	})}
	q, err := b.FetchProviderQuota(t.Context(), p)
	if err != nil || len(q.Windows) != 2 || q.Windows[0].Label != "5h" || q.Windows[0].RemainingPercent != 40 || q.Windows[0].Unit != "tokens" || q.Windows[0].ResetsAt == nil ||
		q.Windows[1].Label != "1mo" || q.Windows[1].RemainingPercent != 25 || q.Windows[1].Unit != "USD" {
		t.Fatalf("shared gateway quota: %+v, err=%v", q, err)
	}
	for _, tt := range []struct {
		body, status string
		count        int
	}{
		{`{"limited":false}`, "unlimited", 0},
		{`{"limited":true,"limit":{"period":"month","models":["a/*"],"tokenLimit":100,"tokensLeft":0}}`, "unsupported", 0},
		{`{"limited":true,"limit":{"period":"month","unread":"not available","costLimit":100,"costLeft":0}}`, "", 0},
		{`{"limited":false,"issuerLimits":[{"period":"month","tokenLimit":100,"tokensLeft":0}]}`, "", 1},
		{`{"limited":true,"limits":[{"issuer":true,"period":"month","tokenLimit":100,"tokensLeft":0}],"issuerLimits":[{"period":"month","tokenLimit":100,"tokensLeft":0}]}`, "", 1},
	} {
		got := magpieQuota([]byte(tt.body))
		if got.Status != tt.status || len(got.Windows) != tt.count {
			t.Errorf("result for %s: %+v", tt.body, got)
		}
	}
}

func TestProviderQuotaFireworksUnambiguousAccount(t *testing.T) {
	b := testBridge(t)
	p := domain.Provider{PresetID: "fireworks", BaseURL: FindPreset("fireworks").BaseURL, CredentialID: quotaFixtureKey(t, b, "fixture")}
	accounts := `{"accounts":[{"name":"accounts/only-account"}],"totalSize":1}`
	spend := `{"name":"accounts/only-account/quotas/monthly-spend-usd","value":"100","maxValue":"500","usage":25}`
	calls := 0
	b.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Host != "api.fireworks.ai" {
			t.Fatal("wrong connection credentials or destination")
		}
		switch r.URL.Path {
		case "/v1/accounts":
			if r.URL.Query().Get("readMask") != "name" || r.URL.Query().Get("pageSize") != "2" {
				t.Error("account discovery read unnecessary fields")
			}
			return authResponse(200, accounts), nil
		case "/v1/accounts/only-account/quotas/monthly-spend-usd":
			if r.URL.RawQuery != "" {
				t.Errorf("account list query leaked into spend request: %s", r.URL)
			}
			return authResponse(200, spend), nil
		default:
			t.Fatalf("unexpected route: %s", r.URL)
			return nil, errQuota
		}
	})}
	q, err := b.FetchProviderQuota(t.Context(), p)
	if err != nil || calls != 2 || len(q.Windows) != 1 || q.Windows[0].RemainingPercent != 75 || q.Windows[0].ResetsAt != nil || q.Windows[0].Unit != "USD" {
		t.Fatalf("monthly spend cap: %+v, err=%v", q, err)
	}
	spend = `{"name":"accounts/someone-else/quotas/monthly-spend-usd","value":"100","usage":50}`
	if q, err = b.FetchProviderQuota(t.Context(), p); err == nil || len(q.Windows) > 0 {
		t.Fatal("accepted a different account's quota")
	}
	for _, accounts = range []string{
		`{"accounts":[{"name":"accounts/first"},{"name":"accounts/second"}]}`,
		`{"accounts":[{"name":"accounts/only-account"}],"nextPageToken":"more"}`,
		`{"accounts":[{"name":"accounts/only-account"}],"totalSize":2}`,
		`{"accounts":[{"name":"accounts/../other"}]}`,
		`{"accounts":[]}`,
	} {
		calls = 0
		q, err = b.FetchProviderQuota(t.Context(), p)
		if err != nil || calls != 1 || q.Status != "unsupported" {
			t.Fatalf("ambiguous account: %s, calls=%d, quota=%+v, err=%v", accounts, calls, q, err)
		}
	}
}
