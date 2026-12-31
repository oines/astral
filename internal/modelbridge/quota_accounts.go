package modelbridge

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/oines/astral/internal/domain"
)

func additionalQuotaEndpoint(p domain.Provider, origin string) (quotaEndpoint, bool) {
	if origin == "" {
		return quotaEndpoint{}, false
	}
	switch p.PresetID {
	case "zhipu":
		return quotaEndpoint{url: origin + "/api/biz/account/query-customer-account-report", parse: zhipuBalance}, true
	case "huggingface":
		// The Hub's personal balance is unrelated to requests billed to an org.
		if !slices.ContainsFunc(p.HeaderNames, func(name string) bool { return strings.EqualFold(name, "X-HF-Bill-To") }) {
			return quotaEndpoint{url: "https://huggingface.co/api/settings/billing/credits", parse: hubBalance}, true
		}
	case "opencode":
		return quotaEndpoint{url: origin + "/console/api/billing/status", parse: consoleBalance}, true
	case "mistral":
		return quotaEndpoint{url: origin + "/v1/billing/spending-limits/me", fetch: fetchMistralQuota}, true
	}
	return quotaEndpoint{}, false
}

func zhipuBalance(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Code json.Number `json:"code"`
		Data struct {
			Available json.Number `json:"availableBalance"`
			Frozen    json.Number `json:"frozenBalance"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &reply) != nil || reply.Code != "200" || reply.Data.Available == "" {
		return
	}
	quotaMoney(&q, "available", "CNY", quotaNumber(reply.Data.Available))
	quotaMoney(&q, "frozen", "CNY", quotaNumber(reply.Data.Frozen))
	return
}

func hubBalance(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Balance json.Number `json:"balanceUsd"`
	}
	if json.Unmarshal(data, &reply) == nil {
		quotaMoney(&q, "available", "USD", quotaNumber(reply.Balance))
	}
	return
}

func consoleBalance(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Available json.Number `json:"availableMicroCents"`
		Balance   json.Number `json:"balanceMicroCents"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return
	}
	// The spendable amount includes any credit line. Only show the prepaid
	// balance separately when it adds information.
	available, prepaid := quotaNumber(reply.Available), quotaNumber(reply.Balance)
	if available == nil {
		available = prepaid
	}
	if available == nil {
		return
	}
	usd := *available / 1e8
	quotaMoney(&q, "available", "USD", &usd)
	if prepaid != nil && *prepaid != *available {
		paid := *prepaid / 1e8
		quotaMoney(&q, "prepaid", "USD", &paid)
	}
	return
}

type mistralLimits struct {
	Limits []struct {
		Amount   json.Number `json:"amount"`
		Used     json.Number `json:"used"`
		Currency string      `json:"currency"`
		Product  string      `json:"product"`
		Products []string    `json:"products"`
		Period   string      `json:"period"`
		Count    json.Number `json:"period_count"`
		ResetsAt string      `json:"resets_at"`
	} `json:"limits"`
}

func (m mistralLimits) add(q *domain.ProviderQuota, scope string) {
	for _, limit := range m.Limits {
		// A more specific limit can exclude API traffic from a general one.
		if limit.Product != "api" && limit.Product != "all" || limit.Products != nil && !slices.Contains(limit.Products, "api") {
			continue
		}
		total, used := quotaNumber(limit.Amount), quotaNumber(limit.Used)
		if total == nil || used == nil || *total < 0 || *used < 0 || limit.Currency != "EUR" && limit.Currency != "USD" {
			continue
		}
		label := scope
		if limit.Period != "none" {
			count, err := limit.Count.Int64()
			unit := map[string]string{"minute": "m", "hour": "h", "day": "d", "week": "w", "month": "mo", "year": "y"}[limit.Period]
			if err != nil || count <= 0 || unit == "" {
				continue
			}
			label += ":" + strconv.FormatInt(count, 10) + unit
		}
		quotaAmount(q, label, limit.Currency, max(0, *total-*used), *total, quotaTime(limit.ResetsAt), "")
	}
}

func mistralQuota(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Keys    []mistralLimits `json:"api_keys"`
		User    mistralLimits   `json:"user"`
		Blocked struct {
			API struct {
				Reason string `json:"reason"`
				Limit  struct {
					Amount   json.Number `json:"amount"`
					Currency string      `json:"currency"`
					ResetsAt string      `json:"resets_at"`
				} `json:"limit"`
			} `json:"api"`
		} `json:"blocked"`
	}
	if json.Unmarshal(data, &reply) != nil || reply.Keys == nil {
		return
	}
	// Bearer authentication scopes this endpoint to the calling key and owner.
	if len(reply.Keys) == 1 {
		reply.Keys[0].add(&q, "key")
	}
	reply.User.add(&q, "account")
	// Mistral only returns shared limits here once spend has reached one.
	// Other refusals (e.g. a billing hold) say nothing about a budget's size.
	block := reply.Blocked.API
	if block.Reason == "spend_limit_org" || block.Reason == "spend_limit_workspace" {
		limit := block.Limit
		if total := quotaNumber(limit.Amount); total != nil && (limit.Currency == "EUR" || limit.Currency == "USD") {
			quotaAmount(&q, "budget", limit.Currency, 0, *total, quotaTime(limit.ResetsAt), "reset")
		}
	}
	if len(q.Windows) == 0 {
		q.Status = "unsupported"
	}
	return
}

func fetchMistralQuota(client *http.Client, req *http.Request) (domain.ProviderQuota, error) {
	q, err := fetchQuota(client, req, mistralQuota)
	if err != nil || q.Status != "unsupported" {
		return q, err
	}
	// A plan can include monthly API usage without a separate spending cap.
	budget := req.Clone(req.Context())
	budget.URL.Path = "/v1/billing/budget"
	return fetchQuota(client, budget, mistralBudget)
}

func mistralBudget(data []byte) (q domain.ProviderQuota) {
	type usage struct {
		Included json.RawMessage `json:"included"`
		Used     json.Number     `json:"usage_percentage"`
	}
	var reply struct {
		API struct {
			usage
			Reset   string `json:"reset_at"`
			Windows []struct {
				usage
				Name  string `json:"name"`
				Reset string `json:"resets_at"`
			} `json:"windows"`
		} `json:"api_budget"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return
	}
	add := func(label string, u usage, reset string) {
		// The API reference also shows string-encoded booleans and percentages.
		if string(u.Included) != "true" && string(u.Included) != `"true"` {
			return
		}
		if used := quotaNumber(u.Used); used != nil && *used >= 0 && *used <= 100 {
			quotaPercent(&q, label, 100-*used, quotaTime(reset), "reset")
		}
	}
	// Merged plans repeat the monthly allowance and can include shorter
	// windows. A separate Vibe-only budget never applies to API requests.
	for _, w := range reply.API.Windows {
		switch w.Name {
		case "5h":
			add("5h", w.usage, w.Reset)
		case "week":
			add("1w", w.usage, w.Reset)
		}
	}
	add("1mo", reply.API.usage, reply.API.Reset)
	if len(q.Windows) == 0 && (string(reply.API.Included) == "false" || string(reply.API.Included) == `"false"`) {
		q.Status = "unsupported"
	}
	return
}
