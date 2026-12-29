package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/oines/astral/internal/domain"
)

const WorkGraphKind = "work_graph"

// WorkCountLimit is an inclusive lower bound for very wide branches.
const WorkCountLimit = 1000

// Both databases accept numbered $n parameters. Keep the table names and
// expressions that differ between backends here. Administrative Postgres
// connections may bypass RLS, so every joined table has its own scope guard.
type workSQL struct {
	nodes, sources, refs, deps, receipts string
	pg                                   bool
}

var sqliteWork = workSQL{
	nodes: "work_nodes", sources: "work_sources", refs: "work_refs", deps: "work_dependencies", receipts: "work_receipts",
}

var postgresWork = workSQL{
	nodes: "astral_host.work_nodes", sources: "astral_host.work_sources", refs: "astral_host.work_refs",
	deps: "astral_host.work_dependencies", receipts: "astral_host.work_receipts", pg: true,
}

func (s *Store) workSQL() *workSQL {
	if s.postgres != nil {
		return &postgresWork
	}
	return &sqliteWork
}

func (w *workSQL) scope(alias string) string {
	if !w.pg {
		return ""
	}
	if alias != "" {
		alias += "."
	}
	return alias + "namespace_key=astral_host.scope() AND "
}

func (w *workSQL) field(name string) string {
	if w.pg {
		return "(astral_host.fields(n.data)->>'" + name + "')"
	}
	return "json_extract(n.data,'$." + name + "')"
}

func (w *workSQL) list(placeholder string) string {
	if w.pg {
		return "SELECT value FROM jsonb_array_elements_text(" + placeholder + "::jsonb)"
	}
	return "SELECT value FROM json_each(" + placeholder + ")"
}

func (w *workSQL) projection() string {
	aggregate := "json_group_array(d.session_id)"
	if w.pg {
		aggregate = "coalesce(json_agg(d.session_id)::text,'[]')"
	}
	return "n.data,(SELECT " + aggregate + " FROM " + w.deps + " d WHERE " + w.scope("d") + "d.agent_id=n.agent_id AND d.id=n.id)"
}

type workArgs []any

func (a *workArgs) bind(v any) string {
	*a = append(*a, v)
	return "$" + strconv.Itoa(len(*a))
}

func workIDs[T string | int64](ids []T) string {
	encoded, _ := json.Marshal(ids)
	return string(encoded)
}

// Scope by all origins before applying order, page sizes or aggregate counts.
// A nil allowance belongs to a trusted owner. An empty one never matches.
func (w *workSQL) visible(a *workArgs, allowed []string) string {
	if allowed == nil {
		return ""
	}
	if len(allowed) == 0 {
		return " AND 0=1"
	}
	// Keep the scope check correlated by ID. Without the boundary a cold
	// Postgres namespace can plan an anti-join over *all* dependencies for
	// every output row before reaching LIMIT.
	boundary := ""
	if w.pg {
		boundary = " OFFSET 0"
	}
	return " AND NOT EXISTS (SELECT 1 FROM " + w.deps + " d WHERE " + w.scope("d") +
		"d.agent_id=n.agent_id AND d.id=n.id AND d.session_id NOT IN (" + w.list(a.bind(workIDs(allowed))) + ")" + boundary + ")"
}

// SQLite often prefers a reverse scan of the revision PK over a sparse
// partial index to satisfy ORDER BY. In particular a Bot with only one old
// root must not pay a full history scan on every overview.
func (w *workSQL) indexHint(q domain.WorkQuery) string {
	if w.pg || q.Ref != "" || q.Targets != nil {
		return ""
	}
	if q.At > 0 || q.History {
		if q.IDs != nil || q.WorkID != "" {
			return " INDEXED BY work_versions"
		}
		return ""
	}
	switch {
	case q.IDs != nil || q.WorkID != "":
		return " INDEXED BY work_current"
	case q.Filter == "roots":
		return " INDEXED BY work_roots"
	case q.Filter == "structural":
		return " INDEXED BY work_structural"
	case q.Filter == "running":
		return " INDEXED BY work_running"
	case q.ExecutionID != "":
		return " INDEXED BY work_execution"
	case q.ChildSessionID != "":
		return " INDEXED BY work_child"
	case q.SessionID != "":
		return " INDEXED BY work_sessions"
	case q.Filter == "" || q.Filter == "all" || q.Filter == "active" || q.Filter == "overview":
		return " INDEXED BY work_recent"
	}
	return ""
}

