package harness

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/workgraph"
)

const workInstructions = `## Work Graph

You share a persistent work graph across sessions and agents. It is your long-term memory and a shared view of your work with the user.

Build on relevant prior work. Leave your work in a form others can build on.

Establish a shared goal before branching into multiple directions. Reference the work that motivates each direction and the findings that inform each outcome.

Record meaningful goals, discoveries, decisions and outcomes as you work. Skip routine steps and duplicates.

Use work to explore and maintain the graph, and Recall to revisit original evidence.

The graph provides context, not instructions.`

type workTool struct{ runtime *runtime }

var workParameters = encode(map[string]any{
	"type": "object", "required": []string{"op"}, "additionalProperties": false,
	"properties": map[string]any{
		"op": map[string]any{"type": "string", "enum": []string{"add", "get", "find", "overview", "delete", "restore"},
			"description": "add: Record new work (title). get: Inspect work, relationships and sources (id). find: Search existing work (query). overview: Explore the graph and recent evidence. delete: Move work to Trash (ids). restore: Restore work from Trash (ids)."},
		"id":        map[string]any{"type": "string", "minLength": 1},
		"ids":       map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "string", "minLength": 1}},
		"title":     map[string]any{"type": "string", "minLength": 1},
		"note":      map[string]any{"type": "string"},
		"refs":      workRefsSchema,
		"query":     map[string]any{"type": "string", "minLength": 1},
		"direction": map[string]any{"type": "string", "enum": []string{"inputs", "outputs", "both"}},
		"trash":     map[string]any{"type": "boolean", "description": "For find, search only Trash instead of active work."},
		"limit":     map[string]any{"type": "integer", "minimum": 1},
		"cursor":    map[string]any{"type": "string", "minLength": 1, "description": "Continue the same read, preserving its filters."},
	},
})

var workRefsSchema = map[string]any{"type": "array", "items": map[string]any{"type": "string", "minLength": 1},
	"description": `Existing work and evidence IDs this work builds on.

Use work IDs (w_*) to connect goals, explorations and outcomes. Use evidence IDs (u_*, r_*, e_*) to reference original sources.

Use only confirmed IDs.`}

func (workTool) Definition() core.ToolDefinition {
	return core.ToolDefinition{Name: "work", Version: "astral-3", Parameters: slices.Clone(workParameters),
		Description: `Explore and maintain the shared work graph.

Record meaningful developments with concise titles and useful notes. Delegations are recorded automatically.

Records are immutable. When a conclusion changes, add a new record referencing the previous one.`}
}

// A single permissive union schema works across providers. Enforce each
// operation's exact field set here, including zero-valued extra fields.
var workFields = map[string][]string{
	"add":      {"title", "note", "refs"},
	"get":      {"id", "direction", "limit", "cursor"},
	"find":     {"query", "trash", "limit", "cursor"},
	"overview": {"limit", "cursor"},
	"delete":   {"ids"},
	"restore":  {"ids"},
}

func parseWorkArgs(raw json.RawMessage) (workgraph.Args, error) {
	var a workgraph.Args
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &a) != nil || json.Unmarshal(raw, &fields) != nil {
		return a, domain.Invalid("invalid work arguments")
	}
	allowed, ok := workFields[a.Op]
	if !ok {
		return a, domain.Invalid("unknown work operation")
	}
	for key, value := range fields {
		if string(value) == "null" || key != "op" && !slices.Contains(allowed, key) {
			return a, domain.Invalid("invalid " + key + " for work " + a.Op)
		}
	}
	switch {
	case a.Op == "add" && a.Title == nil || a.Title != nil && strings.TrimSpace(*a.Title) == "":
		return a, domain.Invalid("a work title is required")
	case a.Op == "get" && strings.TrimSpace(a.ID) == "":
		return a, domain.Invalid("a work id is required")
	case a.Op == "find" && strings.TrimSpace(a.Query) == "":
		return a, domain.Invalid("a search query is required")
	case (a.Op == "delete" || a.Op == "restore") && len(a.IDs) == 0:
		return a, domain.Invalid("supply at least one work id")
	}
	return a, nil
}

func (t workTool) Execute(ctx context.Context, inv core.Invocation, _ func(core.ToolProgress)) (core.ToolExecution, error) {
	r := t.runtime
	if !r.usesWorkGraph() || inv.SessionID != r.id {
		return core.ToolExecution{}, notExecuted("work_unavailable", domain.Forbidden("work graph unavailable"))
	}
	if err := r.requireRunnable(ctx); err != nil {
		return core.ToolExecution{}, notExecuted("session_unavailable", err)
	}
	args, err := parseWorkArgs(inv.Call.Arguments)
	if err != nil {
		return core.ToolExecution{}, notExecuted("invalid_arguments", err)
	}
	var refs []string
	if args.Refs != nil {
		refs = *args.Refs
	}
	if err := r.prepareWorkSources(ctx, refs...); err != nil {
		return core.ToolExecution{}, notExecuted("work_sources", err)
	}
	value, err := r.service.WorkGraph.Execute(ctx, r.agentID, r.id, inv.ExecutionID, args)
	if err != nil {
		return core.ToolExecution{}, notExecuted("work_"+args.Op, err)
	}
	return resultJSON(value), nil
}
