package modelbridge

import (
	"encoding/json"
	"regexp"

	"github.com/oines/astral/internal/domain"
)

// A key cap is independent of the account balance. Never derive a balance
// from lifetime spend or treat the absence of a cap as unlimited funds.
func openRouterQuota(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Data struct {
			Limit     *float64 `json:"limit"`
			Remaining *float64 `json:"limit_remaining"`
			Interval  string   `json:"limit_reset"`
			Usage     *float64 `json:"usage"`
			Effective *struct {
				Limit     *float64 `json:"limit_usd"`
				Remaining *float64 `json:"remaining_usd"`
				Interval  string   `json:"reset_interval"`
				Reset     string   `json:"resets_at"`
			} `json:"effective_budget"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return q
	}
	key := reply.Data
	limit, remaining, interval, reset := key.Limit, key.Remaining, key.Interval, ""
	if b := key.Effective; b != nil {
		// This is the budget OpenRouter would enforce first, including shared
		// workspace and guardrail limits that can be tighter than the key cap.
		limit, remaining, interval, reset = b.Limit, b.Remaining, b.Interval, b.Reset
	}
	if limit != nil && remaining != nil {
		quotaAmount(&q, budgetPeriod(interval), "USD", max(0, *remaining), *limit, quotaTime(reset), "reset")
	} else if key.Effective == nil && limit == nil && remaining == nil && key.Usage != nil {
		q.Status = "unsupported"
	}
	return q
}

var budgetDuration = regexp.MustCompile(`^[1-9][0-9]{0,5}[smhdw]$`)

func budgetPeriod(interval string) string {
	switch interval {
	case "hourly":
		return "1h"
	case "daily", "24h", "day":
		return "1d"
	case "weekly", "7d", "week":
		return "1w"
	case "monthly", "30d", "1mo", "month":
		return "1mo"
	case "12mo":
		return "1y"
	default:
		if budgetDuration.MatchString(interval) {
			return interval
		}
		return "budget"
	}
}

func openRouterCredits(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Data struct {
			Credits *float64 `json:"total_credits"`
			Usage   *float64 `json:"total_usage"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &reply) == nil && reply.Data.Credits != nil && reply.Data.Usage != nil {
		balance := *reply.Data.Credits - *reply.Data.Usage
		quotaMoney(&q, "available", "USD", &balance)
	}
	return q
}

func liteLLMQuota(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Info struct {
			Limit    *float64 `json:"max_budget"`
			Spend    *float64 `json:"spend"`
			Duration string   `json:"budget_duration"`
			Reset    string   `json:"budget_reset_at"`
			Windows  []struct {
				Limit    *float64 `json:"max_budget"`
				Duration string   `json:"budget_duration"`
				Reset    string   `json:"reset_at"`
			} `json:"budget_limits"`
			Usage map[string]struct {
				Spend *float64 `json:"current_spend"`
			} `json:"budget_limits_usage"`
		} `json:"info"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return q
	}
	key := reply.Info
	if key.Limit != nil && key.Spend != nil {
		quotaAmount(&q, budgetPeriod(key.Duration), "USD", max(0, *key.Limit-*key.Spend), *key.Limit, quotaTime(key.Reset), "reset")
	}
	// Concurrent windows are independent of the key's own spend counter.
	// Match the original duration before normalizing calendar aliases.
	for _, window := range key.Windows {
		spend := key.Usage[window.Duration].Spend
		if window.Duration != "" && window.Limit != nil && spend != nil {
			quotaAmount(&q, budgetPeriod(window.Duration), "USD", max(0, *window.Limit-*spend), *window.Limit, quotaTime(window.Reset), "reset")
		}
	}
	if len(q.Windows) == 0 && key.Limit == nil && key.Spend != nil {
		q.Status = "unsupported"
	}
	return q
}

func newAPIQuota(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Code    *bool `json:"code"`
		Success *bool `json:"success"`
		Data    struct {
			Granted   *float64 `json:"total_granted"`
			Available *float64 `json:"total_available"`
			Unlimited bool     `json:"unlimited_quota"`
			Expires   int64    `json:"expires_at"`
			Account   struct {
				Available *float64 `json:"total_available"`
			} `json:"user_quota"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &reply) != nil || reply.Code != nil && !*reply.Code || reply.Success != nil && !*reply.Success {
		return q
	}
	key := reply.Data
	// A key with no cap can still expose a finite account balance. The
	// gateway chooses its own conversion rate, so keep both in quota units.
	quotaMoney(&q, "account", "quota", key.Account.Available)
	if key.Unlimited {
		if len(q.Balances) == 0 {
			q.Status = "unlimited"
		}
	} else if key.Available != nil && key.Granted != nil {
		quotaAmount(&q, "budget", "quota", *key.Available, *key.Granted, quotaTimestamp(key.Expires), "expiry")
	}
	return q
}

func ollamaQuota(data []byte) (q domain.ProviderQuota) {
	type legacyWindow struct {
		Remaining *float64 `json:"remaining_percent"`
		Reset     string   `json:"resets_at"`
	}
	var reply struct {
		Included struct {
			Balance   *float64 `json:"balance_usd"`
			Allowance *float64 `json:"allowance_usd"`
			Period    struct {
				Until string `json:"until"`
			} `json:"period"`
			Session legacyWindow `json:"session"`
			Weekly  legacyWindow `json:"weekly"`
		} `json:"included"`
		Purchased struct {
			Balance *float64 `json:"balance_usd"`
		} `json:"purchased"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return q
	}
	included := reply.Included
	if included.Balance != nil && included.Allowance != nil {
		quotaAmount(&q, "1mo", "USD", *included.Balance, *included.Allowance, quotaTime(included.Period.Until), "reset")
	} else {
		if window := included.Session; window.Remaining != nil {
			quotaPercent(&q, "session", *window.Remaining, quotaTime(window.Reset), "reset")
		}
		if window := included.Weekly; window.Remaining != nil {
			quotaPercent(&q, "1w", *window.Remaining, quotaTime(window.Reset), "reset")
		}
	}
	quotaMoney(&q, "cash", "USD", reply.Purchased.Balance)
	return q
}
