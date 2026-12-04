package channels

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
)

type oauthTestTransport func(*http.Request) (*http.Response, error)

func (f oauthTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func oauthTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestOAuthRejectionRefreshesTokenOnNextRequest(t *testing.T) {
	for _, tc := range []struct {
		name, adapter string
		status        int
		body          string
	}{
		{"Feishu HTTP unauthorized", "feishu.bot", http.StatusUnauthorized, "unauthorized"},
		{"Feishu invalid token", "feishu.bot", http.StatusOK, `{"code":99991661}`},
		{"Feishu expired token", "feishu.bot", http.StatusOK, `{"code":99991663}`},
		{"Feishu rejected token", "feishu.bot", http.StatusOK, `{"code":99991664}`},
		{"QQ HTTP unauthorized", "qq.bot", http.StatusUnauthorized, "unauthorized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const baseURL = "https://example.invalid"
			var refreshes, requests int
			client := &http.Client{Transport: oauthTestTransport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/open-apis/auth/v3/tenant_access_token/internal":
					refreshes++
					return oauthTestResponse(http.StatusOK, fmt.Sprintf(`{"code":0,"tenant_access_token":"fixture-%d","expire":7200}`, refreshes)), nil
				case "/token":
					refreshes++
					return oauthTestResponse(http.StatusOK, fmt.Sprintf(`{"access_token":"fixture-%d","expires_in":"7200"}`, refreshes)), nil
				case "/operation":
					requests++
					prefix := "Bearer "
					if tc.adapter == "qq.bot" {
						prefix = "QQBot "
					}
					if req.Header.Get("Authorization") != fmt.Sprintf("%sfixture-%d", prefix, requests) {
						t.Error("operation reused a rejected credential")
					}
					if requests == 1 {
						return oauthTestResponse(tc.status, tc.body), nil
					}
					return oauthTestResponse(http.StatusOK, `{"code":0}`), nil
				default:
					t.Fatal("unexpected OAuth fixture route")
					return nil, nil
				}
			})}
			var call func(context.Context, string, string, any, any) error
			if tc.adapter == "feishu.bot" {
				config := encoded(FeishuConfig{AppID: "fixture_app", BaseURL: baseURL})
				a, err := NewFeishu(domain.Connection{Config: config}, "fixture-secret", client)
				if err != nil {
					t.Fatal(err)
				}
				call = a.(*feishu).call
			} else {
				config := encoded(QQBotConfig{AppID: "123", BaseURL: baseURL, TokenURL: baseURL + "/token"})
				a, err := NewQQBot(domain.Connection{Config: config}, "fixture-secret", client)
				if err != nil {
					t.Fatal(err)
				}
				call = a.(*qqbot).call
			}
			if err := call(t.Context(), http.MethodGet, "/operation", nil, nil); err == nil {
				t.Fatal("the rejected operation unexpectedly succeeded")
			}
			if requests != 1 {
				t.Fatal("the rejected operation was replayed")
			}
			if err := call(t.Context(), http.MethodGet, "/operation", nil, nil); err != nil || refreshes != 2 {
				t.Fatalf("the next operation did not refresh authentication: refreshes=%d, err=%v", refreshes, err)
			}
		})
	}
}

func TestFeishuOAuthRequestHasDeadline(t *testing.T) {
	client := &http.Client{Transport: oauthTestTransport(func(req *http.Request) (*http.Response, error) {
		deadline, ok := req.Context().Deadline()
		if !ok || time.Until(deadline) > feishuAuthTimeout {
			t.Error("tenant token request has no bounded deadline")
		}
		return oauthTestResponse(http.StatusUnauthorized, "unauthorized"), nil
	})}
	c := domain.Connection{Config: encoded(FeishuConfig{AppID: "fixture_app", BaseURL: "https://example.invalid"})}
	adapter, err := NewFeishu(c, "fixture-secret", client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.(*feishu).accessToken(t.Context()); err == nil {
		t.Fatal("the rejected OAuth request unexpectedly succeeded")
	}
}

func TestOAuthRejectOnlyClearsMatchingToken(t *testing.T) {
	expires := time.Now().Add(time.Hour)
	access := channelAccessToken{value: "refreshed-fixture", until: expires}
	access.reject("expired-fixture")
	if access.value != "refreshed-fixture" || !access.until.Equal(expires) {
		t.Fatal("a delayed rejection cleared the newer token")
	}
	access.reject("refreshed-fixture")
	if access.value != "" || !access.until.IsZero() {
		t.Fatal("the rejected token remained active")
	}
}

func TestChannelTokenReplacementKeepsOtherEntriesWhenCacheIsFull(t *testing.T) {
	var cache channelTokenCache
	for i := range maxCachedChannelTokens {
		c := domain.Connection{Meta: domain.Meta{ID: fmt.Sprintf("connection-%d", i)}}
		cache.get(c, "old-fixture", http.DefaultClient)
	}
	c := domain.Connection{Meta: domain.Meta{ID: "connection-0"}}
	old := cache.entries[c.ID].token
	if got := cache.get(c, "new-fixture", http.DefaultClient); got == old || len(cache.entries) != maxCachedChannelTokens {
		t.Fatal("rotating an existing token either reused that token or evicted a separate entry")
	}
}
