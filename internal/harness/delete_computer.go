package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/wake"
)

// DeleteComputer removes a revoked registration, its event endpoints, and
// events not yet accepted by Core. Historical Sessions and FileRefs retain
// their identity and cannot silently start using a newly enrolled Computer.
func (s *Service) DeleteComputer(ctx context.Context, id string, revision int64) error {
	// A revoked or already absent source cannot receive new events. Check it
	// before discovering targets, then recheck the confirmation in the delete Tx.
	var current domain.Computer
	if err := s.Store.Get(ctx, "computers", id, &current); err != nil && !domain.IsMissing(err) {
		return err
	} else if err == nil && !current.Revoked {
		return domain.Conflict("请先撤销连接，再删除电脑。")
	}
	// A workspace can reopen without event delivery. Permanent removal of
	// the Computer must still clean up its previously persisted endpoints.
	endpoints := s.WakeEndpoints
	if endpoints == nil {
		endpoints = wake.New(s.Store, nil, nil)
	}
	targets, err := endpoints.SnapshotComputerTargets(ctx, id)
	if err != nil {
		return err
	}
	var roots []string
	for _, target := range targets {
		root, err := s.sessionTreeID(ctx, target)
		if domain.IsMissing(err) {
			continue
		}
		if err != nil {
			return err
		}
		roots = append(roots, root)
	}
	slices.Sort(roots)
	for _, root := range slices.Compact(roots) {
		release, err := s.treeLocks.Lock(ctx, root)
		if err != nil {
			return err
		}
		defer release()
	}
	unlock, err := s.lockRuntimeAdmissions(ctx, targets, false, func(r *runtime) {
		r.cancelPassiveLocked(func(input *passiveAdmission) bool { return input.external })
	})
	if err != nil {
		return err
	}
	err = endpoints.WithComputerDeletion(ctx, id, func(ctx context.Context, sessionID, batchID, digest string) (bool, error) {
		receipt, err := s.CoreStore.LookupInput(ctx, sessionID, batchID)
		if errors.Is(err, core.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if receipt.Digest != digest {
			return false, domain.Conflict("external event batch identity was used for different content")
		}
		return true, nil
	}, func(tx *persistence.Tx) error {
		var computer domain.Computer
		if err := tx.Get(ctx, "computers", id, &computer); err != nil {
			if domain.IsMissing(err) {
				return nil
			}
			return err
		}
		if computer.Revision != revision {
			return domain.Conflict("电脑已发生变化，请刷新后重试。")
		}
		if !computer.Revoked {
			return domain.Conflict("请先撤销连接，再删除电脑。")
		}
		agents, err := tx.List(ctx, "agents")
		if err != nil {
			return err
		}
		for _, item := range agents {
			var agent domain.Agent
			if err := json.Unmarshal(item.Data, &agent); err != nil {
				return err
			}
			if !agent.AllowsComputer(id) && agent.DefaultComputerID != id {
				continue
			}
			agent.AllowedComputers = slices.DeleteFunc(agent.AllowedComputers, func(value string) bool { return value == id })
			if agent.DefaultComputerID == id {
				agent.DefaultComputerID = ""
			}
			if err := tx.Save(ctx, "agents", &agent.Meta, &agent); err != nil {
				return err
			}
		}
		if err := tx.DeleteSecret(ctx, computer.TokenID); err != nil {
			return err
		}
		return tx.Purge(ctx, "computers", id, computer.Revision)
	})
	unlock()
	if err != nil {
		return err
	}
	// This drops Server-side RPC state only. No request is sent to stop the
	// Daemon service or change files, containers, volumes, or running programs.
	s.Hub.Forget(id)
	return nil
}
