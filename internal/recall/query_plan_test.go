package recall

import (
	"strings"
	"testing"
)

func TestSearchPlansFTSCandidatesBeforeBlockLookups(t *testing.T) {
	f := newFixture(t)
	db, release, err := f.recall.acquireDatabase(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, q := range []string{"index needle", "调研", "WMS 调研"} {
		for _, mode := range []struct {
			name    string
			rollout []string
		}{
			{"all_rollouts", nil},
			{"single_rollout", []string{"r1"}},
		} {
			t.Run(q+"/"+mode.name, func(t *testing.T) {
				request, terms, err := normalizeSearch(SearchRequest{Query: q})
				if err != nil {
					t.Fatal(err)
				}
				query, args, _ := searchCandidateQuery(request, terms, cursor{}, mode.rollout)
				// Verify default scope=dialogue pushes the column filter directly into FTS5 MATCH.
				if !strings.HasPrefix(args[0].(string), "dialogue : (") {
					t.Fatalf("expected FTS5 dialogue column filter for %q, got %q", q, args[0])
				}
				rows, err := db.QueryContext(f.ctx, "EXPLAIN QUERY PLAN "+query, args...)
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				ftsIdx, blockLookup := -1, -1
				var plan []string
				for rows.Next() {
					var id, parent, unused int
					var detail string
					if err = rows.Scan(&id, &parent, &unused, &detail); err != nil {
						t.Fatal(err)
					}
					plan = append(plan, detail)
					if strings.Contains(detail, "SCAN blocks_fts VIRTUAL TABLE INDEX") {
						ftsIdx = len(plan)
					}
					if blockLookup < 0 && strings.Contains(detail, "SEARCH b USING INTEGER PRIMARY KEY") {
						blockLookup = len(plan)
					}
					if strings.Contains(detail, "TEMP B-TREE") || strings.Contains(detail, "MATERIALIZE") {
						t.Fatalf("unexpected ephemeral B-tree in hot search plan for %q: %s", q, strings.Join(plan, " | "))
					}
				}
				if err = rows.Err(); err != nil {
					t.Fatal(err)
				}
				if ftsIdx < 0 || blockLookup < ftsIdx {
					t.Fatalf("expected FTS5 to drive rowid lookups for %q: %s", q, strings.Join(plan, " | "))
				}
			})
		}
	}

	// Verify Outline tool_result batch pairing uses the partial call_id index.
	rows, err := db.QueryContext(f.ctx, `EXPLAIN QUERY PLAN SELECT b.id FROM blocks b
 WHERE b.rollout_id=? AND b.kind='tool_result' AND b.call_id IN (?,?)`, "r1", "c1", "c2")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var outlinePlan []string
	usesPartial := false
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err = rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		outlinePlan = append(outlinePlan, detail)
		if strings.Contains(detail, "blocks_tool_result_call") {
			usesPartial = true
		}
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !usesPartial {
		t.Fatalf("expected outline tool_result lookup to use blocks_tool_result_call: %s", strings.Join(outlinePlan, " | "))
	}
}
