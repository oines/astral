package modelbridge

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/oines/astral/internal/domain"
)

func codexQuota(data []byte) (q domain.ProviderQuota) {
	type meter struct {
		Used    *float64 `json:"used_percent"`
		Seconds int64    `json:"limit_window_seconds"`
		Reset   int64    `json:"reset_at"`
	}
	var reply struct {
		Limit struct {
			Primary   meter `json:"primary_window"`
			Secondary meter `json:"secondary_window"`
		} `json:"rate_limit"`
		Credits struct {
			Unlimited bool        `json:"unlimited"`
			Balance   json.Number `json:"balance"`
		} `json:"credits"`
		Spend struct {
			Individual struct {
				Remaining *float64 `json:"remaining_percent"`
				Reset     int64    `json:"reset_at"`
			} `json:"individual_limit"`
		} `json:"spend_control"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return
	}
	// Code review and model-specific limits do not apply to every model.
	for _, m := range []meter{reply.Limit.Primary, reply.Limit.Secondary} {
		if m.Used != nil && *m.Used >= 0 {
			quotaPercent(&q, quotaPeriod(m.Seconds), 100-*m.Used, quotaTimestamp(m.Reset), "reset")
		}
	}
	// A workspace may set a separate member budget. Use its reported
	// percentage directly, regardless of the workspace's accounting unit.
	if cap := reply.Spend.Individual; cap.Remaining != nil && *cap.Remaining >= 0 {
		quotaPercent(&q, "individual", *cap.Remaining, quotaTimestamp(cap.Reset), "reset")
	}
	if !reply.Credits.Unlimited {
		quotaMoney(&q, "available", "credits", quotaNumber(reply.Credits.Balance))
	}
	return
}

func openCodeQuota(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Usage map[string]struct {
			Percent *float64 `json:"percent"`
			Reset   string   `json:"resetsAt"`
		} `json:"usage"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return
	}
	for _, item := range []struct{ key, label string }{{"rolling", "5h"}, {"weekly", "1w"}, {"monthly", "1mo"}} {
		m := reply.Usage[item.key]
		if m.Percent != nil && *m.Percent >= 0 {
			quotaPercent(&q, item.label, 100-*m.Percent, quotaTime(m.Reset), "reset")
		}
	}
	return
}

