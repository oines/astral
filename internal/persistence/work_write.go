package persistence

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oines/astral/internal/domain"
)

// Work IDs and source IDs have disjoint prefixes. A reference from a source
// uses revision zero. Every node revision retains its own edges for replay.
func (tx *Tx) indexWork(ctx context.Context, key ChangeKey, id string, revision int64, refs, deps, previous []string) error {
	w := tx.store.workSQL()
	if len(refs) > 0 {
		_, err := tx.execKey(ctx, key, "INSERT INTO "+w.refs+" (agent_id,id,revision,target_id) SELECT $1,$2,$3,value FROM ("+
			w.list("$4")+") ids WHERE true ON CONFLICT DO NOTHING", key.ID, id, revision, workIDs(refs))
		if err != nil {
			return err
		}
	}
	// Deletion and restoration never change provenance. Historical access
	// restrictions remain in the shared dependency index for the entire ID.
	if len(deps) == 0 {
		return nil
	}
	if len(previous) == 0 && len(deps) == 1 {
		_, err := tx.execKey(ctx, key, "INSERT INTO "+w.deps+" (agent_id,id,session_id) VALUES ($1,$2,$3)", key.ID, id, deps[0])
		return err
	}
	added := deps
	if len(previous) > 0 {
		seen := make(map[string]bool, len(previous))
		for _, dep := range previous {
			seen[dep] = true
		}
		added = nil
		for _, dep := range deps {
			if !seen[dep] {
				added = append(added, dep)
			}
		}
		if len(added) == 0 {
			return nil
		}
	}
	// New private dependencies also protect the entire retained history
	// of downstream records and their evidence.
	consumers := "SELECT CAST($2 AS TEXT) AS id"
	if len(previous) > 0 {
		consumers += " UNION SELECT r.id FROM consumers c JOIN " + w.refs + " r ON r.target_id=c.id WHERE " + w.scope("r") + "r.agent_id=$1"
	}
	_, err := tx.execKey(ctx, key, "WITH RECURSIVE consumers(id) AS ("+consumers+") INSERT INTO "+w.deps+
		" (agent_id,id,session_id) SELECT $1,c.id,o.value FROM consumers c CROSS JOIN ("+w.list("$3")+
		") o WHERE true ON CONFLICT DO NOTHING", key.ID, id, workIDs(added))
	return err
}

