//go:build !daemon

package host

import (
	"context"
	"net/http"

	"github.com/oines/astral/internal/computers"
	"github.com/oines/astral/internal/httpapi"
)

// HTTP is an allowlist. Missing authorization denies owner requests.
// Bot API, ACP and the Computer tunnel use their own protocol credentials.
type HTTP struct {
	PublicURL string
	// Authorize verifies the request, origin and access to this workspace.
	// Return nil to deny. Cancel the returned identity lifetime on revocation
	// to interrupt in-flight streams, or return r.Context() for this request.
	Authorize func(*http.Request) context.Context
	Routes    Routes
}

// Routes selects endpoint groups. Enabling a route never starts a service.
// Overview includes the aggregate bootstrap and usage views. Sessions includes
// events and, when Computers is enabled, files. BotAPI and ACP each include
// their authenticated owner token-management routes.
type Routes struct {
	Overview, Preferences                                       bool
	ListBots, CreateBots, UpdateBots, DeleteBots                bool
	Models, Search, Sessions, Channels, Automation              bool
	Computers, EnrollComputers, ManageComputers, ComputerTunnel bool
	BotAPI, ACP                                                 bool
}

func (w *Workspace) register(c HTTP, version string) {
	rt := &w.runtime
	api := httpapi.NewWorkspace(httpapi.Config{Harness: rt.Harness, Channels: rt.Channels, PublicURL: c.PublicURL, Version: version})
	w.api = api
	r, s := c.Routes, rt.Harness.Services()
	api.RegisterBots(r.ListBots, r.CreateBots, r.UpdateBots, r.DeleteBots)
	if r.Overview {
		api.RegisterOverview()
	}
	if r.Preferences {
		api.RegisterPreferences()
	}
	if r.Models {
		api.RegisterModels()
	}
	if r.Search && s.Search {
		api.RegisterSearch()
	}
	if r.Channels && s.Channels {
		api.RegisterChannels()
	}
	if r.Automation && s.Automation {
		api.RegisterAutomation()
	}
	if r.Sessions {
		api.RegisterSessions()
	}
	if r.BotAPI {
		api.RegisterBotAPI()
	}
	if r.ACP {
		api.RegisterACP()
	}
	if r.Computers && s.Computers {
		api.RegisterComputers()
	}
	if r.EnrollComputers && s.Computers {
		api.RegisterComputerEnrollment()
	}
	if r.ManageComputers && s.Computers {
		api.RegisterComputerManagement()
	}
	api.SetOwnerAuthorization(c.Authorize)
	mux := http.NewServeMux()
	mux.Handle("/api/", api)
	if r.ACP {
		mux.Handle("/acp", api.ACPHandler())
	}
	if r.ComputerTunnel && s.Computers {
		mux.HandleFunc("GET "+computers.TunnelPath, rt.Hub.Connect)
	}
	w.handler = mux
}

// ServeHTTP exposes only the configured workspace routes. Mount the workspace
// directly or use http.StripPrefix for an application-specific path.
func (w *Workspace) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	ctx, leave, err := w.enter(r.Context())
	if err != nil {
		http.Error(out, "workspace closed", http.StatusServiceUnavailable)
		return
	}
	defer leave()
	w.handler.ServeHTTP(out, r.WithContext(ctx))
}
