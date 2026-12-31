package modelbridge

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

func quotaFixtureKey(t *testing.T, b *Bridge, secret string) (id string) {
	t.Helper()
	if err := b.Store.Update(t.Context(), func(tx *persistence.Tx) error {
		var err error
		id, err = tx.PutSecret(t.Context(), secret)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return
}

func TestProviderQuotaPlanWindows(t *testing.T) {
	at := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name     string
		parse    func([]byte) domain.ProviderQuota
		body     string
		windows  []domain.QuotaWindow
		balances []domain.QuotaBalance
	}{
		{
			"Codex actual periods and separate credits", codexQuota,
			`{"rate_limit":{"primary_window":{"limit_window_seconds":10800,"used_percent":10,"reset_at":1798761600},"secondary_window":{"limit_window_seconds":604800,"used_percent":76}},"code_review_rate_limit":{"primary_window":{"used_percent":100}},"credits":{"balance":"24.50"}}`,
			[]domain.QuotaWindow{{Label: "3h", RemainingPercent: 90, ResetKind: "reset", ResetsAt: &at}, {Label: "1w", RemainingPercent: 24, ResetKind: "reset"}},
			[]domain.QuotaBalance{{Label: "available", Amount: 24.5, Currency: "credits"}},
		}, {
			"Codex workspace member budget reports remaining directly", codexQuota,
			`{"spend_control":{"individual_limit":{"unit":"usd","remaining_percent":68,"used_percent":32,"reset_at":1798761600}},"credits":{"unlimited":true,"balance":"0"}}`,
			[]domain.QuotaWindow{{Label: "individual", RemainingPercent: 68, ResetKind: "reset", ResetsAt: &at}}, nil,
		}, {
			"OpenCode Go independent periods", openCodeQuota,
			`{"usage":{"monthly":{"percent":40},"rolling":{"percent":0,"resetsAt":"2027-01-01T00:00:00Z"},"weekly":{"percent":100,"status":"rate-limited"}}}`,
			[]domain.QuotaWindow{{Label: "5h", RemainingPercent: 100, ResetKind: "reset", ResetsAt: &at}, {Label: "1w", RemainingPercent: 0, ResetKind: "reset"}, {Label: "1mo", RemainingPercent: 60, ResetKind: "reset"}}, nil,
		}, {
			"MiniMax no interval restriction", miniMaxQuota,
			`{"base_resp":{"status_code":0},"model_remains":[{"model_name":"general","current_interval_status":3,"current_interval_used_percent":"100%","current_weekly_status":1,"current_weekly_used_percent":"22.5%","weekly_end_time":1798761600000}]}`,
			[]domain.QuotaWindow{{Label: "1w", RemainingPercent: 77.5, ResetKind: "reset", ResetsAt: &at}}, nil,
		}, {
			"MiniMax explicit exhaustion", miniMaxQuota,
			`{"model_remains":[{"model_name":"general","current_interval_status":2,"end_time":1798761600000}]}`,
			[]domain.QuotaWindow{{Label: "5h", RemainingPercent: 0, ResetKind: "reset", ResetsAt: &at}}, nil,
		}, {
			"MiMo untouched plan and UTC expiry", mimoPlanQuota,
			`{"quota":{"total_credits":10000,"remaining_credits":10000,"used_credits":0},"period":{"end_at":"2027-01-01 00:00:00"}}`,
			[]domain.QuotaWindow{{Label: "period", Unit: "credits", Remaining: new(10000.0), Total: new(10000.0), RemainingPercent: 100, ResetKind: "expiry", ResetsAt: &at}}, nil,
		}, {
			"GLM excludes MCP and sorts bursts before weekly", glmQuota,
			`{"success":true,"data":{"limits":[{"type":"TIME_LIMIT","unit":5,"number":1,"percentage":100},{"type":"CREDIT_LIMIT","unit":6,"number":1,"usage":1000,"remaining":200,"percentage":80},{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":75,"nextResetTime":1798761600000}]}}`,
			[]domain.QuotaWindow{{Label: "5h", RemainingPercent: 25, ResetKind: "recovery", ResetsAt: &at}, {Label: "1w", RemainingPercent: 20, Remaining: new(200.0), Total: new(1000.0), Unit: "credits", ResetKind: "reset"}}, nil,
		}, {
			"Kimi count wins over contradictory zero ratio", kimiQuota,
			`{"limits":[{"window":{"duration":300,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"limit":"100","used":"100","resetTime":"2027-01-01T00:00:00Z"}}],"usages":{"limit_5h":{"used_ratio":0},"limit_month_total":{"used_ratio":0.1},"limit_month_code":{"used_ratio":0.01}}}`,
			[]domain.QuotaWindow{{Label: "5h", RemainingPercent: 0, ResetKind: "reset", ResetsAt: &at}, {Label: "1mo", RemainingPercent: 90, ResetKind: "reset"}}, nil,
		}, {
			"Kimi explicitly reported week", kimiQuota,
			`{"usage":{"limit":"100","remaining":"85","resetTime":"2027-01-01T00:00:00Z"},"usages":{"limit_7d":{"used_ratio":0.15}}}`,
			[]domain.QuotaWindow{{Label: "1w", RemainingPercent: 85, ResetKind: "reset", ResetsAt: &at}}, nil,
		}, {
			"Command Code absolute window usage and monthly balance", commandCodeQuota,
			`{"windowLimits":{"limited":true,"fiveHour":{"cap":20,"used":10,"resetAt":"2027-01-01T00:00:00Z"},"weekly":{"cap":40,"used":2,"resetAt":1798761600000}},"credits":{"monthlyCredits":15.5,"purchasedCredits":5,"freeCredits":0}}`,
			[]domain.QuotaWindow{{Label: "5h", Unit: "USD", RemainingPercent: 50, Total: new(20.0), Remaining: new(10.0), ResetKind: "reset", ResetsAt: &at}, {Label: "1w", Unit: "USD", RemainingPercent: 95, Total: new(40.0), Remaining: new(38.0), ResetKind: "reset", ResetsAt: &at}},
			[]domain.QuotaBalance{{Label: "available", Amount: 20.5, Currency: "USD"}, {Label: "monthly", Amount: 15.5, Currency: "USD"}, {Label: "cash", Amount: 5, Currency: "USD"}, {Label: "bonus", Amount: 0, Currency: "USD"}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.parse([]byte(tt.body))
			if !reflect.DeepEqual(got.Windows, tt.windows) || !reflect.DeepEqual(got.Balances, tt.balances) {
				t.Fatalf("unexpected quota %s", raw(got))
			}
		})
	}
}

func TestProviderQuotaBalances(t *testing.T) {
	for _, tt := range []struct {
		preset, base, body string
		balances           []domain.QuotaBalance
	}{
		{"deepseek", "https://api.deepseek.com", `{"balance_infos":[{"currency":"CNY","total_balance":"126.8","topped_up_balance":"100","granted_balance":"26.8"},{"currency":"USD","total_balance":"0.00"}]}`,
			[]domain.QuotaBalance{{Label: "available", Currency: "CNY", Amount: 126.8}, {Label: "cash", Currency: "CNY", Amount: 100}, {Label: "bonus", Currency: "CNY", Amount: 26.8}, {Label: "available", Currency: "USD", Amount: 0}}},
		{"moonshot", "https://api.moonshot.ai/v1", `{"data":{"available_balance":4.22,"voucher_balance":4.22,"cash_balance":-1.12}}`,
			[]domain.QuotaBalance{{Label: "available", Currency: "USD", Amount: 4.22}, {Label: "cash", Currency: "USD", Amount: -1.12}, {Label: "bonus", Currency: "USD", Amount: 4.22}}},
		{"moonshot", "https://api.moonshot.cn/v1", `{"data":{"available_balance":0}}`,
			[]domain.QuotaBalance{{Label: "available", Currency: "CNY", Amount: 0}}},
		{"mimo", "https://api.xiaomimimo.com/v1", `{"balance_infos":[{"currency":"CNY","total_available":"50.50","cash_balance":"30.50","gift_balance":"10","credit_available":"10","frozen_balance":"2.50"}]}`,
			[]domain.QuotaBalance{{Label: "available", Currency: "CNY", Amount: 48}, {Label: "cash", Currency: "CNY", Amount: 30.5}, {Label: "bonus", Currency: "CNY", Amount: 10}, {Label: "credit", Currency: "CNY", Amount: 10}, {Label: "frozen", Currency: "CNY", Amount: 2.5}}},
	} {
		p := domain.Provider{PresetID: tt.preset, BaseURL: tt.base}
		ep, ok := providerQuotaEndpoint(p)
		if !ok {
			t.Fatalf("unsupported %v", p)
		}
		got := ep.parse([]byte(tt.body))
		if len(got.Windows) != 0 || !reflect.DeepEqual(got.Balances, tt.balances) {
			t.Errorf("%s unexpected result %s", tt.base, raw(got))
		}
	}
}

func TestProviderQuotaTargetsAndAuthorization(t *testing.T) {
	b := testBridge(t)
	key := quotaFixtureKey(t, b, "fixture")
	oauth := quotaFixtureKey(t, b, string(raw(oauthTokens{AccessToken: "fixture", AccountID: "account-A", ExpiresAt: time.Now().Add(time.Hour)})))
	for _, tt := range []struct{ preset, base, url string }{
		{"codex", "", "https://chatgpt.com/backend-api/wham/usage"},
		{"mimo-token-plan", "https://token-plan-sgp.xiaomimimo.com/v1/", "https://token-plan-sgp.xiaomimimo.com/v1/platform/token_plan"},
		{"mimo", "", "https://api.xiaomimimo.com/v1/platform/balance"},
		{"minimax-token-plan", "https://api.minimax.cn/anthropic/v1", "https://api.minimax.cn/backend/account/token_plan/remains_percent"},
		{"minimax-token-plan", "", "https://api.minimax.io/backend/account/token_plan/remains_percent"},
		{"opencode-go", "", "https://opencode.ai/inference/go/v1/usage"},
		{"zai-coding-plan", "", "https://api.z.ai/api/monitor/usage/quota/limit"},
		{"zhipu-coding-plan", "", "https://open.bigmodel.cn/api/monitor/usage/quota/limit"},
		{"kimi-code", "", "https://api.kimi.com/coding/v1/usages"},
		{"commandcode", "", "https://api.commandcode.ai/v1/billing/credits"},
		{"deepseek", "", "https://api.deepseek.com/user/balance"},
		{"moonshot", "", "https://api.moonshot.cn/v1/users/me/balance"},
		{"openrouter", "", "https://openrouter.ai/api/v1/key"},
		{"ollama", "https://ollama.com/v1", "https://ollama.com/api/balance"},
		{"newapi", "https://gateway.example/tenant/v1", "https://gateway.example/tenant/api/usage/token"},
		{"litellm", "", "http://127.0.0.1:4000/key/info"},
		{"litellm", "https://example.org/team/v1beta", "https://example.org/team/key/info"},
		{"deepseek", "https://api.deepseek.com/anthropic/v1", "https://api.deepseek.com/user/balance"},
		{"moonshot", "https://api.moonshot.ai/anthropic/v1", "https://api.moonshot.ai/v1/users/me/balance"},
		{"opencode-go", "https://opencode.ai/inference/go/openai/v1", "https://opencode.ai/inference/go/v1/usage"},
		{"zhipu-coding-plan", "https://open.bigmodel.cn/api/coding/paas/v4", "https://open.bigmodel.cn/api/monitor/usage/quota/limit"},
		{"zai-coding-plan", "https://api.z.ai/api/anthropic/v1", "https://api.z.ai/api/monitor/usage/quota/limit"},
		{"minimax-token-plan", "https://api.minimax.cn/v1", "https://api.minimax.cn/backend/account/token_plan/remains_percent"},
	} {
		t.Run(tt.preset, func(t *testing.T) {
			p := domain.Provider{PresetID: tt.preset, BaseURL: tt.base, CredentialID: key}
			if p.BaseURL == "" {
				p.BaseURL = FindPreset(tt.preset).BaseURL
			}
			want, account := "Bearer fixture", ""
			switch tt.preset {
			case "codex":
				p.CredentialID = oauth
				account = "account-A"
			case "zhipu-coding-plan", "zai-coding-plan":
				want = "fixture"
			}
			calls := 0
			b.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "GET" || r.URL.String() != tt.url || r.Header.Get("Authorization") != want || r.Header.Get("ChatGPT-Account-Id") != account {
					t.Fatalf("unexpected quota target or authorization: %s %s", r.Method, r.URL)
				}
				if _, ok := r.Context().Deadline(); !ok {
					t.Fatal("missing deadline")
				}
				return authResponse(403, "do not forward"), nil
			})}
			got, err := b.FetchProviderQuota(t.Context(), p)
			if err != nil || got.Status != "forbidden" || calls != 1 {
				t.Fatalf("calls=%d got=%+v error=%v", calls, got, err)
			}
		})
	}
}

