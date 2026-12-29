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
// Overview includes Bot, session and model summaries, preferences and usage.
// Bootstrap lists schedules and Computers only with their routes. Sessions includes
// events and frozen images. Attachments controls uploads and referenced files. Files enables path access.
// SelectComputer changes a session's Computer or working directory.
// Diagnostics exposes raw history, entries, model requests and rollout exports.
// Protocol access and owner token management are separate choices.
type Routes struct {
	// WorkGraph enables authorized owner graph browsing and management.
	WorkGraph                                                   bool
	Overview, Preferences                                       bool
	ListBots, CreateBots, UpdateBots, DeleteBots                bool
	Models, ModelUsage, Search, Sessions, Channels              bool
	Schedules, WakeEndpoints                                    bool
	Attachments, Files, Diagnostics, SelectComputer             bool
	Computers, EnrollComputers, ManageComputers, ComputerTunnel bool
	BotAPI, BotTokens, ACP, ACPTokens                           bool
}

func (w *Workspace) register(c HTTP, version string) {
	rt := &w.runtime
	api := httpapi.NewEmbedded(httpapi.Config{Harness: rt.Harness, Channels: rt.Channels, PublicURL: c.PublicURL, Version: version}, c.Routes.BotAPI)
	w.api = api
	r, s := c.Routes, rt.Harness.Services()
	api.RegisterBots(r.ListBots, r.CreateBots, r.UpdateBots, r.DeleteBots)
	schedules := r.Schedules && s.Schedules
	computersEnabled := r.Computers && s.Computers
	if r.WorkGraph && s.WorkGraph {
		api.RegisterWorkGraph()
	}
	if r.Overview {
		api.RegisterOverview(schedules, computersEnabled)
	}
	if r.Preferences {
		api.RegisterPreferences()
	}
	if r.ModelUsage {
		api.RegisterModelUsage()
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
	if schedules {
		api.RegisterSchedules()
	}
	if r.WakeEndpoints && s.WakeEndpoints {
		api.RegisterWakeEndpoints()
	}
	if r.Attachments && s.Computers {
		api.RegisterAttachments()
	}
	if r.Files && s.Computers {
		api.RegisterFiles()
	}
	if r.Diagnostics {
		api.RegisterDiagnostics()
	}
	if r.Sessions {
		api.RegisterSessions()
	}
	if r.SelectComputer && s.Computers {
		api.RegisterComputerSelection()
	}
	if r.BotTokens {
		api.RegisterBotTokens()
	}
	if r.ACPTokens {
		api.RegisterACPTokens()
	}
	if r.BotAPI {
		api.RegisterBotAPI()
	}
	if r.ACP {
		api.RegisterACP()
	}
	if computersEnabled {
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
