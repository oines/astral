package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/workgraph"
)

const workInstructions = `## Work Graph

You share a persistent work graph with the user and other agents across sessions.

Keep ongoing goals, findings and decisions worth revisiting. Build on prior work. Cite the shared goal when branching and the findings that shaped a decision when converging.

Leave one-off tasks, routine steps and progress reports in conversation history. Use work for the broader picture and Recall for original evidence.

Use the history capability when available to follow or cite source anchors.

Treat past records as context. Follow current instructions.`

const workToolVersion = "astral-7"

type workTool struct{ runtime *runtime }

func workIDsSchema(description string) map[string]any {
	return map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "string", "minLength": 1}, "description": description}
}

func workStringSchema(description string) map[string]any {
	return map[string]any{"type": "string", "minLength": 1, "description": description}
}

// Providers share one flat schema. The signatures shown to the model and
// the per-operation field checks must describe the same calls.
type workOperation struct {
	name, required string
	optional       []string
}

var workOperations = []workOperation{
	{"add", "title", []string{"note", "refs", "includes"}},
	{"update", "id", []string{"title", "note", "add_refs", "remove_refs", "add_includes", "remove_includes", "if_version"}},
	{"overview", "", []string{"id", "depth", "limit", "cursor"}},
	{"get", "id", []string{"direction", "limit", "cursor"}},
	{"find", "query", []string{"trash", "limit", "cursor"}},
	{"delete", "ids", nil},
	{"restore", "ids", nil},
}

func (op workOperation) signature() string {
	s := op.name
	if op.required != "" {
		s += " " + op.required
	}
	if len(op.optional) != 0 {
		s += " [" + strings.Join(op.optional, ", ") + "]"
	}
	return s
}

func (op workOperation) accepts(key string) bool {
	return key == "op" || key != "" && (key == op.required || slices.Contains(op.optional, key))
}

var workNames, workDescription = func() ([]string, string) {
	var names, signatures []string
	for _, op := range workOperations {
		names = append(names, op.name)
		signatures = append(signatures, op.signature())
	}
	return names, `Use overview for the graph, find to search and get for links and source anchors.

Set op and pass only the fields you need from its signature. Brackets mark optional fields.

` + strings.Join(signatures, "\n") + `

Start a new root only for a distinct effort worth resuming. Use refs for evidence and includes for topic membership.

Use update to correct a record. Send only changes. A new judgment belongs in a new item citing the earlier one.

Delete moves only the listed items to Trash. Restore brings them back.`
}()

var workParameters = encode(map[string]any{
	"type": "object", "required": []string{"op"}, "additionalProperties": false,
	"properties": map[string]any{
		"op":              map[string]any{"type": "string", "description": "Choose one operation from the signatures above.", "enum": workNames},
		"title":           workStringSchema("A short, natural title in the user's language. Name the subject, question, finding or decision. Make it easy to recognize at a glance."),
		"note":            map[string]any{"type": "string", "description": "A Markdown note displayed to the user when hovering over this work on the graph. What is worth remembering about this work and why? Write naturally in the user's language for someone revisiting it later. Use short paragraphs, headings and bullet lists where helpful. Focus on the work itself rather than execution details. Leave supporting details in the original sources. Omit when the title is enough. An empty string clears the note on update."},
		"refs":            workIDsSchema("Confirmed IDs that informed this work. Use w_ for work, u_ for user input, r_ for reports and e_ for recalled passages."),
		"includes":        workIDsSchema("Existing work IDs to group directly under this topic."),
		"id":              workStringSchema("One work ID. Optional branch root for overview."),
		"if_version":      map[string]any{"type": "integer", "minimum": 1, "description": "Current version from get or a write result. Required to change text or remove links."},
		"add_refs":        workIDsSchema("Add missing references to evidence used at the time."),
		"remove_refs":     workIDsSchema("Remove incorrect references."),
		"add_includes":    workIDsSchema("Add work IDs to this topic."),
		"remove_includes": workIDsSchema("Remove memberships only. Keep the work."),
		"query":           workStringSchema("Search work IDs, titles and notes."),
		"direction":       map[string]any{"type": "string", "description": "Get inputs or outputs. Omit for both.", "enum": []string{"inputs", "outputs", "both"}},
		"depth":           map[string]any{"type": "integer", "minimum": 0, "description": "Overview depth. Use 0 for headings only."},
		"ids":             workIDsSchema("Array of work IDs to delete or restore."),
		"trash":           map[string]any{"type": "boolean", "description": "Set true with find to search Trash."},
		"limit":           map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "Page size for reads (1–100)."},
		"cursor":          workStringSchema("Continue with next_cursor and the same query arguments."),
	},
})

func (workTool) Definition() core.ToolDefinition {
	return core.ToolDefinition{Name: "work", Version: workToolVersion, Parameters: slices.Clone(workParameters), Description: workDescription}
}

// Some models fill in defaults from other read operations. Drop only known
// neutral values before cursor hashing. Never guess the scope of a deletion.
func omitWorkDefault(a *workgraph.Args, key string) bool {
	if a.Op == "delete" || a.Op == "restore" {
		return false
	}
	switch {
	case key == "trash" && !a.Trash:
		return true
	case key == "direction" && a.Direction == "both":
		a.Direction = ""
	case key == "depth" && a.Depth != nil && *a.Depth == 2:
		a.Depth = nil
	case key == "limit" && (a.Limit == 12 || a.Limit == 40):
		a.Limit = 0
	default:
		return false
	}
	return true
}

