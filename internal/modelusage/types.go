// Package modelusage combines persisted Core attempts and auxiliary Host calls
// for the Owner. Inherited Rollout entries never count as new requests.
package modelusage

import "github.com/oines/astral/internal/domain"

type Overview struct {
	Timezone   string   `json:"timezone"`
	Days       []string `json:"days"`
	TodayHours []Counts `json:"today_hours" description:"All sessions and models today by local start hour (0–23). A repeated hour is combined and a skipped hour stays zero."`
	Buckets    []Bucket `json:"buckets"`
	Partial    bool     `json:"partial" description:"Some attempt history could not be read."`
}

type Counts domain.TokenCounts

type Bucket struct {
	Day        string `json:"day"`
	AgentID    string `json:"agent_id" description:"Owning Bot. Empty for system requests such as model verification."`
	ProfileID  string `json:"profile_id"`
	ModelID    string `json:"model_id,omitempty"`
	ProviderID string `json:"provider_id,omitempty"`
	Counts
}
