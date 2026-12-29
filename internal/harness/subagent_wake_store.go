package harness

import (
	"context"

	core "github.com/oines/astral-core"
)

// Only Core Session configuration uses this adapter. Service.CoreStore keeps
// the original Store, including Host-owned optional deletion capabilities.
// Notifications carry no entries or payloads; the worker reads durable facts.
type subagentWakeStore struct {
	core.Store
	runtime *runtime
}

type sizedRolloutReads interface {
	GetSized(context.Context, string, string) (core.Record, int, error)
	ScanSized(context.Context, string, core.Query) (core.Page, int, error)
}

type sizedSubagentWakeStore struct {
	subagentWakeStore
	sizedRolloutReads
}

func (r *runtime) sessionCoreStore() core.Store {
	wrapped := subagentWakeStore{Store: r.service.CoreStore, runtime: r}
	if reads, ok := r.service.CoreStore.(sizedRolloutReads); ok {
		return sizedSubagentWakeStore{subagentWakeStore: wrapped, sizedRolloutReads: reads}
	}
	return wrapped
}

func (s subagentWakeStore) Commit(ctx context.Context, id string, commit core.Commit) (core.Receipt, error) {
	receipt, err := s.Store.Commit(ctx, id, commit)
	if err == nil {
		s.runtime.service.directoryRevision.Add(1)
		if id == s.runtime.id {
			s.runtime.recordRunProgress(commit.Entries, receipt.Version)
			if s.runtime.usesWorkGraph() {
				s.runtime.service.workSources.committed(id, commit.Entries)
			}
		}
		s.runtime.service.wakeSubagents(id)
		s.runtime.service.wakeExternal(id)
	}
	return receipt, err
}

func (s subagentWakeStore) LookupCommit(ctx context.Context, id, commitID string) (core.Receipt, error) {
	receipt, err := s.Store.LookupCommit(ctx, id, commitID)
	if err == nil {
		s.runtime.service.directoryRevision.Add(1)
		// Core also confirms a possibly durable write through LookupCommit when
		// the original Commit/Fork response was lost.
		if s.runtime.usesWorkGraph() {
			s.runtime.service.workSources.notify(id)
		}
		s.runtime.service.wakeSubagents(id)
		s.runtime.service.wakeExternal(id)
	}
	return receipt, err
}

func (s subagentWakeStore) Fork(ctx context.Context, request core.ForkRequest) (core.RuntimeState, error) {
	state, err := s.Store.Fork(ctx, request)
	if err == nil {
		s.runtime.service.directoryRevision.Add(1)
		s.runtime.service.wakeSubagents(request.TargetID)
	}
	return state, err
}
