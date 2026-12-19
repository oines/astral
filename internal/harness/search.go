package harness

import (
	"unicode/utf8"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/search"
)

// The search service returns a fresh slice per request. Bound only this tool's
// copy, including the UI details, before any result is encoded or persisted.
func webSearchResult(response search.Response) core.ToolExecution {
	for i, result := range response.Results {
		response.Results[i].Summary = webSearchSummary(result.Summary)
	}
	// Keep the object consumed by the UI and Recall without exposing provider IDs.
	details := struct {
		Query   string          `json:"query"`
		Results []search.Result `json:"results"`
	}{response.Query, response.Results}
	return resultJSONWithDetails(response.Results, details)
}

func webSearchSummary(text string) string {
	const limit = 2000
	const suffix = "… [truncated]"
	if len(text) <= limit {
		return text
	}
	// Stop scanning at the first excess code point, even on multi-MiB excerpts.
	keep := limit - utf8.RuneCountInString(suffix)
	count, cut := 0, 0
	for i := range text {
		if count == limit {
			return text[:cut] + suffix
		}
		if count == keep {
			cut = i
		}
		count++
	}
	return text
}
