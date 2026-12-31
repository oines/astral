package domain

import "time"

// ProviderQuota reports the connected account's own limits. It is separate
// from model usage measured locally and never participates in routing.
type ProviderQuota struct {
	Status            string         `json:"status" enum:"ready,unsupported,unavailable,disabled,unlimited,forbidden"`
	CheckedAt         time.Time      `json:"checked_at"`
	RetryAfterSeconds int            `json:"retry_after_seconds,omitempty" description:"Seconds until the upstream allows another check, including a manual refresh."`
	Windows           []QuotaWindow  `json:"windows,omitempty"`
	Balances          []QuotaBalance `json:"balances,omitempty"`
}

type QuotaWindow struct {
	Label            string     `json:"label" description:"Window duration such as 5h, 1w or 1mo, or period for a provider-defined plan period."`
	RemainingPercent float64    `json:"remaining_percent" description:"Percentage still available, from 0 (empty) to 100 (full)."`
	Remaining        *float64   `json:"remaining,omitempty"`
	Total            *float64   `json:"total,omitempty"`
	Unit             string     `json:"unit,omitempty"`
	ResetsAt         *time.Time `json:"resets_at,omitempty"`
	ResetKind        string     `json:"reset_kind,omitempty" enum:"reset,recovery,expiry"`
}

type QuotaBalance struct {
	Label    string  `json:"label"`
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}