func TestProviderQuotaSkipsUnsafeOrUnsupportedRoutes(t *testing.T) {
	b := testBridge(t)
	b.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected request to %s", r.URL)
		return nil, nil
	})}
	key := quotaFixtureKey(t, b, "fixture")
	for _, p := range []domain.Provider{
		{PresetID: "openai", BaseURL: "https://api.openai.com/v1"},
		{PresetID: "codex", BaseURL: "https://chatgpt.com.example/backend-api/codex"},
		{PresetID: "mimo-token-plan", BaseURL: "https://private.example/v1"},
		{PresetID: "mimo-token-plan", BaseURL: FindPreset("mimo-token-plan").BaseURL, CredentialID: quotaFixtureKey(t, b, "ttp-team")},
		{PresetID: "deepseek", BaseURL: "https://api.deepseek.com/v1/custom"},
		{PresetID: "opencode-go", BaseURL: "https://opencode.ai/inference/openai/v1"},
		{PresetID: "opencode-go", BaseURL: "https://proxy.example/inference/go/openai/v1"},
		{PresetID: "deepseek", BaseURL: "https://api.deepseek.com", Enabled: new(false)},
		{PresetID: "ollama", BaseURL: "http://127.0.0.1:11434/v1"},
		{PresetID: "litellm", BaseURL: "https://gateway.example/team/../v1"},
		{PresetID: "newapi", BaseURL: "https://gateway.example/team%2Fexternal/v1"},
		{PresetID: "newapi", BaseURL: "http://remote.example/team/v1"},
	} {
		if p.CredentialID == "" {
			p.CredentialID = key
		}
		q, err := b.FetchProviderQuota(t.Context(), p)
		if err != nil || q.Status != "unsupported" && q.Status != "disabled" {
			t.Errorf("unexpected result %+v: %v", q, err)
		}
	}
}