func miniMaxQuota(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Base struct {
			Code int `json:"status_code"`
		} `json:"base_resp"`
		Pools []struct {
			Name       string `json:"model_name"`
			Used       string `json:"current_interval_used_percent"`
			Status     int    `json:"current_interval_status"`
			End        int64  `json:"end_time"`
			WeekUsed   string `json:"current_weekly_used_percent"`
			WeekStatus int    `json:"current_weekly_status"`
			WeekEnd    int64  `json:"weekly_end_time"`
		} `json:"model_remains"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return
	}
	// MiniMax can report an invalid key or a key without plan access in a
	// successful HTTP response. Avoid polling these as transient failures.
	if reply.Base.Code == 1016 || reply.Base.Code == 1003 {
		q.Status = "forbidden"
		return
	}
	if reply.Base.Code != 0 {
		return
	}
	window := func(label, used string, status int, end int64) {
		// Status 3 identifies a window with no limit.
		switch status {
		case 2:
			quotaPercent(&q, label, 0, quotaTimestamp(end), "reset")
		case 1:
			value, err := strconv.ParseFloat(strings.TrimSuffix(used, "%"), 64)
			if err == nil && value >= 0 {
				quotaPercent(&q, label, 100-value, quotaTimestamp(end), "reset")
			}
		}
	}
	for _, pool := range reply.Pools {
		if pool.Name == "general" {
			window("5h", pool.Used, pool.Status, pool.End)
			window("1w", pool.WeekUsed, pool.WeekStatus, pool.WeekEnd)
			if pool.Status == 3 && pool.WeekStatus == 3 {
				q.Status = "unlimited"
			}
			break
		}
	}
	return
}

func mimoPlanQuota(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Quota struct {
			Total     *float64 `json:"total_credits"`
			Remaining *float64 `json:"remaining_credits"`
		} `json:"quota"`
		Period struct {
			End string `json:"end_at"`
		} `json:"period"`
	}
	if json.Unmarshal(data, &reply) != nil || reply.Quota.Total == nil || reply.Quota.Remaining == nil {
		return
	}
	// The UTC billing period can end without another payment/renewal.
	quotaAmount(&q, "period", "credits", *reply.Quota.Remaining, *reply.Quota.Total, quotaTime(reply.Period.End), "expiry")
	return
}

func glmQuota(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Success *bool `json:"success"`
		Data    struct {
			Limits []struct {
				Type      string   `json:"type"`
				Unit      int      `json:"unit"`
				Number    int      `json:"number"`
				Used      *float64 `json:"percentage"`
				Total     *float64 `json:"usage"`
				Remaining *float64 `json:"remaining"`
				Reset     int64    `json:"nextResetTime"`
			} `json:"limits"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &reply) != nil || (reply.Success != nil && !*reply.Success) {
		return
	}
	// TIME_LIMIT is the separate MCP tool pool, not a model allowance.
	for _, w := range []struct {
		unit, number int
		label, kind  string
	}{{3, 5, "5h", "recovery"}, {6, 1, "1w", "reset"}} {
		for _, limit := range reply.Data.Limits {
			if limit.Unit != w.unit || limit.Number != w.number {
				continue
			}
			if limit.Type == "CREDIT_LIMIT" && limit.Total != nil && *limit.Total > 0 && limit.Remaining != nil {
				quotaAmount(&q, w.label, "credits", *limit.Remaining, *limit.Total, quotaTimestamp(limit.Reset), w.kind)
				break
			}
			if (limit.Type == "TOKENS_LIMIT" || limit.Type == "CREDIT_LIMIT") && limit.Used != nil && *limit.Used >= 0 {
				quotaPercent(&q, w.label, 100-*limit.Used, quotaTimestamp(limit.Reset), w.kind)
				break
			}
		}
	}
	return
}

