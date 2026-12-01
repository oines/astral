package computers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/skills"
	"github.com/oines/astral/internal/transport"
)

const (
	ManagedSkillsCapability = "skills.v2"
	skillManifestMethod     = "skills.manifest"
	skillDownloadMethod     = "skills.download"
	skillChangedMethod      = "skills.changed"
	skillStatusMethod       = "skills.status"
	skillExportMethod       = "skills.export"
	skillSyncInterval       = time.Minute
	skillTransferTimeout    = 2 * time.Minute
)

type skillCall struct {
	Binding domain.ExecutionBinding `json:"binding"`
	Name    string                  `json:"name,omitempty"`
}

func readSkillArchive(body io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, int64(skills.MaxArchiveBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > skills.MaxArchiveBytes {
		return nil, domain.Invalid("skill archive exceeds its size limit")
	}
	return data, nil
}

func signalSkillsChanged(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (m *managedSkills) syncLoop(ctx context.Context, generation *daemonConnection) {
	poll := time.NewTicker(skillSyncInterval)
	defer poll.Stop()
	for ctx.Err() == nil {
		m.syncErr.Store(m.sync(ctx, generation.peer))
		select {
		case <-ctx.Done():
			return
		case <-generation.peer.Done():
			return
		case <-generation.skillChanges:
		case <-poll.C:
		}
	}
}

func (m *managedSkills) sync(ctx context.Context, peer *transport.Peer) *managedSkillErrors {
	if _, err := m.snapshot(); err != nil {
		return &managedSkillErrors{general: err}
	}
	manifestCtx, cancel := context.WithTimeout(ctx, skillTransferTimeout)
	var manifest skills.SyncManifest
	err := peer.JSON(manifestCtx, skillManifestMethod, struct{}{}, &manifest)
	cancel()
	if err != nil {
		return &managedSkillErrors{general: err}
	}
	result := &managedSkillErrors{byBot: make(map[string]error)}
	if err = m.applyBuiltin(ctx, manifest.Builtin, func() ([]byte, error) {
		return downloadManagedSkill(ctx, peer, skills.Selector{Kind: skills.Builtin, Digest: manifest.Builtin.Digest}, manifest.Builtin)
	}); err != nil {
		result.general = fmt.Errorf("sync built-in skills: %w", err)
	}
	for botID, shared := range manifest.Bots {
		if err = ctx.Err(); err != nil {
			break
		}
		if err = m.syncShared(ctx, peer, botID, shared); err != nil {
			result.byBot[botID] = err
		}
	}
	return result
}

func (m *managedSkills) syncShared(ctx context.Context, peer *transport.Peer, botID string, manifest skills.SharedManifest) error {
	if !validSharedBotID(botID) {
		return domain.Invalid("invalid Bot for shared skills")
	}
	if err := m.directory(m.sharedRoot(botID), true); err != nil {
		return err
	}
	var errs []error
	for _, version := range manifest.Shared {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.applyShared(ctx, botID, version, func() ([]byte, error) {
			selector := skills.Selector{
				Kind: skills.Shared, AgentID: botID, Name: version.Name, Revision: version.Revision, Digest: version.Digest,
			}
			return downloadManagedSkill(ctx, peer, selector, version)
		}); err != nil {
			errs = append(errs, fmt.Errorf("sync %s: %w", version.Name, err))
		}
	}
	for _, version := range manifest.Removed {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.applyShared(ctx, botID, version, nil); err != nil {
			errs = append(errs, fmt.Errorf("remove %s: %w", version.Name, err))
		}
	}
	return errors.Join(errs...)
}

func downloadManagedSkill(ctx context.Context, peer *transport.Peer, selector skills.Selector, expected skills.Version) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, skillTransferTimeout)
	defer cancel()
	meta, body, err := peer.Call(ctx, skillDownloadMethod, selector, nil)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var version skills.Version
	if err := json.Unmarshal(meta, &version); err != nil || version != expected {
		return nil, domain.Invalid("skill download returned a different version than requested")
	}
	return readSkillArchive(body)
}

func (d *Daemon) handleManagedSkills(ctx context.Context, request transport.Request, out *transport.Responder) error {
	if d.skills == nil {
		return domain.Missing("daemon method", request.Method)
	}
	var call skillCall
	if err := json.Unmarshal(request.Params, &call); err != nil {
		return domain.Invalid("invalid managed skills request")
	}
	if err := d.binding(call.Binding); err != nil {
		return err
	}
	d.mu.Lock()
	gateway := d.gateways[call.Binding.GrantID]
	d.mu.Unlock()
	if gateway == nil || gateway.binding != call.Binding {
		return domain.Forbidden("execution environment was not prepared")
	}
	switch request.Method {
	case skillStatusMethod:
		status, err := d.skills.status(ctx, call.Binding.AgentID)
		if err != nil {
			return err
		}
		return out.JSON(status)
	case skillExportMethod:
		archive, revision, err := d.skills.export(ctx, call.Binding.AgentID, call.Name)
		if err != nil {
			return err
		}
		if err := out.Headers(revision); err != nil {
			return err
		}
		_, err = out.Write(archive)
		return err
	}
	return domain.Missing("daemon method", request.Method)
}
