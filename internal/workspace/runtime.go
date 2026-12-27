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
	"github.com/oines/astral/internal/securetransport"
	"github.com/oines/astral/internal/skills"
)

// Runtime owns its two store handles, never a caller's pool or HTTP server.
// The owner serializes initialization and shutdown, including failed opens.
type Runtime struct {
	Store     *persistence.Store
	CoreStore interface {
		core.Store
		io.Closer
	}
	Hub      *computers.Hub
	Harness  *harness.Service
	Channels *channels.Service
}

// Prepare restores durable operations before any channel can receive messages.
// The local directory holds this workspace's identity, skills and indexes.
func (w *Runtime) Prepare(ctx context.Context, directory, version string) error {
	identity, err := securetransport.Load(filepath.Join(directory, "computer-identity"))
	if err != nil {
		return err
	}
	w.Hub = computers.NewHub(w.Store)
	w.Hub.SetIdentity(identity)
	w.Hub.Skills, err = skills.New(w.Store, directory)
	if err != nil {
		return err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 32
	bridge := &modelbridge.Bridge{
		Store: w.Store, Version: version, HTTPClient: &http.Client{Transport: transport},
		ModelCatalog:  modelbridge.NewModelCatalog(filepath.Join(directory, "cache", "models.dev.json"), nil),
		UsageRecorder: modelusage.Recorder{Store: w.Store},
	}
	w.Harness = harness.NewWithIndex(w.Store, w.CoreStore, bridge, w.Hub, directory)
	w.Channels = channels.New(w.Store, w.Harness)
	if err = w.Harness.ResumeSessionDeletions(ctx); err != nil {
		return err
	}
	gw := gateway.New(w.Harness, w.Channels)
	w.Hub.Gateway = gw.Handle
	w.Hub.Wake = gw.HandleWake
	return nil
}

// StartAutomation runs after channel recovery and any managed local connection.
func (w *Runtime) StartAutomation(ctx context.Context) error {
	if err := w.Harness.Schedules.Start(ctx); err != nil {
		return err
	}
	if err := w.Harness.WakeEndpoints.Start(ctx); err != nil {
		return err
	}
	w.Harness.Recall.StartBackground(ctx)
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
		w.Harness.Models.HTTPClient.CloseIdleConnections()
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
