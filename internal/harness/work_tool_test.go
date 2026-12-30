package harness

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

func TestWorkToolIgnoresOnlyNeutralReadDefaults(t *testing.T) {
	for _, pair := range [][2]string{
		{`{"op":"add","title":"Topic"}`, `{"op":"add","title":"Topic","trash":false,"direction":"both","depth":2,"limit":12}`},
		{`{"op":"update","id":"w_1","note":"","if_version":1}`, `{"op":"update","id":"w_1","note":"","if_version":1,"trash":false,"limit":40}`},
		{`{"op":"get","id":"w_1","limit":25}`, `{"op":"get","id":"w_1","limit":25,"depth":2,"trash":false}`},
		{`{"op":"overview","depth":0}`, `{"op":"overview","depth":0,"direction":"both"}`},
		{`{"op":"find","query":"copy","trash":true}`, `{"op":"find","query":"copy","trash":true,"depth":2}`},
	} {
		want, err := parseWorkArgs([]byte(pair[0]))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := parseWorkArgs([]byte(pair[1])); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s changed request or cursor scope: %+v %v", pair[1], got, err)
		}
	}
	for _, extra := range []string{`"trash":true`, `"trash":null`, `"trash":"false"`, `"limit":20`, `"depth":0`, `"direction":"inputs"`, `"unknown":false`, `"if_version":1`, `"add_refs":["w_1"]`} {
		if _, err := parseWorkArgs([]byte(`{"op":"add","title":"Topic",` + extra + `}`)); err == nil {
			t.Fatalf("ignored %s", extra)
		}
	}
	for _, op := range []string{"delete", "restore"} {
		if _, err := parseWorkArgs(encode(map[string]any{"op": op, "ids": []string{"w_1"}, "trash": false})); err == nil {
			t.Fatalf("%s accepted an ambiguous target", op)
		}
	}
}

func TestWorkToolReportsAllMisplacedFields(t *testing.T) {
	raw := []byte(`{"op":"update","id":"w_1","note":"keep","includes":["w_2"],"refs":["w_3"],"limit":20,"trash":true,"cursor":null}`)
	_, err := parseWorkArgs(raw)
	if err == nil {
		t.Fatal("unexpected write")
	}
	for _, hint := range []string{"add_includes or remove_includes", "add_refs or remove_refs", "Omit trash", "Unexpected field limit", "cursor cannot be null", "pass the current if_version", "Use update id ["} {
		if !strings.Contains(err.Error(), hint) {
			t.Errorf("missing %q in %q", hint, err)
		}
	}
}

func TestWorkToolSuggestsSeparateReadsAndExplicitWriteTargets(t *testing.T) {
	const lookup = `{"op":"overview"}`
	const first = `{"op":"get","id":"w_582"}`
	const second = `{"op":"get","id":"w_584"}`
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{`{"op":"get","refs":["w_582","w_584"]}`, []string{"Omit refs", first, second}},
		{`{"op":"get","ids":["w_582"]}`, []string{"Omit ids", first}},
		{`{"op":"get","trash":false}`, []string{"one work id", lookup}},
		{`{"op":"get","id":"","refs":["u_secret","w_0","w_001","w_582\nsecret"],"secret":null}`, []string{lookup}},
		{`{"op":"update","title":"secret","refs":["w_589"]}`, []string{lookup, "existing work", "add_refs or remove_refs", "if_version"}},
		{`{"op":"add","title":"secret","add_refs":["w_589"],"add_includes":["w_582"]}`, []string{"use refs instead of add_refs", "use includes instead of add_includes"}},
	} {
		_, err := parseWorkArgs([]byte(tc.raw))
		if err == nil {
			t.Fatalf("executed ambiguous request %s", tc.raw)
		}
		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s missing %q in %q", tc.raw, want, err)
			}
		}
		for _, unsafe := range []string{"secret", "w_0", "w_589"} {
			if strings.Contains(err.Error(), unsafe) {
				t.Errorf("echoed untrusted data or inferred a write target in %q", err)
			}
		}
	}
}

func TestWorkToolCorrectsMembershipWithoutPartialWrites(t *testing.T) {
	const title = "具身智能行业调研（2026 年末）"
	f := newFixture(t, 0, func(_ context.Context, n int, _ map[string]any) any {
		switch n {
		case 1:
			return toolReply("start", "work", map[string]any{"op": "add", "title": title, "trash": false})
		case 2:
			return toolReply("child", "work", map[string]any{"op": "add", "title": "技术前沿"})
		case 3:
			return toolReply("wrong", "work", map[string]any{"op": "update", "id": "w_1", "if_version": 1, "includes": []string{"w_2"}, "note": "前沿调研"})
		case 4:
			return toolReply("retry", "work", map[string]any{"op": "update", "id": "w_1", "if_version": 1, "add_includes": []string{"w_2"}, "note": "前沿调研"})
		default:
			return textReply("Done.")
		}
	})
	if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "research", Text: title}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, f.session.ID)
	req := subagentTestRequest(t, f, f.session.ID)
	if !slices.ContainsFunc(req.Messages, func(m core.Message) bool {
		return m.Role == core.RoleTool && m.Name == "work" && strings.Contains(m.Content[0].Text, "add_includes or remove_includes")
	}) {
		t.Fatal("the model received no actionable correction")
	}
	nodes, err := f.store.WorkNodes(f.ctx, f.agent.ID, domain.WorkQuery{Limit: 3})
	if err != nil || len(nodes) != 2 || !slices.ContainsFunc(nodes, func(n domain.WorkNode) bool {
		return n.ID == "w_1" && n.Title == title && n.Note == "前沿调研" && n.Version == 2 && slices.Equal(n.Includes, []string{"w_2"})
	}) {
		t.Fatalf("unexpected state after retry: %+v %v", nodes, err)
	}
}
