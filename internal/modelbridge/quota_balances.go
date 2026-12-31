package modelbridge

import (
	"encoding/json"

	"github.com/oines/astral/internal/domain"
)

// Some billing endpoints return decimal strings, others return JSON numbers.
// Missing or invalid amounts must never be treated as a depleted balance.
func quotaNumber(n json.Number) *float64 {
	amount, err := n.Float64()
	if err != nil || !finiteQuota(amount) {
		return nil
	}
	return &amount
}

func deepSeekQuota(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Accounts []struct {
			Currency string      `json:"currency"`
			Total    json.Number `json:"total_balance"`
			Cash     json.Number `json:"topped_up_balance"`
			Bonus    json.Number `json:"granted_balance"`
		} `json:"balance_infos"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return
	}
	for _, a := range reply.Accounts {
		if a.Currency != "CNY" && a.Currency != "USD" || a.Total == "" {
			continue
		}
		quotaMoney(&q, "available", a.Currency, quotaNumber(a.Total))
		quotaMoney(&q, "cash", a.Currency, quotaNumber(a.Cash))
		quotaMoney(&q, "bonus", a.Currency, quotaNumber(a.Bonus))
	}
	return
}

func moonshotQuota(data []byte, currency string) (q domain.ProviderQuota) {
	var reply struct {
		Data struct {
			Available *float64 `json:"available_balance"`
			Cash      *float64 `json:"cash_balance"`
			Voucher   *float64 `json:"voucher_balance"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &reply) != nil || reply.Data.Available == nil {
		return
	}
	// An overdrawn account can still use vouchers. The reported available
	// balance is authoritative even when it differs from cash + vouchers.
	quotaMoney(&q, "available", currency, reply.Data.Available)
	quotaMoney(&q, "cash", currency, reply.Data.Cash)
	quotaMoney(&q, "bonus", currency, reply.Data.Voucher)
	return
}

func mimoBalanceQuota(data []byte) (q domain.ProviderQuota) {
	var reply struct {
		Accounts []struct {
			Currency string      `json:"currency"`
			Total    json.Number `json:"total_available"`
			Frozen   json.Number `json:"frozen_balance"`
			Cash     json.Number `json:"cash_balance"`
			Bonus    json.Number `json:"gift_balance"`
			Credit   json.Number `json:"credit_available"`
		} `json:"balance_infos"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return
	}
	for _, a := range reply.Accounts {
		total, frozen := quotaNumber(a.Total), quotaNumber(a.Frozen)
		if (a.Currency != "CNY" && a.Currency != "USD") || total == nil {
			continue
		}
		// MiMo includes frozen funds in total_available.
		if frozen != nil {
			*total -= *frozen
		}
		quotaMoney(&q, "available", a.Currency, total)
		quotaMoney(&q, "cash", a.Currency, quotaNumber(a.Cash))
		quotaMoney(&q, "bonus", a.Currency, quotaNumber(a.Bonus))
		quotaMoney(&q, "credit", a.Currency, quotaNumber(a.Credit))
		quotaMoney(&q, "frozen", a.Currency, frozen)
	}
	return
}
