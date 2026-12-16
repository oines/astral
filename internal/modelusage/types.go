// Package modelusage combines persisted Core attempts and auxiliary Host calls
// for the Owner. Inherited Rollout entries never count as new requests.
package modelusage

import (
	"time"

	"github.com/oines/astral/internal/domain"
)

type Overview struct {
	Timezone   string    `json:"timezone"`
	NextDayAt  time.Time `json:"next_day_at" description:"Start of the next local calendar day. Refresh the snapshot at this instant."`
	Days       []string  `json:"days"`
	TodayHours []Counts  `json:"today_hours" description:"All sessions and models today by local start hour (0–23). A repeated hour is combined and a skipped hour stays zero."`
	Sessions   []Session `json:"sessions"`
	Buckets    []Bucket  `json:"buckets"`
	Partial    bool      `json:"partial" description:"Some attempt history could not be read."`
}

type Session struct {
	ID      string `json:"id"`
	RootID  string `json:"root_id"`
	AgentID string `json:"agent_id"`
	Title   string `json:"title"`
}

type Counts domain.TokenCounts

type Bucket struct {
	Day           string   `json:"day"`
	SessionID     string   `json:"session_id" description:"Executing session. Empty for system requests such as model verification."`
	Purpose       string   `json:"purpose,omitempty" description:"Request purpose. Omitted for ordinary generation."`
	ProfileID     string   `json:"profile_id"`
	ModelID       string   `json:"model_id,omitempty"`
	ProviderID    string   `json:"provider_id,omitempty"`
	EstimatedCost *float64 `json:"estimated_cost,omitempty" description:"Current configured price for all reported input and output, without cache discounts. No currency conversion or billing data."`
	Counts
}

type Page struct {
	Items []Request `json:"items"`
	Next  string    `json:"next,omitempty"`
}

type Request struct {
	ID                string    `json:"id"`
	StartedAt         time.Time `json:"started_at"`
	ProfileID         string    `json:"profile_id"`
	ModelID           string    `json:"model_id,omitempty"`
	ProviderID        string    `json:"provider_id,omitempty"`
	Purpose           string    `json:"purpose"`
	Status            string    `json:"status"`
	Reported          bool      `json:"reported" description:"Both input and output counts are known."`
	InputTokens       *int      `json:"input_tokens,omitempty"`
	OutputTokens      *int      `json:"output_tokens,omitempty"`
	CachedInputTokens *int      `json:"cached_input_tokens,omitempty"`
	EntryID           string    `json:"entry_id,omitempty"`
}
