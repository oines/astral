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
		t.Run(q, func(t *testing.T) {
			request, terms, err := normalizeSearch(SearchRequest{Query: q})
			if err != nil {
				t.Fatal(err)
			}
			query, args := searchQuery(request, terms, cursor{Snapshot: "fixture"}, 20, false, false)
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