// Kimi's legacy counters coexist with plan-specific ratios on some accounts.
// A used_ratio of zero can accompany a fully spent 300-minute counter. Prefer
// that counter for its own window and never count the monthly code subset twice.
func kimiQuota(data []byte) (q domain.ProviderQuota) {
	type counter struct {
		Limit     json.Number `json:"limit"`
		Used      json.Number `json:"used"`
		Remaining json.Number `json:"remaining"`
		Reset     string      `json:"resetTime"`
	}
	var reply struct {
		Legacy counter `json:"usage"`
		Limits []struct {
			Window struct {
				Duration int    `json:"duration"`
				Unit     string `json:"timeUnit"`
			} `json:"window"`
			Detail counter `json:"detail"`
		} `json:"limits"`
		Usages map[string]*json.RawMessage `json:"usages"`
		Wallet json.RawMessage             `json:"boosterWallet"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return
	}
	var burst counter
	for _, limit := range reply.Limits {
		if limit.Window.Duration == 300 && limit.Window.Unit == "TIME_UNIT_MINUTE" {
			burst = limit.Detail
			break
		}
	}
	add := func(label, key string, count counter) {
		// Kimi accepts both numbers and numeric strings. Decode each entry
		// independently so one malformed ratio cannot hide other windows.
		var meter struct {
			Ratio json.Number `json:"used_ratio"`
			Reset string      `json:"reset_time"`
		}
		if raw := reply.Usages[key]; raw != nil && json.Unmarshal(*raw, &meter) != nil {
			return
		}
		reset := quotaTime(meter.Reset)
		total, remaining, used := quotaNumber(count.Limit), quotaNumber(count.Remaining), quotaNumber(count.Used)
		if total != nil && *total > 0 && (remaining != nil || used != nil) {
			if remaining == nil {
				left := *total - *used
				remaining = &left
			}
			if at := quotaTime(count.Reset); at != nil {
				reset = at
			}
			quotaPercent(&q, label, *remaining / *total * 100, reset, "reset")
		} else if ratio := quotaNumber(meter.Ratio); ratio != nil && *ratio >= 0 && *ratio <= 1 {
			quotaPercent(&q, label, 100-*ratio*100, reset, "reset")
		}
	}
	add("5h", "limit_5h", burst)
	// Current plans have no weekly limit. Only show one if explicitly
	// identified by the provider; the legacy usage field has no period.
	if reply.Usages["limit_7d"] != nil {
		add("1w", "limit_7d", reply.Legacy)
	}
	add("1mo", "limit_month_total", counter{})
	if len(reply.Wallet) != 0 {
		kimiBooster(&q, reply.Wallet)
	}
	return
}

func kimiBooster(q *domain.ProviderQuota, data []byte) {
	type money struct {
		Currency string `json:"currency"`
	}
	var wallet struct {
		Balance struct {
			Type  string      `json:"type"`
			Total json.Number `json:"amount"`
			Left  json.Number `json:"amountLeft"`
		} `json:"balance"`
		Limit money `json:"monthlyChargeLimit"`
		Used  money `json:"monthlyUsed"`
	}
	if json.Unmarshal(data, &wallet) != nil || wallet.Balance.Type != "BOOSTER" {
		return
	}
	total, left := quotaNumber(wallet.Balance.Total), quotaNumber(wallet.Balance.Left)
	if total == nil || *total <= 0 || left == nil || *left < 0 {
		return
	}
	currency := wallet.Limit.Currency
	if currency == "" {
		currency = wallet.Used.Currency
	}
	if currency != "CNY" && currency != "USD" {
		return
	}
	// Kimi Code represents booster money in millionths of a cent.
	balance := *left / 100_000_000
	quotaMoney(q, "booster", currency, &balance)
}

func commandCodeQuota(data []byte) (q domain.ProviderQuota) {
	type meter struct {
		Used  *float64        `json:"used"`
		Cap   *float64        `json:"cap"`
		Reset json.RawMessage `json:"resetAt"`
	}
	var reply struct {
		Credits struct {
			Monthly   *float64 `json:"monthlyCredits"`
			Purchased *float64 `json:"purchasedCredits"`
			Free      *float64 `json:"freeCredits"`
		} `json:"credits"`
		Limits struct {
			Limited bool  `json:"limited"`
			Burst   meter `json:"fiveHour"`
			Week    meter `json:"weekly"`
		} `json:"windowLimits"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return
	}
	if reply.Limits.Limited {
		add := func(label string, m meter) {
			if m.Used == nil || *m.Used < 0 || m.Cap == nil || *m.Cap <= 0 {
				return
			}
			raw := strings.Trim(string(m.Reset), `"`)
			at := quotaTime(raw)
			if epoch, err := strconv.ParseInt(raw, 10, 64); err == nil {
				at = quotaTimestamp(epoch)
			}
			quotaAmount(&q, label, "USD", max(0, *m.Cap-*m.Used), *m.Cap, at, "reset")
		}
		add("5h", reply.Limits.Burst)
		add("1w", reply.Limits.Week)
	}
	// The CLI sums the three spendable pools. Only show a total when all
	// three are present. The monthly balance is not the original grant.
	c := reply.Credits
	if c.Monthly != nil && c.Purchased != nil && c.Free != nil {
		total := max(0, *c.Monthly) + max(0, *c.Purchased) + max(0, *c.Free)
		quotaMoney(&q, "available", "USD", &total)
	}
	quotaMoney(&q, "monthly", "USD", c.Monthly)
	quotaMoney(&q, "cash", "USD", c.Purchased)
	quotaMoney(&q, "bonus", "USD", c.Free)
	return
}
