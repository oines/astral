//go:build !daemon

// Package host embeds one or more independent Astral workspaces. The caller
// owns the listener, identity policy and database pool. Open one active runtime
// per workspace. A workspace may be used by multiple authorized callers.
package host

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/oines/astral-core/store/postgres"
	"github.com/oines/astral-core/store/sqlite"
	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/datamigrate"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/httpapi"
	"github.com/oines/astral/internal/localdata"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/workspace"
)

type Services = schema.Services
type SessionScope = schema.SessionScope
type SessionConfig = schema.SessionConfig
type ComputerScope = schema.ComputerScope
type ComputerEnvironment = schema.ComputerEnvironment
type DiscoveryOptions = schema.DiscoveryOptions
type DescribeComputer = schema.DescribeComputer
type AcquireComputer = schema.AcquireComputer

type Config struct {
	// Directory holds private local state. PostgreSQL workspaces use a
	// namespace-specific child for skills, the local lock and rebuildable indexes.
	// Preserve skill snapshots on transfer. The pairing identity is in the vault.
	Directory string
	Version   string
	Postgres  *Postgres
	Services  Services
	// ConfigureSession runs on runtime open. Return callbacks to resolve
	// instructions per request and versioned tools at idle run boundaries.
	ConfigureSession schema.ConfigureSession
	DescribeComputer DescribeComputer
	AcquireComputer  AcquireComputer
	// ModelClient is borrowed. The caller closes its idle connections.
	ModelClient *http.Client
	HTTP        HTTP
	// ResumeFromIdle lets an intentional wake deliver a due schedule. Leave
	// false after a crash or ordinary shutdown to retain missed-run semantics.
	ResumeFromIdle bool
	// Lifetime belongs to the owning host. Cancellation stops admission and
	// drains the workspace. Wait for Close before transferring ownership.
	Lifetime context.Context
}

// Postgres selects both native stores. Use a pgx/v5/stdlib pool, an immutable
// namespace, and a stable private 32-byte key unique to this workspace.
type Postgres struct {
	Pool      *sql.DB
	Namespace string
	Key       []byte
}

// InitializePostgres installs both shared layouts before the application
// accepts traffic. Use the deployment role here, and a DML-only pool in Open.
// A failed deployment can safely retry both initializers.
func InitializePostgres(ctx context.Context, pool *sql.DB) error {
	if err := postgres.Initialize(ctx, pool); err != nil {
		return err
	}
	return persistence.MigratePostgres(ctx, pool)
}

type Workspace struct {
	runtime    workspace.Runtime
	api        *httpapi.API
	handler    http.Handler
	lock       *os.File
	life       context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	active     sync.WaitGroup
	inFlight   atomic.Int64
	admissions uint64 // guarded by mu, detects requests that finish during an idle check
	stopOwner  func() bool
	closeOnce  sync.Once
	closeErr   error
}

// Open prepares storage before accepting inputs or starting channel delivery.
// ctx bounds initialization only. Call Close to shut down a successful Open.
func Open(ctx context.Context, c Config) (_ *Workspace, err error) {
	if c.Lifetime != nil {
		if err := c.Lifetime.Err(); err != nil {
			return nil, err
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(c.Lifetime, cancel)
		defer stop()
	}
	if c.Directory == "" {
		return nil, errors.New("workspace directory is required")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := filepath.Abs(c.Directory)
	if err != nil {
		return nil, err
	}
	if pg := c.Postgres; pg != nil {
		dir = filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte(pg.Namespace))))
	}
	w := new(Workspace)
	w.lock, err = localdata.Lock(filepath.Join(dir, "server.lock"))
	if err != nil {
		return nil, err
	}
	life := c.Lifetime
	if life == nil {
		life = context.Background()
	}
	w.life, w.cancel = context.WithCancel(life)
	var upgrade *datamigrate.Upgrade
	defer func() {
		if err != nil {
			err = errors.Join(err, w.shutdown(upgrade))
		}
	}()
	rt := &w.runtime
	if pg := c.Postgres; pg != nil {
		rt.Store, err = persistence.OpenPostgres(ctx, pg.Pool, pg.Namespace, pg.Key)
		if err != nil {
			return nil, err
		}
		store, openErr := postgres.Open(ctx, pg.Pool, pg.Namespace)
		if openErr != nil {
			return nil, openErr
		}
		rt.CoreStore = store
	} else {
		upgrade, err = datamigrate.Prepare(ctx, dir, c.Version, localdata.ProtectPrivate)
		if err != nil {
			return nil, err
		}
		rt.Store, err = persistence.Open(dir)
		if err != nil {
			return nil, err
		}
		store, openErr := sqlite.Open(filepath.Join(dir, "core.db"))
		if openErr != nil {
			return nil, openErr
		}
		rt.CoreStore = store
	}
	// Scope upstream cache keys and provider-side conversation headers even
	// when two workspaces deliberately use identical local session IDs.
	key, err := rt.Store.RolloutCursorKey()
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(key)
	opts := workspace.Options{Directory: dir, Version: c.Version, ModelClient: c.ModelClient, SessionPrefix: fmt.Sprintf("%x-", hash[:12]),
		Harness: harness.Options{Lifetime: w.life, Services: c.Services, ConfigureSession: c.ConfigureSession,
			DescribeComputer: c.DescribeComputer, AcquireComputer: c.AcquireComputer}}
	if err = rt.Prepare(ctx, opts); err != nil {
		return nil, err
	}
	w.register(c.HTTP, c.Version)
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = upgrade.Commit(); err != nil {
		return nil, err
	}
	upgrade = nil
	if rt.Channels != nil {
		if err = rt.Channels.Start(w.life); err != nil {
			return nil, err
		}
	}
	if err = rt.StartBackground(w.life, c.ResumeFromIdle); err != nil {
		return nil, err
	}
	if err = w.life.Err(); err != nil {
		return nil, err
	}
	if c.Lifetime != nil {
		w.mu.Lock()
		w.stopOwner = context.AfterFunc(c.Lifetime, func() { _ = w.Close() })
		w.mu.Unlock()
	}
	return w, nil
}

// enter joins the caller's cancellation with shutdown without replacing its
// context values. Closing admission and counting requests are serialized.
func (w *Workspace) enter(ctx context.Context) (context.Context, func(), error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.life.Err() != nil {
		return nil, nil, errors.New("workspace closed")
	}
	w.admissions++
	w.inFlight.Add(1)
	w.active.Add(1)
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(w.life, cancel)
	return ctx, func() { stop(); cancel(); w.inFlight.Add(-1); w.active.Done() }, nil
}

// Close cancels outstanding requests and joins workers before releasing stores.
// Call it outside request handlers and session callbacks.
func (w *Workspace) Close() error {
	w.closeOnce.Do(func() { w.closeErr = w.shutdown(nil) })
	return w.closeErr
}

func (w *Workspace) shutdown(upgrade *datamigrate.Upgrade) error {
	w.mu.Lock()
	if w.stopOwner != nil {
		w.stopOwner()
	}
	w.cancel()
	w.mu.Unlock()
	if w.api != nil && w.api.Config.ACP != nil {
		w.api.Config.ACP.Close()
	}
	w.active.Wait()
	ctx := context.Background()
	err := w.runtime.Stop(ctx)
	if w.runtime.Hub != nil {
		err = errors.Join(err, w.runtime.Hub.Close())
	}
	err = errors.Join(err, w.runtime.CloseStores())
	if err == nil {
		err = upgrade.Rollback(ctx)
	}
	return errors.Join(err, w.lock.Close())
}