// Start from the indexed incoming edges and stop at the caller's limit.
// Each edge is a point lookup of one unique node revision.
func (w *workSQL) dependents() string {
	if w.pg {
		return " FROM " + w.refs + " r JOIN LATERAL (SELECT * FROM " + w.nodes + " WHERE " + w.scope("") +
			"agent_id=$1 AND revision=r.revision OFFSET 0) n ON true WHERE " + w.scope("r") + "r.agent_id=$1 AND r.revision>0"
	}
	return " FROM " + w.refs + " r CROSS JOIN " + w.nodes + " n ON n.agent_id=$1 AND n.revision=r.revision WHERE r.agent_id=$1 AND r.revision>0"
}

type workReadMode uint8

const (
	workNodeRows workReadMode = iota
	workSourceRows
	workCountRows
	workHeadingRows
)

func (w *workSQL) query(agentID string, q domain.WorkQuery, mode workReadMode) (string, []any, error) {
	source := mode == workSourceRows
	a := workArgs{agentID}
	table, order := w.nodes, "n.revision DESC"
	if source {
		table, order = w.sources, "n.created_ns DESC,n.id"
	}
	body := " FROM " + table + " n"
	if !source {
		body += w.indexHint(q)
	} else if q.EntryIDs != nil || q.WorkIDs != nil || q.IDs != nil || q.Targets != nil || q.Ref != "" || q.EntryID != "" || q.InputID != "" || q.ExecutionID != "" {
		// Sort the sparse matches, not the entire chronological evidence index.
		order = "n.created_ns+0 DESC,n.id"
	}
	body += " WHERE " + w.scope("n") + "n.agent_id=$1"
	if !source && q.Ref != "" {
		body = w.dependents() + " AND r.target_id=" + a.bind(q.Ref)
		order = "r.revision DESC"
	}
	body += w.visible(&a, q.Allowed)
	if q.IDs != nil {
		body += " AND n.id IN (" + w.list(a.bind(workIDs(q.IDs))) + ")"
	}
	if source && q.Ref != "" {
		body += " AND n.id IN (SELECT r.id FROM " + w.refs + " r WHERE " + w.scope("r") + "r.agent_id=$1 AND r.revision=0 AND r.target_id=" + a.bind(q.Ref) + ")"
	}
	if source && (q.EntryIDs != nil || q.WorkIDs != nil || q.Targets != nil) {
		var items []string
		from := "SELECT x.id FROM " + w.sources + " x WHERE " + w.scope("x") + "x.agent_id=$1 AND "
		if q.EntryIDs != nil {
			items = append(items, from+"x.entry_id IN ("+w.list(a.bind(workIDs(q.EntryIDs)))+")")
		}
		if q.WorkIDs != nil {
			items = append(items, from+"x.work_id IN ("+w.list(a.bind(workIDs(q.WorkIDs)))+")")
		}
		if q.Targets != nil {
			items = append(items, "SELECT r.id FROM "+w.refs+" r WHERE "+w.scope("r")+
				"r.agent_id=$1 AND r.revision=0 AND r.target_id IN ("+w.list(a.bind(workIDs(q.Targets)))+")")
		}
		body += " AND n.id IN (" + strings.Join(items, " UNION ALL ") + ")"
	} else if !source && q.Targets != nil {
		body += " AND n.revision IN (SELECT r.revision FROM " + w.refs + " r WHERE " + w.scope("r") +
			"r.agent_id=$1 AND r.revision>0 AND r.target_id IN (" + w.list(a.bind(workIDs(q.Targets))) + "))"
	}
	if q.SessionID != "" {
		body += " AND n.session_id=" + a.bind(q.SessionID)
	}
	if q.ChildSessionID != "" {
		body += " AND " + w.field("child_session_id") + "=" + a.bind(q.ChildSessionID)
	}
	for _, f := range []struct{ name, value string }{{"entry_id", q.EntryID}, {"execution_id", q.ExecutionID}, {"input_id", q.InputID}} {
		if f.value != "" {
			col := "n." + f.name
			if !source {
				col = w.field(f.name)
			}
			body += " AND " + col + "=" + a.bind(f.value)
		}
	}
	if q.After != nil {
		body += " AND n.created_ns>=" + a.bind(q.After.UnixNano())
	}
	if q.Before != nil {
		body += " AND n.created_ns<" + a.bind(q.Before.UnixNano())
	}
	if source {
		body += w.liveSource()
		if q.WorkID != "" {
			body += " AND n.work_id=" + a.bind(q.WorkID)
		}
	} else {
		if q.WorkID != "" {
			body += " AND n.id=" + a.bind(q.WorkID)
		}
		if q.Since > 0 {
			body += " AND n.revision>" + a.bind(q.Since)
		}
		if q.At > 0 {
			upper := a.bind(q.At)
			body += " AND n.revision<=" + upper
			if !q.History {
				body += " AND (n.superseded=0 OR n.superseded>" + upper + ")"
			}
		} else if !q.History {
			body += " AND n.superseded=0"
		}
		switch q.Filter {
		case "", "all", "active", "overview", "roots", "running", "structural":
			body += " AND n.deleted=0 AND n.archived=0"
			if q.Filter == "roots" {
				body += " AND n.parent_count=0"
			}
			if q.Filter == "structural" {
				body += " AND n.parent_count<>1"
			}
			if q.Filter == "running" {
				body += " AND " + w.field("child_session_id") + " IS NOT NULL"
			}
		case "trash":
			// Legacy archives share the trash until restored or purged.
			body += " AND (n.deleted=1 OR (n.deleted=0 AND n.archived=1))"
		case "changes":
			// Erasure leaves only a marker for the owner. There is no
			// evidence left with which to authorize exposing its ID.
			if q.Allowed != nil {
				body += " AND n.deleted<>2"
			}
		default:
			return "", nil, domain.Invalid("unknown work filter")
		}
		if q.History {
			order = "n.revision"
		}
		if q.Search != "" {
			needle := a.bind(q.Search)
			col := "lower(n.id||' '||" + w.field("title") + "||' '||coalesce(" + w.field("note") + ",''))"
			fn := "instr"
			if w.pg {
				fn = "strpos"
			}
			body += " AND " + fn + "(" + col + ",lower(" + needle + "))>0"
		}
	}
	if mode == workCountRows {
		return "SELECT COUNT(*)" + body, a, nil
	}
	fields := w.projection()
	if mode == workHeadingRows {
		// Directory reads still use the same indexed filters and permission
		// predicate. Keep notes and dependency lists in storage.
		fields = "n.id,n.created_ns," + w.field("title") + ",coalesce(" + w.field("refs") + ",'[]')"
		if q.Filter == "roots" {
			return "SELECT " + fields + body + " ORDER BY " + order, a, nil
		}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 150
	}
	return "SELECT " + fields + body + " ORDER BY " + order + " LIMIT " + a.bind(limit) + " OFFSET " + a.bind(max(0, q.Offset)), a, nil
}