func TestProviderQuotaBoundedResponseAndFailures(t *testing.T) {
	b := testBridge(t)
	p := domain.Provider{PresetID: "deepseek", BaseURL: FindPreset("deepseek").BaseURL, CredentialID: quotaFixtureKey(t, b, "fixture")}
	valid := `{"balance_infos":[{"total_balance":"2.5","currency":"USD"}]}`
	for _, tt := range []struct {
		status      int
		body, retry string
		delay       int
	}{
		{200, `{}`, "", 0}, {200, valid + strings.Repeat(" ", 256<<10), "", 0}, {200, "private service error", "", 0},
		{307, "", "", 0}, {429, "private service error", "123", 123}, {429, "", "", 60}, {503, "", "1.2", 2},
	} {
		calls := 0
		b.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			resp := authResponse(tt.status, tt.body)
			resp.Header.Set("Location", "https://other.example")
			resp.Header.Set("Retry-After", tt.retry)
			return resp, nil
		})}
		q, err := b.FetchProviderQuota(t.Context(), p)
		if calls != 1 || err != errQuota || q.RetryAfterSeconds != tt.delay || len(q.Balances) != 0 {
			t.Errorf("status=%d calls=%d got=%+v error=%v", tt.status, calls, q, err)
		}
	}
}

func TestProviderQuotaOpenRouterCreditsFallback(t *testing.T) {
	b := testBridge(t)
	p := domain.Provider{PresetID: "openrouter", BaseURL: FindPreset("openrouter").BaseURL, CredentialID: quotaFixtureKey(t, b, "fixture")}
	for _, status := range []int{200, 403} {
		calls := 0
		b.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 && r.URL.Path == "/api/v1/key" {
				return authResponse(200, `{"data":{"usage":10,"limit":null}}`), nil
			}
			if r.URL.String() != "https://openrouter.ai/api/v1/credits" || r.Header.Get("Authorization") != "Bearer fixture" {
				t.Fatalf("unexpected credits destination or key")
			}
			return authResponse(status, `{"data":{"total_credits":24,"total_usage":10}}`), nil
		})}
		q, err := b.FetchProviderQuota(t.Context(), p)
		if err != nil || calls != 2 || status == 403 && q.Status != "unsupported" || status == 200 && (len(q.Balances) != 1 || q.Balances[0].Amount != 14) {
			t.Errorf("calls=%d got=%+v error=%v", calls, q, err)
		}
	}
}

