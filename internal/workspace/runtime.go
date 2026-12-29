//go:build !daemon

// Package workspace assembles the services of one independent data domain.
// Deployment, HTTP policy, administrator accounts and listeners live outside it.
package workspace

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/channels"
	"github.com/oines/astral/internal/computers"
	"github.com/oines/astral/internal/gateway"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/modelbridge"
	"github.com/oines/astral/internal/modelusage"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/skills"
)

// Runtime owns its two store handles, never a caller's pool or HTTP server.
// The owner serializes initialization and shutdown, including failed opens.
type Runtime struct {
	transport *http.Transport
	Store     *persistence.Store
	CoreStore interface {
		core.Store
		io.Closer
	}
	Hub      *computers.Hub
	Harness  *harness.Service
	Channels *channels.Service
}

type Options struct {
	Directory     string
	Version       string
	Harness       harness.Options
	ModelClient   *http.Client
	SessionPrefix string
}

// Prepare restores durable operations before any channel can receive messages.
// The local directory holds this workspace's identity, skills and indexes.
func (w *Runtime) Prepare(ctx context.Context, opts Options) error {
	directory := opts.Directory
	if opts.Harness.Services.Computers {
		identity, err := computerIdentity(ctx, w.Store, directory)
		if err != nil {
			return err
		}
		w.Hub = computers.NewHub(w.Store)
		w.Hub.SetIdentity(identity)
		if opts.Harness.Services.ManagedSkills {
			w.Hub.Skills, err = skills.New(w.Store, directory)
			if err != nil {
				return err
			}
		}
	}
	client := opts.ModelClient
	if client == nil {
		if transport, ok := http.DefaultTransport.(*http.Transport); ok {
			w.transport = transport.Clone()
			w.transport.MaxIdleConnsPerHost = 32
			client = &http.Client{Transport: w.transport}
		} else {
			client = &http.Client{}
		}
	}
	bridge := &modelbridge.Bridge{
		Store: w.Store, Version: opts.Version, HTTPClient: client, SessionPrefix: opts.SessionPrefix,
		ModelCatalog:  modelbridge.NewModelCatalog(filepath.Join(directory, "cache", "models.dev.json"), opts.ModelClient),
		UsageRecorder: modelusage.Recorder{Store: w.Store},
	}
	w.Harness = harness.Assemble(w.Store, w.CoreStore, bridge, w.Hub, directory, opts.Harness)
	if opts.Harness.Services.Channels {
		w.Channels = channels.New(w.Store, w.Harness)
	}
	if w.Hub != nil {
		gw := gateway.NewRuntime(w.Harness, w.Channels)
		w.Hub.Gateway = gw.Handle
		if w.Harness.WakeEndpoints != nil {
			w.Hub.Wake = gw.HandleWake
		}
	}
	w.Harness.StartWorkers()
	return w.Harness.ResumeSessionDeletions(ctx)
}

// StartBackground runs after channel recovery and any managed local connection.
func (w *Runtime) StartBackground(ctx context.Context, resume bool) error {
	if w.Harness.Schedules != nil {
		start := w.Harness.Schedules.Start
		if resume {
			start = w.Harness.Schedules.Resume
		}
		if err := start(ctx); err != nil {
			return err
		}
	}
	if w.Harness.WakeEndpoints != nil {
		if err := w.Harness.WakeEndpoints.Start(ctx); err != nil {
			return err
		}
	}
	if w.Harness.Services().Recall {
		w.Harness.Recall.StartBackground(ctx)
	}
	return nil
}

// Stop ends inbound work and joins session workers while computers are still available.
func (w *Runtime) Stop(ctx context.Context) error {
	var err error
	if w.Channels != nil {
		err = w.Channels.Close(ctx)
	}
	if w.Harness != nil {
		err = errors.Join(err, w.Harness.Close(ctx))
		if w.transport != nil {
			w.transport.CloseIdleConnections()
		}
	}
	return err
}

// CloseStores runs after the tunnel, requests and any deployment workers drain.
func (w *Runtime) CloseStores() error {
	var err error
	if w.CoreStore != nil {
		err = w.CoreStore.Close()
	}
	if w.Store != nil {
		err = errors.Join(err, w.Store.Close())
	}
	return err
}
