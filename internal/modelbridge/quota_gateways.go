package modelbridge

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/oines/astral/internal/domain"
)

// Magpie can route between many upstream accounts. Only /magpie/limit
// describes the calling key, and only its unscoped limits apply to every model.
func magpieQuota(data []byte) (q domain.ProviderQuota) {
	type limit struct {
		Period     string    `json:"period"`
		Days       int       `json:"days"`
		Hours      int       `json:"hours"`
		Reset      time.Time `json:"reset"`
		TokenLimit float64   `json:"tokenLimit"`
		TokensLeft *float64  `json:"tokensLeft"`
		CostLimit  float64   `json:"costLimit"`
		CostLeft   *float64  `json:"costLeft"`
		Issuer     bool      `json:"issuer"`
		Models     []string  `json:"models"`
		Unread     string    `json:"unread"`
	}
	var reply struct {
		Limited      *bool   `json:"limited"`
		Limit        *limit  `json:"limit"`
		Limits       []limit `json:"limits"`
		IssuerLimits []limit `json:"issuerLimits"`
	}
	if json.Unmarshal(data, &reply) != nil || reply.Limited == nil {
		return q
	}
	limits := reply.Limits
	if len(limits) == 0 && reply.Limit != nil {
		limits = append(limits, *reply.Limit)
	}
	// Older gateways return shared issuer limits in a separate list.
	if !slices.ContainsFunc(limits, func(l limit) bool { return l.Issuer }) {
		limits = append(limits, reply.IssuerLimits...)
	}
	if len(limits) == 0 && !*reply.Limited {
		return domain.ProviderQuota{Status: "unlimited"}
	}
	for _, l := range limits {
		if len(l.Models) != 0 {
			continue
		}
		if l.Unread != "" {
			return domain.ProviderQuota{}
		}
		label := budgetPeriod(l.Period)
		switch l.Period {
		case "hours":
			if l.Hours > 0 {
				label = strconv.Itoa(l.Hours) + "h"
			}
		case "days":
			if l.Days > 0 {
				label = strconv.Itoa(l.Days) + "d"
			}
		case "account":
			label = "period"
		}
		var reset *time.Time
		if l.Period != "total" && !l.Reset.IsZero() {
			reset = &l.Reset
		}
		if l.TokenLimit > 0 && l.TokensLeft != nil {
			quotaAmount(&q, label, "tokens", max(0, *l.TokensLeft), l.TokenLimit, reset, "reset")
		}
		if l.CostLimit > 0 && l.CostLeft != nil {
			quotaAmount(&q, label, "USD", max(0, *l.CostLeft), l.CostLimit, reset, "reset")
		}
	}
	if len(q.Windows) == 0 {
		q.Status = "unsupported"
	}
	return q
}

var fireworksAccount = regexp.MustCompile(`^accounts/[a-zA-Z0-9_-]+$`)

// The inference URL doesn't identify a Fireworks account. Discover only the
// account name and stop if the key has access to more than one billing scope.
func fetchFireworksQuota(client *http.Client, req *http.Request) (domain.ProviderQuota, error) {
	data, q, err := fetchQuotaJSON(client, req)
	if err != nil || q.Status != "" {
		return q, err
	}
	var reply struct {
		Accounts []struct {
			Name string `json:"name"`
		} `json:"accounts"`
		Next  string `json:"nextPageToken"`
		Total int    `json:"totalSize"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return domain.ProviderQuota{}, errQuota
	}
	if len(reply.Accounts) != 1 || reply.Next != "" || reply.Total > 1 || !fireworksAccount.MatchString(reply.Accounts[0].Name) {
		return domain.ProviderQuota{Status: "unsupported"}, nil
	}
	name := reply.Accounts[0].Name + "/quotas/monthly-spend-usd"
	spend := req.Clone(req.Context())
	spend.URL.Path, spend.URL.RawQuery = "/v1/"+name, ""
	return fetchQuota(client, spend, func(raw []byte) (q domain.ProviderQuota) {
		var quota struct {
			Name  string      `json:"name"`
			Limit json.Number `json:"value"`
			Usage *float64    `json:"usage"`
		}
		if json.Unmarshal(raw, &quota) != nil || quota.Name != name || quota.Usage == nil {
			return q
		}
		// maxValue is the approved ceiling, not the enforced monthly cap.
		if total := quotaNumber(quota.Limit); total != nil && *total > 0 {
			quotaAmount(&q, "1mo", "USD", max(0, *total-*quota.Usage), *total, nil, "reset")
		}
		return q
	})
}