func TestProviderQuotaUsesOnlyTheSavedIdentity(t *testing.T) {
	b := testBridge(t)
	calls := 0
	b.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "Bearer saved" || r.Header.Get("X-Private") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("inference-only headers reached the balance endpoint")
		}
		return authResponse(200, `{"balance_infos":[{"total_balance":"12","currency":"CNY"}]}`), nil
	})}
	p := domain.Provider{PresetID: "deepseek", BaseURL: FindPreset("deepseek").BaseURL, CredentialID: quotaFixtureKey(t, b, "saved")}
	p.HeadersCredentialID = quotaFixtureKey(t, b, `{"authorization":"Bearer someone-else"}`)
	got, err := b.FetchProviderQuota(t.Context(), p)
	if err != nil || got.Status != "unsupported" || calls != 0 {
		t.Fatalf("unexpected conflicting identity result: %+v, %v", got, err)
	}
	p.HeadersCredentialID = quotaFixtureKey(t, b, `{"Authorization":"Bearer saved","X-Private":"fixture","Cookie":"not-for-billing"}`)
	got, err = b.FetchProviderQuota(t.Context(), p)
	if err != nil || len(got.Balances) != 1 || calls != 1 {
		t.Fatalf("unexpected same identity result: %+v, %v", got, err)
	}
}

