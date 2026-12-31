package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/testkit"
)

type quotaTransport func(*http.Request) (*http.Response, error)

func (transport quotaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestProviderQuotaOwnerAPI(t *testing.T) {
	p := testkit.New(t, 0, nil)
	a, server := apiFixture(t, p)
	var calls atomic.Int32
	p.Harness.Models.HTTPClient = &http.Client{Transport: quotaTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.String() != "https://api.deepseek.com/user/balance" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") == "Bearer replacement" {
			return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader("private diagnostic"))}, nil
		}
		const body = `{"is_available":true,"balance_infos":[{"total_balance":"126.80","currency":"CNY","granted_balance":"26.80","topped_up_balance":"100"}]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	provider := domain.Provider{Name: "test", PresetID: "deepseek", BaseURL: "https://api.deepseek.com", Protocol: "openai-responses", Dialect: "deepseek"}
	save := func(key *string) {
		t.Helper()
		if err := p.Harness.Models.SaveProvider(p.Context, &provider, key, nil); err != nil {
			t.Fatal(err)
		}
	}
	key := "private-key"
	save(&key)
	path := "/api/v1/providers/" + provider.ID + "/quota"
	token, err := a.botTokens.CreateToken(p.Context, p.Agent.ID, "Bot only")
	if err != nil {
		t.Fatal(err)
	}
	decodeModelResponse[map[string]any](t, request(t, p.Context, server, http.MethodGet, path, nil, false), http.StatusUnauthorized)
	decodeModelResponse[map[string]any](t, bearerRequest(t, p.Context, server, http.MethodGet, path, token.Token), http.StatusUnauthorized)
	decodeModelResponse[map[string]any](t, request(t, p.Context, server, http.MethodGet, "/api/v1/providers/missing/quota", nil, true), http.StatusNotFound)
	if calls.Load() != 0 {
		t.Fatal("unauthorized or missing providers triggered an upstream call")
	}
	get := func(path string) domain.ProviderQuota {
		t.Helper()
		resp := request(t, p.Context, server, http.MethodGet, path, nil, true)
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Error("account details must not be cached by the browser")
		}
		return decodeModelResponse[domain.ProviderQuota](t, resp, http.StatusOK)
	}
	first := get(path)
	if first.Status != "ready" || first.CheckedAt.IsZero() || len(first.Balances) != 3 || first.Balances[0].Amount != 126.8 {
		t.Fatalf("balance response: %+v", first)
	}
	provider.Name = "renamed"
	save(nil)
	if next := get(path); !next.CheckedAt.Equal(first.CheckedAt) || calls.Load() != 1 {
		t.Fatal("display rename invalidated the same account")
	}
	disabled := false
	provider.Enabled = &disabled
	save(nil)
	if q := get(path); q.Status != "disabled" || len(q.Balances) > 0 || calls.Load() != 1 {
		t.Fatalf("disabled connection: %+v", q)
	}
	provider.Enabled = nil
	replacement := "replacement"
	save(&replacement)
	resp := request(t, p.Context, server, http.MethodGet, path, nil, true)
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	body := string(raw)
	if err != nil || resp.StatusCode != http.StatusOK || calls.Load() != 2 ||
		!strings.Contains(body, `"status":"unavailable"`) || strings.Contains(body, "private") || strings.Contains(body, "balances") {
		t.Fatalf("credential change exposed old balance or provider failure: %s, err=%v", body, err)
	}
	if q := get("/api/v1/providers/" + p.Profile.ProviderID + "/quota"); q.Status != "unsupported" || calls.Load() != 2 || p.Requests.Load() != 0 {
		t.Fatalf("unsupported connection made a request: %+v", q)
	}
}

func TestProviderQuotaRefreshAndRetryAfter(t *testing.T) {
	p := testkit.New(t, 0, nil)
	now := time.Now()
	var calls atomic.Int32
	cache := providerQuotaCache{
		store: p.Store, now: func() time.Time { return now },
		fetch: func(context.Context, domain.Provider) (domain.ProviderQuota, error) {
			switch calls.Add(1) {
			case 2:
				reset := now.Add(4 * time.Second)
				return domain.ProviderQuota{Windows: []domain.QuotaWindow{{Label: "5h", ResetsAt: &reset}}}, nil
			case 3:
				return domain.ProviderQuota{RetryAfterSeconds: 90}, errors.New("private")
			default:
				return domain.ProviderQuota{Windows: []domain.QuotaWindow{{Label: "5h", RemainingPercent: 100}}}, nil
			}
		},
	}
	check := func(refresh bool, count int32, status string, retry int) {
		t.Helper()
		q, err := cache.get(p.Context, p.Profile.ProviderID, refresh)
		if err != nil || calls.Load() != count || q.Status != status || q.RetryAfterSeconds != retry {
			t.Errorf("calls=%d, quota=%+v, err=%v", calls.Load(), q, err)
		}
	}
	var wait sync.WaitGroup
	for range 10 {
		wait.Go(func() { check(true, 1, "ready", 0) })
	}
	wait.Wait()
	now = now.Add(10 * time.Second)
	check(false, 1, "ready", 0)
	check(true, 2, "ready", 0)
	now = now.Add(4 * time.Second)
	check(false, 3, "unavailable", 90)
	now = now.Add(89*time.Second + 200*time.Millisecond)
	check(true, 3, "unavailable", 1)
	now = now.Add(time.Second)
	check(false, 4, "ready", 0)
	now = now.Add(30 * time.Second)
	check(false, 5, "ready", 0)
}

func TestProviderQuotaRejectsReplacedAccountDuringFetch(t *testing.T) {
	p := testkit.New(t, 0, nil)
	calls := 0
	cache := providerQuotaCache{
		store: p.Store, now: time.Now,
		fetch: func(ctx context.Context, provider domain.Provider) (domain.ProviderQuota, error) {
			calls++
			if calls == 1 {
				key := "new-key"
				if err := p.Harness.Models.SaveProvider(ctx, &provider, &key, nil); err != nil {
					t.Fatal(err)
				}
			}
			return domain.ProviderQuota{Balances: []domain.QuotaBalance{{Amount: float64(calls)}}}, nil
		},
	}
	if q, err := cache.get(p.Context, p.Profile.ProviderID, false); err == nil || len(q.Balances) != 0 {
		t.Fatalf("published result for a replaced account: %+v, err=%v", q, err)
	}
	if q, err := cache.get(p.Context, p.Profile.ProviderID, false); err != nil || len(q.Balances) != 1 || q.Balances[0].Amount != 2 {
		t.Fatalf("did not refresh the new account: %+v, err=%v", q, err)
	}
}