func workUnion(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	if len(b) == 1 {
		if slices.Contains(a, b[0]) {
			return a
		}
		return append(slices.Clone(a), b[0])
	}
	ids := make([]string, 0, len(a)+len(b))
	seen := make(map[string]bool, cap(ids))
	for _, all := range [][]string{a, b} {
		for _, id := range all {
			if !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
	}
	return ids
}

func (tx *Tx) workReceipt(ctx context.Context, agentID, opKey, digest string, idsOnly bool) ([]domain.WorkNode, bool, error) {
	w := tx.store.workSQL()
	var previous string
	var revisions []byte
	err := tx.store.scan(ctx, tx.tx, "SELECT digest,revisions FROM "+w.receipts+
		" WHERE "+w.scope("")+"agent_id=$1 AND operation_key=$2", []any{agentID, opKey}, &previous, &revisions)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if previous != digest {
		return nil, true, domain.Conflict("work operation already has different arguments")
	}
	var ids []int64
	if err = json.Unmarshal(revisions, &ids); err != nil {
		return nil, true, err
	}
	var nodes []domain.WorkNode
	if len(ids) > 0 {
		list := w.list("$2")
		if w.pg {
			list = "SELECT value::bigint FROM jsonb_array_elements_text($2::jsonb)"
		}
		fields := w.projection()
		if idsOnly {
			fields = "n.id,n.revision"
			nodes = make([]domain.WorkNode, 0, len(ids))
		}
		err = tx.store.each(ctx, tx.tx, "SELECT "+fields+" FROM "+w.nodes+" n WHERE "+w.scope("n")+
			"n.agent_id=$1 AND n.revision IN ("+list+") ORDER BY n.revision", []any{agentID, string(revisions)}, func(r scanner) error {
			if idsOnly {
				var n domain.WorkNode
				if err := r.Scan(&n.ID, &n.Revision); err != nil {
					return err
				}
				nodes = append(nodes, n)
				return nil
			}
			var raw []byte
			var origins string
			if err := r.Scan(&raw, &origins); err != nil {
				return err
			}
			node, err := decodeWorkNode(raw, origins)
			if err != nil {
				return err
			}
			nodes = append(nodes, node)
			return nil
		})
		if err == nil && len(nodes) != len(ids) {
			err = domain.Missing("work operation", opKey)
		}
	}
	return nodes, true, err
}

func (tx *Tx) saveWork(ctx context.Context, agentID string, n domain.WorkNode, previous []string) error {
	w := tx.store.workSQL()
	key := ChangeKey{Kind: WorkGraphKind, ID: agentID}
	if n.Version > 1 {
		result, err := tx.execKey(ctx, key, "UPDATE "+w.nodes+" SET superseded=$1 WHERE "+w.scope("")+
			"agent_id=$2 AND id=$3 AND superseded=0 AND deleted<>2", n.Revision, agentID, n.ID)
		if err != nil {
			return err
		}
		if !changedRows(result, nil) {
			return domain.Conflict("work changed")
		}
	}
	raw, err := json.Marshal(n)
	if err != nil {
		return err
	}
	deleted := 0
	if n.DeletedAt != nil {
		deleted = 1
	}
	parentCount := 0
	for _, ref := range n.Refs {
		if strings.HasPrefix(ref, "w_") {
			parentCount++
		}
	}
	// Host 8 and Postgres 2 require values for the legacy archived and pinned columns.
	result, err := tx.execKey(ctx, key, "INSERT INTO "+w.nodes+
		" (agent_id,revision,id,session_id,created_ns,archived,pinned,deleted,data,parent_count) VALUES ($1,$2,$3,$4,$5,0,0,$6,$7,$8) ON CONFLICT DO NOTHING",
		agentID, n.Revision, n.ID, n.SessionID, n.CreatedAt.UnixNano(), deleted, raw, parentCount)
	if err != nil {
		return err
	}
	if !changedRows(result, nil) {
		return domain.Conflict("work already exists")
	}
	var deps []string
	if n.Version == 1 || n.Action == "update" {
		deps = n.Dependencies
	}
	if len(n.Includes) > 0 {
		if err := tx.indexMembers(ctx, key, n); err != nil {
			return err
		}
	}
	return tx.indexWork(ctx, key, n.ID, n.Revision, n.Refs, deps, previous)
}

const workSequenceKind = "work_sequence"

// Use the workspace's serialized writer and keep the counter in the same
// transaction as the node and its receipt. Only deleting the Bot resets it.
func (tx *Tx) assignWorkID(ctx context.Context, agentID string, n *domain.WorkNode) error {
	var number int64
	if n.ID != "" {
		// Explicit IDs from imported records can advance, never rewind, the
		// sequence. Existing opaque anchors are left untouched.
		v, err := strconv.ParseInt(strings.TrimPrefix(n.ID, "w_"), 10, 64)
		if err != nil || v <= 0 || n.ID != "w_"+strconv.FormatInt(v, 10) {
			return nil
		}
		number = v
	}
	last, loaded := tx.workSequences[agentID]
	if !loaded {
		err := tx.Maintenance(ctx, workSequenceKind, agentID, &last)
		if err != nil && !domain.IsMissing(err) {
			return err
		}
		if tx.workSequences == nil {
			tx.workSequences = make(map[string]int64)
		}
	}
	if number == 0 {
		if last == math.MaxInt64 {
			return domain.Conflict("Work ID sequence exhausted")
		}
		number = last + 1
		n.ID = "w_" + strconv.FormatInt(number, 10)
	} else if number <= last {
		return nil
	}
	tx.workSequences[agentID] = number
	return nil
}

// A batch writes one high-water mark per Bot, even for thousands of nodes.
func (tx *Tx) saveWorkSequences(ctx context.Context) error {
	for bot, last := range tx.workSequences {
		if err := tx.SaveMaintenance(ctx, workSequenceKind, bot, "complete", last); err != nil {
			return err
		}
	}
	return nil
}

// WriteWork runs inside the caller's authorization and delegation transaction.
// Store.Update serializes writers per workspace, so a batch can reserve a
// contiguous revision range without another lock or in-memory clock.
func (tx *Tx) WriteWork(ctx context.Context, agentID string, cmd domain.WorkWrite) ([]domain.WorkNode, error) {
	if agentID == "" {
		return nil, domain.Invalid("missing work owner")
	}
	switch cmd.Op {
	case "add", "update", "delete", "restore", "purge", "clear":
	case "empty_trash":
		if len(cmd.IDs) != 0 || cmd.IfRevision <= 0 {
			return nil, domain.Invalid("Confirm the current graph revision to empty the entire trash")
		}
	default:
		return nil, domain.Invalid("invalid work mutation")
	}
	if cmd.Key != "" {
		if cmd.Digest == "" {
			raw, err := json.Marshal(cmd)
			if err != nil {
				return nil, err
			}
			h := sha256.Sum256(raw)
			cmd.Digest = hex.EncodeToString(h[:])
		}
		if nodes, ok, err := tx.workReceipt(ctx, agentID, cmd.Key, cmd.Digest, cmd.IDsOnly); ok || err != nil {
			return nodes, err
		}
	}
	head, err := tx.WorkHead(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if cmd.IfRevision > 0 && cmd.IfRevision != head {
		return nil, domain.Conflict("work graph revision changed")
	}
	now := time.Now().UTC()
	var out []domain.WorkNode
	switch cmd.Op {
	case "add":
		n := cmd.Node
		if n.SessionID == "" {
			return nil, domain.Invalid("missing work origin")
		}
		if err := tx.assignWorkID(ctx, agentID, &n); err != nil {
			return nil, err
		}
		if n.CreatedAt.IsZero() {
			n.CreatedAt = now
		}
		if len(n.Includes) > 0 {
			n.Includes = workUnion(nil, n.Includes)
			if err = tx.checkWorkCycle(ctx, agentID, n, n.Includes, false); err != nil {
				return nil, err
			}
		}
		n.Dependencies = workUnion(n.Dependencies, []string{n.SessionID})
		n.Actor, n.Action, n.Status = cmd.Actor, cmd.Op, ""
		n.Version, n.Revision, n.UpdatedAt, n.ObservedAt = 1, head+1, now, now
		if err = tx.saveWork(ctx, agentID, n, nil); err != nil {
			return nil, err
		}
		out = []domain.WorkNode{n}
	case "update":
		out, err = tx.updateWork(ctx, agentID, cmd, head+1, now)
		if err != nil {
			return nil, err
		}
	default:
		ids := cmd.IDs
		// The first reserved revision identifies this removal across storage
		// pages and retries. No clock, client-supplied or project IDs needed.
		batch := head + 1
		all := cmd.Op == "clear" || cmd.Op == "empty_trash"
		purge := cmd.Op == "purge" || cmd.Op == "empty_trash"
		if all {
			ids = nil
		} else if len(ids) == 0 {
			return nil, domain.Invalid("missing work records")
		}
		ids = workUnion(nil, ids)
		q := domain.WorkQuery{Limit: 256}
		if cmd.Op == "restore" || purge {
			q.Filter = "trash"
		}
		if !all {
			out = make([]domain.WorkNode, 0, len(ids))
		}
		for {
			// Bound the number of complete notes held at once. A clear
			// always starts at the front as each write retires a row.
			if !all {
				q.Limit = len(ids)
				if cmd.IDsOnly {
					q.Limit = min(q.Limit, 256)
				}
				q.IDs, ids = ids[:q.Limit], ids[q.Limit:]
			}
			nodes, err := tx.WorkNodes(ctx, agentID, q)
			if err != nil {
				return nil, err
			}
			if !all && len(nodes) != q.Limit {
				return nil, domain.Missing("work", "")
			}
			for _, n := range nodes {
				head++
				if purge {
					n, err = tx.eraseWork(ctx, agentID, n.ID, head, now)
				} else {
					if cmd.Op == "restore" {
						n.DeletedAt = nil
						n.DeleteBatch = 0
					} else {
						n.DeletedAt = &now
						n.DeleteBatch = batch
					}
					n.Version++
					n.Revision, n.UpdatedAt, n.ObservedAt = head, now, now
					n.Actor, n.Action, n.Status = cmd.Actor, cmd.Op, ""
					err = tx.saveWork(ctx, agentID, n, nil)
				}
				if err != nil {
					return nil, err
				}
				if cmd.Op == "clear" || cmd.IDsOnly && !all {
					out = append(out, domain.WorkNode{ID: n.ID, Revision: n.Revision})
				} else if !all {
					out = append(out, n)
				}
			}
			if !all && len(ids) == 0 || all && len(nodes) < q.Limit {
				break
			}
		}
	}
	if cmd.Key != "" {
		revisions := make([]int64, len(out))
		for i, n := range out {
			revisions[i] = n.Revision
		}
		raw, _ := json.Marshal(revisions)
		_, err = tx.execKey(ctx, ChangeKey{Kind: WorkGraphKind, ID: agentID}, "INSERT INTO "+tx.store.workSQL().receipts+
			" (agent_id,operation_key,digest,revisions) VALUES ($1,$2,$3,$4)", agentID, cmd.Key, cmd.Digest, raw)
	}
	return out, err
}
