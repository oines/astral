package modelbridge

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oines/astral-core/models"
	"github.com/oines/astral-core/models/integration"
	"github.com/oines/astral/internal/domain"
)

type quotaEndpoint struct {
	url     string
	parse   func([]byte) domain.ProviderQuota
	fetch   func(*http.Client, *http.Request) (domain.ProviderQuota, error)
	rawAuth bool
}

// Match the whole configured route, not just its vendor name. A connection
// created from a preset may actually use a proxy with an unrelated secret.
func officialQuotaOrigin(p domain.Provider) string {
	preset := FindPreset(p.PresetID)
	base := strings.TrimRight(p.BaseURL, "/")
	if preset == nil || base == "" {
		return ""
	}
	// Derive protocol variants only from trusted catalog URLs. An unrecognized
	// input to ProtocolBaseURL may otherwise be returned unchanged.
	matches := func(registered string) bool {
		return registered == base || slices.ContainsFunc(preset.Protocols, func(protocol string) bool {
			return integration.ProtocolBaseURL(preset.ID, protocol, registered) == base
		})
	}
	if !matches(preset.BaseURL) && !slices.ContainsFunc(preset.Regions, func(r PresetRegion) bool { return matches(r.BaseURL) }) {
		return ""
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	return "https://" + u.Host
}

// Self-hosted gateways keep the configured origin AND installation prefix.
// In particular, /team-a/v1 must never send a key to /team-b or the root.
func quotaGatewayBase(p domain.Provider) string {
	if ValidateURL(p.BaseURL) != nil {
		return ""
	}
	u, _ := url.Parse(p.BaseURL)
	prefix := strings.TrimRight(u.Path, "/")
	if u.RawPath != "" || strings.ContainsAny(prefix, "\\%") || (prefix != "" && path.Clean(prefix) != prefix) {
		return ""
	}
	if root, ok := strings.CutSuffix(prefix, "/v1beta"); ok {
		u.Path = root
	} else {
		u.Path = strings.TrimSuffix(prefix, "/v1")
	}
	u.ForceQuery = false
	return u.String()
}

func providerQuotaEndpoint(p domain.Provider) (quotaEndpoint, bool) {
	base := strings.TrimRight(p.BaseURL, "/")
	switch p.PresetID {
	case "newapi", "litellm":
		gateway := quotaGatewayBase(p)
		if p.PresetID == "newapi" {
			return quotaEndpoint{url: gateway + "/api/usage/token", parse: newAPIQuota}, gateway != ""
		}
		return quotaEndpoint{url: gateway + "/key/info", parse: liteLLMQuota}, gateway != ""
	case "magpie":
		gateway := quotaGatewayBase(p)
		return quotaEndpoint{url: gateway + "/v1/magpie/limit", parse: magpieQuota}, gateway != "" && p.CredentialID != ""
	case "ollama":
		return quotaEndpoint{url: "https://ollama.com/api/balance", parse: ollamaQuota}, base == "https://ollama.com/v1" || base == "https://ollama.com"
	}
	origin := officialQuotaOrigin(p)
	switch p.PresetID {
	case "codex":
		return quotaEndpoint{url: origin + "/backend-api/wham/usage", parse: codexQuota}, origin != ""
	case "kimi-code":
		return quotaEndpoint{url: origin + "/coding/v1/usages", parse: kimiQuota}, origin != ""
	case "commandcode":
		return quotaEndpoint{url: origin + "/v1/billing/credits", parse: commandCodeQuota}, origin != ""
	case "opencode-go":
		return quotaEndpoint{url: origin + "/inference/go/v1/usage", parse: openCodeQuota}, origin != ""
	case "minimax-token-plan":
		return quotaEndpoint{url: origin + "/backend/account/token_plan/remains_percent", parse: miniMaxQuota}, origin != ""
	case "mimo-token-plan":
		return quotaEndpoint{url: origin + "/v1/platform/token_plan", parse: mimoPlanQuota}, origin != ""
	case "zhipu-coding-plan", "zai-coding-plan":
		return quotaEndpoint{url: origin + "/api/monitor/usage/quota/limit", rawAuth: true, parse: glmQuota}, origin != ""
	case "deepseek":
		return quotaEndpoint{url: origin + "/user/balance", parse: deepSeekQuota}, origin != ""
	case "moonshot":
		currency := "CNY"
		if origin == "https://api.moonshot.ai" {
			currency = "USD"
		}
		return quotaEndpoint{url: origin + "/v1/users/me/balance", parse: func(data []byte) domain.ProviderQuota {
			return moonshotQuota(data, currency)
		}}, origin != ""
	case "mimo":
		return quotaEndpoint{url: origin + "/v1/platform/balance", parse: mimoBalanceQuota}, origin != ""
	case "openrouter":
		return quotaEndpoint{url: origin + "/api/v1/key", fetch: fetchOpenRouterQuota}, origin != ""
	case "fireworks":
		return quotaEndpoint{url: origin + "/v1/accounts?pageSize=2&readMask=name", fetch: fetchFireworksQuota}, origin != ""
	default:
		return additionalQuotaEndpoint(p, origin)
	}
}

var errQuota = errors.New("provider quota unavailable")

// Inference headers can override the saved key. Never copy those headers
// to a billing endpoint or display another key's balance.
func quotaIdentityMatches(headers map[string]string, key string) bool {
	for name, value := range headers {
		switch http.CanonicalHeaderKey(name) {
		case "Authorization":
			if scheme, token, ok := strings.Cut(value, " "); ok && strings.EqualFold(scheme, "Bearer") {
				value = token
			}
		case "X-Api-Key", "Api-Key", "X-Goog-Api-Key":
		default:
			continue
		}
		if value != key {
			return false
		}
	}
	return true
}

// FetchProviderQuota only fetches account metadata. It never sends a model
// request, follows redirects, or forwards inference-specific headers/cookies.
func (b *Bridge) FetchProviderQuota(ctx context.Context, p domain.Provider) (domain.ProviderQuota, error) {
	if p.Enabled != nil && !*p.Enabled {
		return domain.ProviderQuota{Status: "disabled"}, nil
	}
	endpoint, supported := providerQuotaEndpoint(p)
	if !supported {
		return domain.ProviderQuota{Status: "unsupported"}, nil
	}
	if p.CredentialID == "" {
		return domain.ProviderQuota{Status: "forbidden"}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.url, nil)
	if err != nil {
		return domain.ProviderQuota{}, errQuota
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", b.userAgent())

	// Copy the client so other users of the transport keep their own policy.
	var client http.Client
	if p.PresetID == "codex" {
		client = *b.oauthClient(p)
	} else {
		if b.HTTPClient != nil {
			client = *b.HTTPClient
		}
		key, err := b.Store.Secret(ctx, p.CredentialID)
		if err != nil {
			return domain.ProviderQuota{}, errQuota
		}
		if key == "" {
			return domain.ProviderQuota{Status: "forbidden"}, nil
		}
		if p.HeadersCredentialID != "" {
			headers, err := b.providerHeaders(ctx, p)
			if err != nil {
				return domain.ProviderQuota{}, errQuota
			}
			if !quotaIdentityMatches(hostHeaders(p.PresetID, key, headers, b.userAgent()), key) {
				return domain.ProviderQuota{Status: "unsupported"}, nil
			}
		}
		// The current balance contract only identifies personal Token Plans.
		if p.PresetID == "mimo-token-plan" && strings.HasPrefix(key, "ttp-") {
			return domain.ProviderQuota{Status: "unsupported"}, nil
		}
		if !endpoint.rawAuth {
			key = "Bearer " + key
		}
		req.Header.Set("Authorization", key)
	}
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if endpoint.fetch != nil {
		return endpoint.fetch(&client, req)
	}
	return fetchQuota(&client, req, endpoint.parse)
}

func fetchOpenRouterQuota(client *http.Client, req *http.Request) (domain.ProviderQuota, error) {
	q, err := fetchQuota(client, req, openRouterQuota)
	if err == nil && q.Status == "unsupported" {
		// A key without a budget can still belong to an owner allowed to
		// read the account balance. Keep the original host and deadline.
		credits := req.Clone(req.Context())
		credits.URL.Path = "/api/v1/credits"
		q, err = fetchQuota(client, credits, openRouterCredits)
		if q.Status == "forbidden" {
			q.Status = "unsupported"
		}
	}
	return q, err
}

func fetchQuota(client *http.Client, req *http.Request, parse func([]byte) domain.ProviderQuota) (domain.ProviderQuota, error) {
	data, q, err := fetchQuotaJSON(client, req)
	if err != nil || q.Status != "" {
		return q, err
	}
	q = parse(data)
	if q.Status == "" && len(q.Windows)+len(q.Balances) == 0 {
		return domain.ProviderQuota{}, errQuota
	}
	return q, nil
}

func fetchQuotaJSON(client *http.Client, req *http.Request) ([]byte, domain.ProviderQuota, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, domain.ProviderQuota{}, errQuota
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, domain.ProviderQuota{Status: "forbidden"}, nil
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return nil, domain.ProviderQuota{Status: "unsupported"}, nil
	case http.StatusOK:
		// Only expose normalized numbers and labels, never upstream bodies.
	default:
		delay, _ := (&models.APIError{Header: resp.Header}).RetryAfter()
		if delay <= 0 && resp.StatusCode == http.StatusTooManyRequests {
			delay = time.Minute
		}
		return nil, domain.ProviderQuota{RetryAfterSeconds: int(math.Ceil(delay.Seconds()))}, errQuota
	}
	const maxBytes = 256 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return nil, domain.ProviderQuota{}, errQuota
	}
	return data, domain.ProviderQuota{}, nil
}