func TestProviderQuotaMissingNumbersAreNotFullOrDepleted(t *testing.T) {
	for _, tt := range []struct {
		parse func([]byte) domain.ProviderQuota
		body  string
	}{
		{codexQuota, `{"rate_limit":{"primary_window":{"reset_at":1893456000}}}`},
		{openCodeQuota, `{"usage":{"rolling":{"status":"ok"}}}`},
		{mimoPlanQuota, `{"quota":{"total_credits":10000}}`},
		{miniMaxQuota, `{"base_resp":{"status_code":1001},"model_remains":[{"model_name":"general","current_interval_status":2}]}`},
		{glmQuota, `{"data":{"limits":[{"type":"TIME_LIMIT","unit":5,"number":1,"percentage":0}]}}`},
		{kimiQuota, `{"usages":{"limit_month_code":{"used_ratio":0.2}}}`},
		{commandCodeQuota, `{"windowLimits":{"weekly":{"used":0,"cap":50}}}`},
		{commandCodeQuota, `{"windowLimits":{"limited":false,"weekly":{"used":0,"cap":50}}}`},
		{deepSeekQuota, `{"balance_infos":[{"currency":"CNY","topped_up_balance":"100"}]}`},
		{mimoBalanceQuota, `{"balance_infos":[{"currency":"CNY","credit_available":"70"}]}`},
	} {
		q := tt.parse([]byte(tt.body))
		if len(q.Windows)+len(q.Balances) > 0 {
			t.Errorf("invented quota for %s: %s", tt.body, raw(q))
		}
	}
}
