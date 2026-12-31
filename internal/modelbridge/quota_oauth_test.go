package modelbridge

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
)

func TestProviderQuotaCodexSharesCredentialRotationWithModelClient(t *testing.T) {
	b := testBridge(t)
	old := oauthTokens{AccessToken: "expired", RefreshToken: "rotate-me", AccountID: "account"}
	p := domain.Provider{PresetID: "codex", BaseURL: FindPreset("codex").BaseURL, CredentialID: quotaFixtureKey(t, b, string(raw(old)))}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	started, allowRefresh := make(chan struct{}), make(chan struct{})
	var rotations atomic.Int32
	b.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://auth.openai.com/oauth/token":
			if rotations.Add(1) == 1 {
				close(started)
			}
			if r.Method != http.MethodPost || r.FormValue("refresh_token") != old.RefreshToken {
				t.Error("unexpected credential refresh")
			}
			select {
			case <-allowRefresh:
				return authResponse(200, `{"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600}`), nil
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		case "https://chatgpt.com/backend-api/wham/usage", "https://chatgpt.com/backend-api/codex/models":
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer new-access" || r.Header.Get("ChatGPT-Account-Id") != old.AccountID {
				t.Error("an account request preceded rotation or used the wrong identity")
			}
			if r.URL.Path == "/backend-api/codex/models" {
				return authResponse(200, `{"models":[]}`), nil
			}
			return authResponse(200, `{"rate_limit":{"primary_window":{"used_percent":25,"limit_window_seconds":18000}},"unknown":"private details"}`), nil
		default:
			t.Errorf("unexpected OAuth route: %s", r.URL)
			return nil, errQuota
		}
	})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		q, err := b.FetchProviderQuota(ctx, p)
		if err != nil || len(q.Windows) != 1 || q.Windows[0].RemainingPercent != 75 || strings.Contains(string(raw(q)), "private") {
			t.Errorf("unexpected quota or leaked response: %+v, err=%v", q, err)
		}
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	// Both live and restored model adapters use oauthClient for this grant.
	model := b.oauthClient(p)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://chatgpt.com/backend-api/codex/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	close(allowRefresh)
	response, err := model.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	<-done
	saved, err := (credentialStore{bridge: b, id: p.CredentialID}).Load(ctx)
	if err != nil || rotations.Load() != 1 || saved.AccountID != old.AccountID || saved.RefreshToken != "new-refresh" {
		t.Fatal("quota and model clients failed to rotate a single grant together")
	}
}

func TestProviderQuotaCodexRejectsAccountSwitch(t *testing.T) {
	b := testBridge(t)
	old := oauthTokens{AccessToken: "expired", RefreshToken: "rotate-me", AccountID: "original"}
	p := domain.Provider{PresetID: "codex", BaseURL: FindPreset("codex").BaseURL, CredentialID: quotaFixtureKey(t, b, string(raw(old)))}
	b.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://auth.openai.com/oauth/token" {
			t.Fatal("quota request was sent under an unexpected account")
		}
		return authResponse(200, `{"access_token":"private","account_id":"different","expires_in":3600}`), nil
	})}
	q, err := b.FetchProviderQuota(t.Context(), p)
	if err != errQuota || len(q.Windows) > 0 || len(q.Balances) > 0 {
		t.Fatalf("accepted a different account: %+v, err=%v", q, err)
	}
	saved, err := (credentialStore{bridge: b, id: p.CredentialID}).Load(t.Context())
	if err != nil || saved != old {
		t.Fatal("failed quota refresh changed the saved grant")
	}
}

// Closing the token response is the boundary between receiving a new grant
// and storing it. The picker can disappear at exactly that point.
type closeQuotaResponse struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r closeQuotaResponse) Close() error {
	r.cancel()
	return r.ReadCloser.Close()
}

func TestProviderQuotaCodexCanceledAfterRotation(t *testing.T) {
	b := testBridge(t)
	old := oauthTokens{AccessToken: "expired", RefreshToken: "replace-once", AccountID: "original"}
	p := domain.Provider{PresetID: "codex", BaseURL: FindPreset("codex").BaseURL, CredentialID: quotaFixtureKey(t, b, string(raw(old)))}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://auth.openai.com/oauth/token" {
			if r.Context().Err() == nil {
				t.Error("the canceled metadata request should not continue")
			}
			return nil, context.Canceled
		}
		resp := authResponse(200, `{"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600}`)
		resp.Body = closeQuotaResponse{resp.Body, cancel}
		return resp, nil
	})}
	if _, err := b.FetchProviderQuota(ctx, p); err == nil || ctx.Err() == nil {
		t.Fatal("quota fetch did not cancel")
	}
	saved, err := (credentialStore{bridge: b, id: p.CredentialID}).Load(t.Context())
	if err != nil || saved.RefreshToken != "new-refresh" || saved.AccountID != old.AccountID {
		t.Fatalf("lost a completed credential rotation on picker close (storage error: %v)", err)
	}
}