func quotaPercent(q *domain.ProviderQuota, label string, remaining float64, at *time.Time, kind string) {
	if !finiteQuota(remaining) {
		return
	}
	q.Windows = append(q.Windows, domain.QuotaWindow{Label: label, RemainingPercent: min(100, max(0, remaining)), ResetsAt: at, ResetKind: kind})
}

func quotaAmount(q *domain.ProviderQuota, label, unit string, remaining, total float64, at *time.Time, kind string) {
	if !finiteQuota(remaining) || !finiteQuota(total) || total < 0 || total == 0 && remaining > 0 {
		return
	}
	percent := 0.0
	if total > 0 {
		percent = min(1, max(0, remaining/total)) * 100
	}
	q.Windows = append(q.Windows, domain.QuotaWindow{
		Label: label, Unit: unit, Remaining: &remaining, Total: &total,
		RemainingPercent: percent, ResetsAt: at, ResetKind: kind,
	})
}

func quotaMoney(q *domain.ProviderQuota, label, currency string, amount *float64) {
	if amount != nil && finiteQuota(*amount) {
		q.Balances = append(q.Balances, domain.QuotaBalance{Label: label, Amount: *amount, Currency: currency})
	}
}

func finiteQuota(n float64) bool {
	return !math.IsNaN(n) && !math.IsInf(n, 0)
}

func quotaTimestamp(unix int64) *time.Time {
	if unix <= 0 {
		return nil
	}
	at := time.Unix(unix, 0).UTC()
	if unix > 1e11 {
		at = time.UnixMilli(unix).UTC()
	}
	if at.Year() > 9999 {
		return nil
	}
	return &at
}

func quotaTime(s string) *time.Time {
	for _, layout := range []string{time.RFC3339, time.DateTime} {
		if at, err := time.Parse(layout, s); err == nil {
			return &at
		}
	}
	return nil
}

func quotaPeriod(seconds int64) string {
	if seconds > 0 {
		for _, unit := range []struct {
			size  int64
			label string
		}{{604800, "w"}, {86400, "d"}, {3600, "h"}, {60, "m"}} {
			if seconds%unit.size == 0 {
				return strconv.FormatInt(seconds/unit.size, 10) + unit.label
			}
		}
	}
	return "period"
}