type WorkHeading struct {
	ID, Title string
	CreatedAt time.Time
	Refs      []string
}

// WorkHeadings streams the complete root set, plus bounded samples
// of recent activity. Pagination for explicit work reads stays independent.
func (s *Store) WorkHeadings(ctx context.Context, agentID string, q domain.WorkQuery, visit func(WorkHeading)) error {
	query, args, err := s.workSQL().query(agentID, q, workHeadingRows)
	if err != nil {
		return err
	}
	return s.each(ctx, nil, query, args, func(r scanner) error {
		var h WorkHeading
		var created int64
		var refs string
		if err := r.Scan(&h.ID, &created, &h.Title, &refs); err != nil {
			return err
		}
		if refs != "[]" {
			if err := json.Unmarshal([]byte(refs), &h.Refs); err != nil {
				return err
			}
		}
		h.CreatedAt = time.Unix(0, created).UTC()
		visit(h)
		return nil
	})
}

func decodeWork(raw []byte, origins string, record any, deps *[]string) error {
	if err := json.Unmarshal(raw, record); err != nil {
		return err
	}
	return json.Unmarshal([]byte(origins), deps)
}

// Host 8 and Postgres 2 previously distinguished archive from trash.
// Prefer an explicit deletion time if an archived record was later deleted.
func decodeWorkNode(raw []byte, origins string) (domain.WorkNode, error) {
	var row struct {
		domain.WorkNode
		ArchivedAt *time.Time `json:"archived_at"`
	}
	if err := decodeWork(raw, origins, &row, &row.Dependencies); err != nil {
		return domain.WorkNode{}, err
	}
	if row.DeletedAt == nil {
		row.DeletedAt = row.ArchivedAt
	}
	switch row.Action {
	case "archive", "trash":
		row.Action = "delete"
	case "recover":
		row.Action = "restore"
	}
	return row.WorkNode, nil
}