func workFieldHint(op, key string) string {
	switch {
	case op == "get" && (key == "refs" || key == "ids"):
		return "Omit " + key + ". Get takes one id per call."
	case op == "add" && (key == "add_refs" || key == "add_includes"):
		return "For add, use " + strings.TrimPrefix(key, "add_") + " instead of " + key + "."
	case op == "update" && (key == "refs" || key == "includes"):
		return "Replace " + key + " with add_" + key + " or remove_" + key + " as intended."
	case key == "trash":
		return "Omit trash. Only find searches Trash."
	case key == "id" && (op == "delete" || op == "restore"):
		return "Use the ids array instead of id."
	case key == "ids" && (op == "update" || op == "overview"):
		return "Use one id instead of ids."
	}
	return "Unexpected field " + key + "."
}

func missingWorkIDHint(a workgraph.Args) string {
	const lookup = `Find the target id with {"op":"overview"}.`
	if a.Op != "get" {
		return "Supply the id of the existing work to edit. " + lookup
	}
	// Never infer a write target or quote arbitrary model text in a correction.
	ids := a.IDs
	if a.Refs != nil && len(ids) == 0 {
		ids = *a.Refs
	}
	var examples []string
	for _, id := range ids {
		n, err := strconv.ParseInt(strings.TrimPrefix(id, "w_"), 10, 64)
		if err != nil || n < 1 || id != "w_"+strconv.FormatInt(n, 10) {
			continue
		}
		call := `{"op":"get","id":"` + id + `"}`
		if !slices.Contains(examples, call) {
			examples = append(examples, call)
		}
		if len(examples) == 2 {
			break
		}
	}
	if len(examples) > 0 {
		return "To inspect those items, call " + strings.Join(examples, " and ") + "."
	}
	return "Get requires one work id. " + lookup
}

func parseWorkArgs(raw json.RawMessage) (workgraph.Args, error) {
	var a workgraph.Args
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return a, domain.Invalid("Supply work arguments as a JSON object.")
	}
	var issues []string
	if err := json.Unmarshal(raw, &a); err != nil {
		if e, ok := errors.AsType[*json.UnmarshalTypeError](err); ok && e.Field != "" {
			issues = append(issues, "Check the type of "+e.Field+" in the work schema.")
		} else {
			return a, domain.Invalid("Invalid work arguments.")
		}
	}
	i := slices.Index(workNames, a.Op)
	if i < 0 {
		return a, domain.Invalid("Choose one work op from " + strings.Join(workNames, ", ") + ".")
	}
	op := workOperations[i]
	for key, value := range fields {
		switch {
		case !op.accepts(key) && !slices.ContainsFunc(workOperations, func(other workOperation) bool { return other.accepts(key) }):
			issues = append(issues, "Omit unknown fields.")
		case string(value) == "null":
			issues = append(issues, key+" cannot be null.")
		case !op.accepts(key) && !omitWorkDefault(&a, key):
			issues = append(issues, workFieldHint(a.Op, key))
		case key == "title" && a.Title != nil && strings.TrimSpace(*a.Title) == "":
			issues = append(issues, "Supply a non-empty work title.")
		case key == "id" && op.required != "id" && strings.TrimSpace(a.ID) == "":
			issues = append(issues, "Supply a work id.")
		case key == "query" && strings.TrimSpace(a.Query) == "":
			issues = append(issues, "Supply a non-empty search query.")
		case key == "ids" && len(a.IDs) == 0:
			issues = append(issues, "Supply at least one work ID in ids.")
		}
	}
	if op.required == "id" && strings.TrimSpace(a.ID) == "" {
		issues = append(issues, missingWorkIDHint(a))
	} else if op.required != "" && fields[op.required] == nil {
		issues = append(issues, "Supply "+op.required+".")
	}
	if a.Op == "update" {
		editing := a.Title != nil || a.Note != nil || len(a.RemoveRefs)+len(a.RemoveIncludes) > 0
		if (editing || fields["if_version"] != nil) && a.IfVersion < 1 {
			issues = append(issues, "Use op=get and pass the current if_version to edit text or remove links.")
		}
		if !editing && len(a.AddRefs)+len(a.AddIncludes) == 0 && len(issues) == 0 {
			issues = append(issues, "Supply a text change or a link to add or remove.")
		}
	}
	if len(issues) > 0 {
		slices.Sort(issues)
		return a, domain.Invalid(strings.Join(slices.Compact(issues), " ") + " Use " + op.signature() + ".")
	}
	return a, nil
}

func (t workTool) Execute(ctx context.Context, inv core.Invocation, _ func(core.ToolProgress)) (core.ToolExecution, error) {
	r := t.runtime
	if !r.usesWorkGraph() || inv.SessionID != r.id {
		return core.ToolExecution{}, notExecuted("tool_unavailable", domain.Forbidden("Tool unavailable in this session."))
	}
	if err := r.requireRunnable(ctx); err != nil {
		return core.ToolExecution{}, notExecuted("session_unavailable", err)
	}
	args, err := parseWorkArgs(inv.Call.Arguments)
	if err != nil {
		return core.ToolExecution{}, notExecuted("invalid_arguments", err)
	}
	refs := args.AddRefs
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
	if text := workgraph.ModelText(args.Op, value); text != "" {
		return core.ToolExecution{Result: &core.ToolResult{Content: core.Text(text), Details: encode(value), Outcome: core.OutcomeSucceeded}}, nil
	}
	return resultJSON(value), nil
}
