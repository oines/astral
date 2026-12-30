package gateway

import (
	"net/http"
	"strconv"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/httpcontract"
	"github.com/oines/astral/internal/recall"
)

// Localize completed pages only. Recall's indexes, time bounds, cursors and
// evidence references all use the original instants independent of settings.
func (s *Service) recallRoutes() {
	listParameters := []httpcontract.Parameter{
		{Name: "cursor", Description: "Resume a fixed catalog snapshot; cursors expire after 24 hours. Pass cursor and optional limit, or repeat the same filters."},
		{Name: "limit", Type: "integer", Description: "Sessions per page, default 50; 1–200."},
		{Name: "source", Description: "Filter Session source, such as web or im."},
		{Name: "computer_id", Description: "Filter Sessions bound to a specific Computer."},
		{Name: "cwd", Description: "Filter Sessions whose working directory matches or sits under this path prefix."},
		{Name: "conversation_id", Description: "Filter by the originating IM conversation."},
		{Name: "archived", Type: "boolean", Description: "Omit to include both archived and active Sessions."},
		{Name: "title", Description: "Case-insensitive literal substring of the Session title."},
	}
	httpcontract.Register(s.Contract, s.mux, httpcontract.Operation{Method: "GET", Path: "/v1/sessions", ID: "agentSessions", Tag: "Agent Gateway", CommandAuth: true, Query: listParameters,
		Description: "List this Bot's accessible sessions across Computers, newest activity first. Returns lightweight metadata, includes archived sessions by default, and never opens execution runtimes. Follow next_cursor to enumerate the fixed snapshot."},
		func(_ http.ResponseWriter, r *http.Request, _ httpcontract.Empty) (recall.SessionPage, error) {
			if err := validateRecallQuery(r, listParameters); err != nil {
				return recall.SessionPage{}, err
			}
			values := r.URL.Query()
			limit, err := recallInteger(r, "limit")
			if err != nil {
				return recall.SessionPage{}, err
			}
			var archived *bool
			if values.Has("archived") {
				if values.Get("archived") != "true" && values.Get("archived") != "false" {
					return recall.SessionPage{}, domain.Invalid("archived must be true or false")
				}
				value := values.Get("archived") == "true"
				archived = &value
			}
			page, err := s.Harness.Recall.List(r.Context(), binding(r).AgentID, recall.ListRequest{Cursor: values.Get("cursor"), Limit: integerValue(limit),
				Source: values.Get("source"), ComputerID: values.Get("computer_id"), CWD: values.Get("cwd"),
				ConversationID: values.Get("conversation_id"), Archived: archived, Title: values.Get("title")})
			if err != nil || len(page.Items) == 0 {
				return page, err
			}
			loc, err := s.Harness.Timezone.Location(r.Context())
			if err != nil {
				return recall.SessionPage{}, err
			}
			for i := range page.Items {
				item := &page.Items[i]
				item.CreatedAt = item.CreatedAt.In(loc)
				item.LastActivityAt = item.LastActivityAt.In(loc)
			}
			return page, nil
		})
	httpcontract.Register(s.Contract, s.mux, httpcontract.Operation{Method: "POST", Path: "/v1/sessions/search", ID: "agentSearchSessions", Tag: "Agent Gateway", CommandAuth: true,
		Description: "Search committed text across this Bot's accessible sessions, including earlier turns in the current session before compaction. By default, search dialogue in order of relevance. For tool logs use scope=tool or scope=all, optionally filtering by tool_names. Use group_by=session to group matches and get session_match_count. Independent Fork copies remain distinct and shared ancestors are deduplicated. Open a hit's read_url to read the passage or inspect nearby steps via /v1/sessions/{id}/outline."},
		func(_ http.ResponseWriter, r *http.Request, request recall.SearchRequest) (recall.SearchPage, error) {
			if len(r.URL.Query()) != 0 {
				return recall.SearchPage{}, domain.Invalid("search parameters belong in the JSON body")
			}
			page, err := s.Harness.Recall.Search(r.Context(), binding(r).AgentID, request)
			if err != nil || len(page.Hits) == 0 {
				return page, err
			}
			loc, err := s.Harness.Timezone.Location(r.Context())
			if err != nil {
				return recall.SearchPage{}, err
			}
			for i := range page.Hits {
				page.Hits[i].Time = page.Hits[i].Time.In(loc)
			}
			s.linkSearch(r, &page)
			return page, nil
		})
	outlineParameters := []httpcontract.Parameter{
		{Name: "view", Description: "Outline granularity: steps (default, user/assistant/paired tool_call+tool_result), dialogue (user/assistant/send_message), or user (only user turns)."},
		{Name: "around", Description: "Stable source ref returned by search/outline/history. Centers the outline on this step."},
		{Name: "cursor", Description: "older_cursor or newer_cursor returned by outline. Mutually exclusive with around."},
		{Name: "after", Description: "RFC3339 lower bound (inclusive) on entry time. Mutually exclusive with around."},
		{Name: "before", Description: "RFC3339 upper bound (exclusive) on entry time. Mutually exclusive with around."},
		{Name: "before_count", Type: "integer", Description: "Outline items before around, default 10; 0–200."},
		{Name: "after_count", Type: "integer", Description: "Outline items after around, default 40 (steps) or 20 (dialogue/user); 0–200."},
		{Name: "limit", Type: "integer", Description: "Outline items per page, default 100; 1–500. Omit with around."},
	}
	httpcontract.Register(s.Contract, s.mux, httpcontract.Operation{Method: "GET", Path: "/v1/sessions/{id}/outline", ID: "agentSessionOutline", Tag: "Agent Gateway", CommandAuth: true, Query: outlineParameters,
		Description: "Inspect a session in chronological order. Use view=steps for paired tool calls and results, errors and delegated child_session_id values, or view=dialogue or view=user for messages. On a paired step follow read_url for the tool call and result_read_url for the saved result. Both point to /v1/sessions/{id}/history. Anchor around a ref or filter by after/before timestamps."},
		func(_ http.ResponseWriter, r *http.Request, _ httpcontract.Empty) (recall.OutlinePage, error) {
			if err := validateRecallQuery(r, outlineParameters); err != nil {
				return recall.OutlinePage{}, err
			}
			values := r.URL.Query()
			request := recall.OutlineRequest{
				View:   values.Get("view"),
				Around: values.Get("around"),
				Cursor: values.Get("cursor"),
			}
			after, err := recallTime(r, "after")
			if err != nil {
				return recall.OutlinePage{}, err
			}
			before, err := recallTime(r, "before")
			if err != nil {
				return recall.OutlinePage{}, err
			}
			request.After, request.Before = after, before
			for _, parameter := range []struct {
				name   string
				target **int
			}{{"before_count", &request.BeforeCount}, {"after_count", &request.AfterCount}} {
				value, parseErr := recallInteger(r, parameter.name)
				if parseErr != nil {
					return recall.OutlinePage{}, parseErr
				}
				*parameter.target = value
			}
			limit, err := recallInteger(r, "limit")
			if err != nil {
				return recall.OutlinePage{}, err
			}
			request.Limit = integerValue(limit)
			page, err := s.Harness.Recall.Outline(r.Context(), binding(r).AgentID, r.PathValue("id"), request)
			if err != nil || len(page.Items) == 0 {
				return page, err
			}
			loc, err := s.Harness.Timezone.Location(r.Context())
			if err != nil {
				return recall.OutlinePage{}, err
			}
			for i := range page.Items {
				page.Items[i].Time = page.Items[i].Time.In(loc)
			}
			s.linkSteps(r, &page)
			return page, nil
		})
	readParameters := []httpcontract.Parameter{
		{Name: "around", Description: "Stable source ref returned by search/history. Expands its precise text location on the captured branch."},
		{Name: "cursor", Description: "older_cursor or newer_cursor returned by history. Mutually exclusive with around."},
		{Name: "limit", Type: "integer", Description: "Text parts per history page, default 20; 1–200. Omit with around."},
		{Name: "before", Type: "integer", Description: "Text parts before around, default 2; 0–100."},
		{Name: "after", Type: "integer", Description: "Text parts after around, default 2; 0–100."},
		{Name: "offset", Type: "integer", Description: "Exact zero-based Unicode character offset within around's text part. Omit to center on the reference. Use offset=end, before=0, after=0 to continue a long part."},
		{Name: "length", Type: "integer", Description: "Characters per text part, default 4000; 1–16384. start/end/total_chars describe each returned slice; this is not a total response budget."},
	}
	httpcontract.Register(s.Contract, s.mux, httpcontract.Operation{Method: "GET", Path: "/v1/sessions/{id}/history", ID: "agentHistory", Tag: "Agent Gateway", CommandAuth: true, Query: readParameters,
		Description: "Read normalized history text with roles, tool names, provenance and stable character offsets. With no location, returns recent text parts. With around, returns the hit and its requested neighbors. Items are chronological; follow older_cursor or newer_cursor to navigate. Page cursors keep the original head while the Session grows. References remain usable after restart/index rebuild. This endpoint returns text parts; use the rollout endpoint for raw Core entries. It reads persistent data without loading a model or running a Session."},
		func(_ http.ResponseWriter, r *http.Request, _ httpcontract.Empty) (recall.HistoryPage, error) {
			if err := validateRecallQuery(r, readParameters); err != nil {
				return recall.HistoryPage{}, err
			}
			values := r.URL.Query()
			request := recall.ReadRequest{Cursor: values.Get("cursor"), Around: values.Get("around")}
			for _, parameter := range []struct {
				name   string
				target **int
			}{{"before", &request.Before}, {"after", &request.After}, {"offset", &request.Offset}} {
				value, err := recallInteger(r, parameter.name)
				if err != nil {
					return recall.HistoryPage{}, err
				}
				*parameter.target = value
			}
			for _, parameter := range []struct {
				name   string
				target *int
			}{{"limit", &request.Limit}, {"length", &request.Length}} {
				value, err := recallInteger(r, parameter.name)
				if err != nil {
					return recall.HistoryPage{}, err
				}
				*parameter.target = integerValue(value)
			}
			page, err := s.Harness.Recall.Read(r.Context(), binding(r).AgentID, r.PathValue("id"), request)
			if err != nil || len(page.Items) == 0 {
				return page, err
			}
			loc, err := s.Harness.Timezone.Location(r.Context())
			if err != nil {
				return recall.HistoryPage{}, err
			}
			for i := range page.Items {
				page.Items[i].Time = page.Items[i].Time.In(loc)
			}
			return page, nil
		})
}

func validateRecallQuery(r *http.Request, parameters []httpcontract.Parameter) error {
	allowed := make(map[string]bool, len(parameters))
	for _, parameter := range parameters {
		allowed[parameter.Name] = true
	}
	for name, values := range r.URL.Query() {
		if !allowed[name] || len(values) != 1 {
			return domain.Invalid("unknown or repeated history parameter: " + name)
		}
	}
	return nil
}

func recallInteger(r *http.Request, name string) (*int, error) {
	if !r.URL.Query().Has(name) {
		return nil, nil
	}
	value, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil || value < 0 || (name == "limit" || name == "length") && value == 0 {
		return nil, domain.Invalid("invalid integer history parameter: " + name)
	}
	return &value, nil
}

func recallTime(r *http.Request, name string) (*time.Time, error) {
	if !r.URL.Query().Has(name) {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get(name))
	if err != nil {
		return nil, domain.Invalid("invalid RFC3339 time parameter: " + name)
	}
	utc := parsed.UTC()
	return &utc, nil
}

func integerValue(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}