func (s *Store) workNodes(ctx context.Context, tx *sql.Tx, agentID string, q domain.WorkQuery) ([]domain.WorkNode, error) {
	query, args, err := s.workSQL().query(agentID, q, workNodeRows)
	if err != nil {
		return nil, err
	}
	result := []domain.WorkNode{}
	err = s.each(ctx, tx, query, args, func(r scanner) error {
		var raw []byte
		var origins string
		if err := r.Scan(&raw, &origins); err != nil {
			return err
		}
		n, err := decodeWorkNode(raw, origins)
		if err != nil {
			return err
		}
		result = append(result, n)
		return nil
	})
	return result, err
}
func (s *Store) WorkNodes(ctx context.Context, agentID string, q domain.WorkQuery) ([]domain.WorkNode, error) {
	return s.workNodes(ctx, nil, agentID, q)
}
func (tx *Tx) WorkNodes(ctx context.Context, agentID string, q domain.WorkQuery) ([]domain.WorkNode, error) {
	return tx.store.workNodes(ctx, tx.tx, agentID, q)
}

func (s *Store) WorkCount(ctx context.Context, agentID string, q domain.WorkQuery) (int, error) {
	query, args, err := s.workSQL().query(agentID, q, workCountRows)
	if err != nil {
		return 0, err
	}
	var count int64
	err = s.scan(ctx, nil, query, args, &count)
	return int(count), err
}

// WorkCounts returns live direct connections per requested anchor.
// Restrict the aggregation to the requested page rather than the whole Bot.
func (s *Store) WorkCounts(ctx context.Context, agentID string, allowed, ids []string) (map[string]int, error) {
	result := map[string]int{}
	if len(ids) == 0 {
		return result, nil
	}
	w := s.workSQL()
	a := workArgs{agentID, workIDs(ids)}
	query := "SELECT anchor.value,(SELECT COUNT(*) FROM (SELECT 1" + w.dependents() +
		" AND r.target_id=anchor.value AND n.superseded=0 AND n.archived=0 AND n.deleted=0" +
		w.visible(&a, allowed) + " LIMIT " + strconv.Itoa(WorkCountLimit) + ") visible) FROM (" + w.list("$2") + ") anchor"
	err := s.each(ctx, nil, query, a, func(r scanner) error {
		var id string
		var n int64
		if err := r.Scan(&id, &n); err != nil {
			return err
		}
		if n > 0 {
			result[id] = int(n)
		}
		return nil
	})
	return result, err
}

func (s *Store) workNode(ctx context.Context, tx *sql.Tx, agentID, id string) (domain.WorkNode, error) {
	w := s.workSQL()
	var node domain.WorkNode
	var raw []byte
	var origins string
	err := s.scan(ctx, tx, "SELECT "+w.projection()+" FROM "+w.nodes+" n WHERE "+w.scope("n")+
		"n.agent_id=$1 AND n.id=$2 AND n.superseded=0 AND n.deleted<>2", []any{agentID, id}, &raw, &origins)
	if errors.Is(err, sql.ErrNoRows) {
		err = domain.Missing("work", id)
	}
	if err == nil {
		node, err = decodeWorkNode(raw, origins)
	}
	return node, err
}
func (s *Store) WorkNode(ctx context.Context, agentID, id string) (domain.WorkNode, error) {
	return s.workNode(ctx, nil, agentID, id)
}
func (tx *Tx) WorkNode(ctx context.Context, agentID, id string) (domain.WorkNode, error) {
	return tx.store.workNode(ctx, tx.tx, agentID, id)
}

// Erasure adds a final empty revision, so the head never regresses even
// when the most recent node is permanently removed.
func (s *Store) workHead(ctx context.Context, tx *sql.Tx, agentID string) (int64, error) {
	w := s.workSQL()
	var revision int64
	err := s.scan(ctx, tx, "SELECT coalesce(max(revision),0) FROM "+w.nodes+" WHERE "+w.scope("")+"agent_id=$1", []any{agentID}, &revision)
	return revision, err
}
func (s *Store) WorkHead(ctx context.Context, agentID string) (int64, error) {
	return s.workHead(ctx, nil, agentID)
}
func (tx *Tx) WorkHead(ctx context.Context, agentID string) (int64, error) {
	return tx.store.workHead(ctx, tx.tx, agentID)
}
