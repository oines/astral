package domain

// TokenCounts contains additive counters. A missing cache report contributes
// no input to the cache hit rate denominator.
type TokenCounts struct {
	Requests              int64 `json:"requests"`
	ReportedRequests      int64 `json:"reported_requests" description:"Attempts reporting both input and output token counts."`
	InputTokens           int64 `json:"input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	CacheKnownInputTokens int64 `json:"cache_known_input_tokens" description:"Input tokens from attempts with a known cache-read count, including explicit zero."`
}

func (c *TokenCounts) Merge(b TokenCounts) {
	c.Requests += b.Requests
	c.ReportedRequests += b.ReportedRequests
	c.InputTokens += b.InputTokens
	c.OutputTokens += b.OutputTokens
	c.CachedInputTokens += b.CachedInputTokens
	c.CacheKnownInputTokens += b.CacheKnownInputTokens
}
