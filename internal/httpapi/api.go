// Package httpapi serves the Owner and external Bot HTTP APIs. Command
// credentials and execution identity belong to the separate Agent Gateway.
package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	core "github.com/oines/astral-core"
	models "github.com/oines/astral-core/models"

	"github.com/oines/astral/internal/acp"
	"github.com/oines/astral/internal/auth"
	"github.com/oines/astral/internal/botaccess"
	"github.com/oines/astral/internal/channels"
	"github.com/oines/astral/internal/computers"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/gateway"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/httpcontract"
	"github.com/oines/astral/internal/modelbridge"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/search"
	"github.com/oines/astral/internal/serverupdate"
	"github.com/oines/astral/internal/storage"
	"github.com/oines/astral/internal/timezone"
)

type Config struct {
	Harness             *harness.Service
	ACP                 *acp.Service
	RequestOrigin       func(*http.Request) string
	Channels            *channels.Service
	Auth                *auth.Service
	PublicURL           string
	DataDirectory       string
	Version             string
	HostInfo            func(context.Context) domain.HostInfo
	UseLocal            func(context.Context, bool) (domain.OwnerComputerStatus, error)
	CreateContainer     func(context.Context, string, *bool) (domain.Provisioning, error)
	NetworkSettings     func(context.Context) NetworkSettings
	SaveNetworkSettings func(context.Context, NetworkPatch) (NetworkSettings, error)
	Updates             serverupdate.Controller
	Storage             *storage.Service
}
type API struct {
	workGraph     bool
	Config        Config
	Contract      *httpcontract.Contract
	mux           *http.ServeMux
	authMux       *http.ServeMux
	authRequests  publicAuthRequests
	shortCommands shortCommandStore
	handler       http.Handler
	botTokens     *botaccess.Service
	botMux        *http.ServeMux
	botHandler    http.Handler
	botCursorKey  [32]byte
}
type Preferences struct {
	domain.Meta
	domain.Preferences
}
type Bootstrap struct {
	SessionGroups []domain.SessionGroup        `json:"session_groups,omitempty"`
	WorkGraph     bool                         `json:"work_graph,omitempty"`
	Auth          auth.View                    `json:"auth"`
	Version       string                       `json:"version"`
	PublicURL     string                       `json:"public_url"`
	Network       NetworkSettings              `json:"network"`
	Host          domain.HostInfo              `json:"host"`
	Preferences   Preferences                  `json:"preferences"`
	Timezone      timezone.View                `json:"timezone"`
	Onboarding    harness.Onboarding           `json:"onboarding"`
	Agents        []domain.Agent               `json:"agents"`
	Sessions      []domain.Session             `json:"sessions"`
	Schedules     []domain.Schedule            `json:"schedules"`
	Computers     []domain.OwnerComputerStatus `json:"computers"`
	Models        []domain.ModelProfile        `json:"models"`
}
type ProviderInput struct {
	domain.Provider
	APIKey  *string            `json:"api_key,omitempty"`
	Headers *map[string]string `json:"headers,omitempty"`
}
type SearchInput struct {
	domain.SearchProvider
	APIKey      *string           `json:"api_key,omitempty"`
	Credentials map[string]string `json:"credentials,omitempty"`
}
type ConnectionInput struct {
	domain.Connection
	Token *string `json:"token,omitempty"`
}
type SessionInput struct {
	GroupID string `json:"group_id,omitempty"`
	AgentID string `json:"agent_id"`
	Title   string `json:"title"`
}
type BotSessionInput struct {
	AgentID string `json:"agent_id,omitempty"`
	Title   string `json:"title"`
}
type SessionPresentation struct {
	GroupID  *string `json:"group_id,omitempty"`
	Title    *string `json:"title,omitempty"`
	Pinned   *bool   `json:"pinned,omitempty"`
	Archived *bool   `json:"archived,omitempty"`
	Private  *bool   `json:"private,omitempty"`
}
type SelectModel struct {
	ProfileID string                 `json:"profile_id"`
	Reasoning *core.ReasoningOptions `json:"reasoning,omitempty"`
}
type AppliedModelPriority struct {
	Updated int `json:"updated"`
}
type SelectComputer struct {
	ComputerID string `json:"computer_id"`
	CWD        string `json:"cwd,omitempty"`
}
type Compact struct {
	Instructions string `json:"instructions,omitempty"`
}
type ClearInputs struct {
	Kind string `json:"kind" enum:"all,steer,follow_up"`
}
type MovePending struct {
	BeforeID string `json:"before_id"`
}
type Fork struct {
	ID      string `json:"id"`
	EntryID string `json:"entry_id"`
	Title   string `json:"title"`
}
type Approval struct {
	Decision core.ApprovalDecision `json:"decision"`
}
type EnrollmentInput struct {
	Container           bool   `json:"container"`
	Temporary           bool   `json:"temporary,omitempty"`
	SessionID           string `json:"session_id,omitempty"`
	TTLSeconds          int    `json:"ttl_seconds,omitempty"`
	ServerURL           string `json:"server_url,omitempty"`
	ComputerAPIDisabled *bool  `json:"computer_api_disabled,omitempty"`
}
type ContainerInput struct {
	ID                  string `json:"id"`
	ComputerAPIDisabled *bool  `json:"computer_api_disabled,omitempty"`
}
type ComputerUpdate struct {
	Revision            int64   `json:"revision"`
	Name                *string `json:"name,omitempty"`
	ComputerAPIDisabled *bool   `json:"computer_api_disabled,omitempty"`
}
type ConversationInput struct {
	ExternalID string `json:"external_id"`
	TopicID    string `json:"topic_id,omitempty"`
}
type BindingInput struct {
	ConversationID string `json:"conversation_id"`
	SessionID      string `json:"session_id,omitempty"`
}
type ProactiveInput struct {
	Revision int64 `json:"revision"`
	Enabled  bool  `json:"enabled"`
}
type ObservationContextInput struct {
	Revision int64 `json:"revision"`
	Enabled  *bool `json:"enabled"`
}
type SearchQuery = search.Request
type Usage struct {
	Agents   []domain.Agent        `json:"agents"`
	Sessions []domain.Session      `json:"sessions"`
	Profiles []domain.ModelProfile `json:"profiles"`
}
type ContextStats struct {
	EstimatedInput    int    `json:"estimated_input"`
	ContextWindow     int    `json:"context_window"`
	MaxInputTokens    int    `json:"max_input_tokens"`
	OutputReservation int    `json:"output_reservation"`
	HeadID            string `json:"head_id"`
}
type StorageInfo struct {
	Directory     string `json:"directory"`
	DatabaseBytes int64  `json:"database_bytes"`
	RolloutBytes  int64  `json:"rollout_bytes"`
	FileStorage   string `json:"file_storage"`
	MediaStorage  string `json:"media_storage"`
}
type ConnectionView struct {
	domain.Connection
	Status       channels.Status       `json:"status"`
	Capabilities channels.Capabilities `json:"capabilities"`
}

// New installs the complete standalone product, including account and deployment routes.
func New(config Config) *API {
	a := NewWorkspace(config)
	a.RegisterBots(true, true, true, true)
	a.RegisterModels()
	a.RegisterModelUsage()
	a.RegisterSearch()
	a.RegisterChannels()
	a.RegisterACP()
	a.RegisterBotAPI()
	a.RegisterSessions()
	if config.Harness == nil || config.Harness.WorkGraph != nil {
		a.RegisterWorkGraph()
	}
	a.RegisterBotTokens()
	a.RegisterACPTokens()
	if a.hasComputers() {
		a.RegisterComputerSelection()
		a.RegisterFiles()
		a.RegisterAttachments()
		route[ReferenceAttachmentInput, UploadedAttachment](a, "POST", "/sessions/{id}/attachments/reference", "referenceAttachment", "Files", a.referenceAttachment)
	}
	a.RegisterDiagnostics()
	a.RegisterSchedules()
	a.RegisterWakeEndpoints()
	a.RegisterOverview(true, true)
	a.RegisterPreferences()
	a.RegisterComputers()
	a.RegisterComputerEnrollment()
	a.RegisterComputerManagement()
	a.deploymentRoutes()
	a.authRoutes()
	a.handler = a.authenticate(a.mux)
	return a
}

// NewWorkspace starts with no routes. The caller installs the selected groups
// before serving requests and wraps the owner mux with its own authorization.
func NewWorkspace(config Config) *API {
	a := &API{Config: config, Contract: httpcontract.New(), mux: http.NewServeMux(), botMux: http.NewServeMux()}
	if config.Harness != nil {
		a.botTokens = botaccess.New(config.Harness.Store)
		rand.Read(a.botCursorKey[:])
	}

	a.handler = a.mux
	a.botHandler = http.NotFoundHandler()
	return a
}

// NewEmbedded uses the same route definitions. Disabled Bot protocols do
// not register a second copy of each shared handler.
func NewEmbedded(config Config, botAPI bool) *API {
	a := NewWorkspace(config)
	a.Contract = httpcontract.Deferred()
	if !botAPI {
		a.botMux = nil
	}
	return a
}

func (a *API) ensureACP() {
	if a.Config.ACP == nil && a.Config.Harness != nil {
		a.Config.ACP = acp.New(a.Config.Harness)
	}
}

func (a *API) RegisterBotAPI() {
	a.botResourceRoutes()
	a.botMux.HandleFunc("GET "+BotAPIPrefix+"/openapi.json", a.botOpenAPI)
	a.botHandler = a.authenticateBot(a.botMux)
}

func (a *API) RegisterSessions() {
	a.sessionRoutes()
	a.streamRoutes()
}

func (a *API) RegisterComputerSelection() {
	h := a.Config.Harness
	sessionRoute[SelectComputer, httpcontract.OK](a, "POST", "/sessions/{id}/computer", "selectComputer", "Sessions", func(r *http.Request, input SelectComputer) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.SelectComputer(r.Context(), r.PathValue("id"), input.ComputerID, input.CWD)
	})
}

func (a *API) SetOwnerAuthorization(authorize func(*http.Request) context.Context) {
	a.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var lifetime context.Context
		if authorize != nil {
			lifetime = authorize(r)
		}
		if lifetime == nil {
			httpcontract.JSON(w, 401, httpcontract.Error{Code: "unauthorized", Message: "Workspace authorization required."})
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
		if lifetime.Err() != nil {
			httpcontract.JSON(w, 401, httpcontract.Error{Code: "unauthorized", Message: "Workspace authorization expired."})
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		serveAuthorized(w, r.WithContext(ctx), a.mux)
	})
}

// Cancellation alone cannot unblock a socket read of an incomplete body or a
// stalled download. Wait for any deadline update before the writer is reused.
func serveAuthorized(w http.ResponseWriter, r *http.Request, next http.Handler) {
	controller := http.NewResponseController(w)
	hasBody := r.Body != nil && r.Body != http.NoBody
	done := make(chan struct{})
	stop := context.AfterFunc(r.Context(), func() {
		defer close(done)
		if hasBody {
			_ = controller.SetReadDeadline(time.Now())
		}
		// Give a responsive SSE stream time to finish its final chunk.
		_ = controller.SetWriteDeadline(time.Now().Add(time.Second))
	})
	defer func() {
		if !stop() {
			<-done
		}
	}()
	next.ServeHTTP(w, r)
}

func (a *API) hasComputers() bool { return a.Config.Harness == nil || a.Config.Harness.Hub != nil }

func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/acp" {
		a.ACPHandler().ServeHTTP(w, r)
		return
	}
	if IsBotAPIPath(r.URL.Path) {
		a.BotHandler().ServeHTTP(w, r)
		return
	}
	a.handler.ServeHTTP(w, r)
}
func route[Request, Response any](a *API, method, path, id, tag string, handler func(*http.Request, Request) (Response, error), query ...httpcontract.Parameter) {
	httpcontract.Register(a.Contract, a.mux, httpcontract.Operation{Method: method, Path: "/api/v1" + path, ID: id, Tag: tag, Auth: true, Query: query, CompressJSON: id == sessionTimelineOperation}, func(w http.ResponseWriter, r *http.Request, request Request) (Response, error) {
		if method != http.MethodGet && strings.HasPrefix(path, "/sessions/{id}") {
			if err := a.requireOwnerManagedSession(r); err != nil {
				if method != http.MethodDelete || path != "/sessions/{id}" || !domain.IsMissing(err) {
					var empty Response
					return empty, err
				}
			}
		}
		return handler(r, request)
	})
}

// Internal Sessions retain the complete Owner read surface, but all task
// control belongs to their direct parent through agent_control.
func (a *API) requireOwnerManagedSession(r *http.Request) error {
	var session domain.Session
	if err := a.Config.Harness.Store.Get(r.Context(), "sessions", r.PathValue("id"), &session); err != nil {
		return err
	}
	if session.SubagentParentID != "" {
		return domain.Forbidden("Subagent Sessions are managed by their direct parent")
	}
	return nil
}
func readAll[T any](ctx context.Context, store *persistence.Store, kind string) ([]T, error) {
	records, err := store.List(ctx, kind)
	if err != nil {
		return nil, err
	}
	result := make([]T, 0, len(records))
	for _, record := range records {
		var value T
		if err = json.Unmarshal(record.Data, &value); err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, nil
}
func (a *API) preferences(ctx context.Context) (Preferences, error) {
	p := Preferences{Meta: domain.Meta{ID: "owner"}, Preferences: domain.Preferences{Theme: "system", Language: "en", KeepRunning: true, RunningInput: "follow_up"}}
	err := a.Config.Harness.Store.Get(ctx, "preferences", "owner", &p)
	if domain.IsMissing(err) {
		err = nil
	}
	return p, err
}
func (a *API) computers(ctx context.Context) ([]domain.OwnerComputerStatus, error) {
	if !a.hasComputers() {
		return []domain.OwnerComputerStatus{}, nil
	}
	records, err := readAll[domain.Computer](ctx, a.Config.Harness.Store, "computers")
	if err != nil {
		return nil, err
	}
	result := make([]domain.OwnerComputerStatus, 0, len(records))
	for _, c := range records {
		result = append(result, a.Config.Harness.Hub.OwnerStatus(c))
	}
	return result, nil
}

func (a *API) RegisterOverview(includeSchedules, includeComputers bool) {
	h := a.Config.Harness
	route[httpcontract.Empty, Bootstrap](a, "GET", "/bootstrap", "bootstrap", "System", func(r *http.Request, _ httpcontract.Empty) (Bootstrap, error) {
		v := Bootstrap{WorkGraph: a.workGraph, Version: a.Config.Version, PublicURL: a.publicURL()}
		if a.Config.Auth != nil {
			v.Auth, _ = a.Config.Auth.View(r.Context(), auth.IdentityFromContext(r.Context()))
		}
		if a.Config.NetworkSettings != nil {
			v.Network = a.Config.NetworkSettings(r.Context())
		}
		if a.Config.HostInfo != nil {
			// Docker availability is optional during page startup. An explicit
			// /computers/host check keeps the longer cold-start probe budget.
			probeCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			v.Host = a.Config.HostInfo(probeCtx)
			cancel()
		}
		var err error
		if v.Onboarding, err = h.Onboarding(r.Context()); err != nil {
			return v, err
		}
		if v.Preferences, err = a.preferences(r.Context()); err != nil {
			return v, err
		}
		if v.Timezone, err = h.Timezone.View(r.Context()); err != nil {
			return v, err
		}
		if v.Agents, err = readAll[domain.Agent](r.Context(), h.Store, "agents"); err != nil {
			return v, err
		}
		if v.SessionGroups, err = readAll[domain.SessionGroup](r.Context(), h.Store, "session_groups"); err != nil {
			return v, err
		}
		compact := r.URL.Query().Get("compact") == "true"
		v.Sessions = []domain.Session{}
		if !compact {
			if v.Sessions, err = readAll[domain.Session](r.Context(), h.Store, "sessions"); err != nil {
				return v, err
			}
			visibleSessions := v.Sessions[:0]
			for _, session := range v.Sessions {
				if session.Deletion == nil {
					visibleSessions = append(visibleSessions, session)
				}
			}
			v.Sessions = visibleSessions
		}
		v.Schedules = []domain.Schedule{}
		if includeSchedules && h.Schedules != nil {
			if v.Schedules, err = h.Schedules.List(r.Context(), ""); err != nil {
				return v, err
			}
		}
		v.Computers = []domain.OwnerComputerStatus{}
		if includeComputers && !compact {
			if v.Computers, err = a.computers(r.Context()); err != nil {
				return v, err
			}
		}
		v.Models, err = h.Models.ListProfiles(r.Context())
		if err != nil {
			return v, err
		}
		return v, err
	}, httpcontract.Parameter{Name: "compact", Type: "boolean", Description: "Return empty session and computer directories when the client loads them separately."})
	route[httpcontract.Empty, Usage](a, "GET", "/resources/{kind}/{id}/usage", "resourceUsage", "System", func(r *http.Request, _ httpcontract.Empty) (Usage, error) {
		return a.usage(r.Context(), r.PathValue("kind"), r.PathValue("id"))
	})
}

func (a *API) RegisterPreferences() {
	h := a.Config.Harness
	route[httpcontract.Empty, Preferences](a, "GET", "/preferences", "getPreferences", "System", func(r *http.Request, _ httpcontract.Empty) (Preferences, error) { return a.preferences(r.Context()) })
	route[Preferences, Preferences](a, "PUT", "/preferences", "savePreferences", "System", func(r *http.Request, p Preferences) (Preferences, error) {
		if p.Theme != "system" && p.Theme != "light" && p.Theme != "dark" {
			return p, domain.Invalid("unknown appearance theme")
		}
		if p.Language != "en" && p.Language != "zh" {
			return p, domain.Invalid("supported languages are English and Chinese")
		}
		if p.RunningInput != "follow_up" && p.RunningInput != "steer" {
			return p, domain.Invalid("unknown running input preference")
		}
		if err := timezone.Validate(p.Timezone); err != nil {
			return p, err
		}
		p.ID = "owner"
		err := h.Store.Save(r.Context(), "preferences", &p.Meta, &p)
		return p, err
	})
}

func (a *API) RegisterComputers() {
	directoryRoute(a, "/computers", "listComputers", "Computers", func() uint64 { return a.Config.Harness.Hub.StatusRevision() }, a.computers, "computers")
}

func (a *API) RegisterComputerManagement() {
	h := a.Config.Harness
	a.registerComputerMaintenance()
	route[ComputerUpdate, domain.OwnerComputerStatus](a, "PATCH", "/computers/{id}", "updateComputer", "Computers", func(r *http.Request, input ComputerUpdate) (domain.OwnerComputerStatus, error) {
		c, err := h.Hub.UpdateComputer(r.Context(), r.PathValue("id"), input.Revision, input.Name, input.ComputerAPIDisabled)
		return h.Hub.OwnerStatus(c), err
	})
	route[httpcontract.Empty, httpcontract.OK](a, "POST", "/computers/{id}/revoke", "revokeComputer", "Computers", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.Hub.Revoke(r.Context(), r.PathValue("id"))
	})
	route[httpcontract.Empty, httpcontract.OK](a, "POST", "/computers/{id}/disconnect", "disconnectTemporaryComputer", "Computers", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.DisconnectTemporaryComputer(r.Context(), r.PathValue("id"))
	})
	route[httpcontract.Empty, httpcontract.OK](a, "DELETE", "/computers/{id}", "deleteComputer", "Computers", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.DeleteComputer(r.Context(), r.PathValue("id"), revision(r))
	}, httpcontract.Parameter{Name: "revision", Type: "integer", Required: true})
}

func (a *API) RegisterComputerEnrollment() {
	h := a.Config.Harness
	route[EnrollmentInput, computers.EnrollmentResult](a, "POST", "/computers/enrollments", "enrollComputer", "Computers", func(r *http.Request, input EnrollmentInput) (computers.EnrollmentResult, error) {
		server := input.ServerURL
		if server == "" {
			server = a.publicURL()
		}
		if input.Temporary {
			if input.Container {
				return computers.EnrollmentResult{}, domain.Invalid("temporary Computers cannot use container mode")
			}
			if input.SessionID == "" {
				return computers.EnrollmentResult{}, domain.Invalid("session_id is required for temporary Computers")
			}
			var session domain.Session
			if err := h.Store.Get(r.Context(), "sessions", input.SessionID, &session); err != nil {
				return computers.EnrollmentResult{}, err
			}
			if session.Deletion != nil {
				return computers.EnrollmentResult{}, domain.Missing("Session", input.SessionID)
			}
			if session.Archived {
				return computers.EnrollmentResult{}, domain.Conflict("restore this Session before attaching a temporary Computer")
			}
			if session.SubagentParentID != "" {
				return computers.EnrollmentResult{}, domain.Forbidden("attach temporary Computers from the root Session")
			}
			var ttl time.Duration
			if input.TTLSeconds > 0 {
				ttl = time.Duration(input.TTLSeconds) * time.Second
			}
			return h.Hub.Enroll(r.Context(), server, computers.EnrollmentOptions{
				Temporary:           true,
				OwnerSessionID:      session.ID,
				OwnerAgentID:        session.AgentID,
				TTL:                 ttl,
				ComputerAPIDisabled: true,
			})
		}
		disabled := input.ComputerAPIDisabled == nil || *input.ComputerAPIDisabled
		return h.Hub.Enroll(r.Context(), server, computers.EnrollmentOptions{Container: input.Container, ComputerAPIDisabled: disabled})
	})
	route[httpcontract.Empty, EnrollmentStatus](a, "GET", "/computers/enrollments/{id}", "getEnrollment", "Computers", func(r *http.Request, _ httpcontract.Empty) (EnrollmentStatus, error) {
		e, err := h.Hub.EnrollmentStatus(r.Context(), r.PathValue("id"))
		if err != nil {
			return EnrollmentStatus{}, err
		}
		return EnrollmentStatus{Enrollment: e, ShortCommandState: a.shortCommands.state(e.ID)}, nil
	})
}

func (a *API) deploymentRoutes() {
	h := a.Config.Harness
	a.storageRoutes()
	a.storageConversationRoutes()
	a.networkRoutes()
	a.updateRoutes()
	route[harness.OnboardingInput, domain.Agent](a, "POST", "/onboarding/complete", "completeOnboarding", "System", func(r *http.Request, input harness.OnboardingInput) (domain.Agent, error) {
		return h.CompleteOnboarding(r.Context(), input)
	})
	route[httpcontract.Empty, StorageInfo](a, "GET", "/storage", "storageInfo", "System", func(r *http.Request, _ httpcontract.Empty) (StorageInfo, error) {
		value := StorageInfo{Directory: a.Config.DataDirectory, FileStorage: "Work files and original attachments stay on their source Computers.", MediaStorage: "Core rollout retains the actual model image payload independently of original attachments."}
		for _, name := range []string{"astral.db", "astral.db-wal", "astral.db-shm"} {
			if info, err := os.Stat(filepath.Join(a.Config.DataDirectory, name)); err == nil {
				value.DatabaseBytes += info.Size()
			}
		}
		for _, name := range []string{"core.db", "core.db-wal", "core.db-shm"} {
			if info, err := os.Stat(filepath.Join(a.Config.DataDirectory, name)); err == nil {
				value.RolloutBytes += info.Size()
			}
		}
		return value, nil
	})
	route[ShortCommandInput, ShortCommand](a, "POST", "/computers/enrollments/{id}/short-command", "createEnrollmentShortCommand", "Computers", a.createEnrollmentShortCommand)
	route[httpcontract.Empty, domain.OwnerComputerStatus](a, "POST", "/computers/local", "useLocalComputer", "Computers", func(r *http.Request, _ httpcontract.Empty) (domain.OwnerComputerStatus, error) {
		if a.Config.UseLocal == nil {
			return domain.OwnerComputerStatus{}, domain.Offline("this Server cannot manage a local Daemon")
		}
		disabled := r.URL.Query().Get("computer_api_disabled")
		if disabled != "" && disabled != "true" && disabled != "false" {
			return domain.OwnerComputerStatus{}, domain.Invalid("computer_api_disabled must be a boolean")
		}
		return a.Config.UseLocal(r.Context(), disabled == "true")
	}, httpcontract.Parameter{Name: "computer_api_disabled", Type: "boolean", Description: "Disable Astral API calls and event delivery from the new local Computer."})
	route[ContainerInput, domain.Provisioning](a, "POST", "/computers/containers", "createLocalContainer", "Computers", func(r *http.Request, input ContainerInput) (domain.Provisioning, error) {
		if input.ID == "" {
			return domain.Provisioning{}, domain.Invalid("a stable provisioning request ID is required")
		}
		if a.Config.CreateContainer == nil {
			return domain.Provisioning{}, domain.Offline("this Server cannot manage local containers")
		}
		return a.Config.CreateContainer(r.Context(), input.ID, input.ComputerAPIDisabled)
	})
	route[httpcontract.Empty, domain.Provisioning](a, "GET", "/computers/operations/{id}", "getComputerOperation", "Computers", func(r *http.Request, _ httpcontract.Empty) (domain.Provisioning, error) {
		var value domain.Provisioning
		err := h.Store.Get(r.Context(), "provisioning", r.PathValue("id"), &value)
		return value, err
	})
	route[httpcontract.Empty, domain.HostInfo](a, "GET", "/computers/host", "computerHost", "Computers", func(r *http.Request, _ httpcontract.Empty) (domain.HostInfo, error) {
		if a.Config.HostInfo == nil {
			return domain.HostInfo{}, nil
		}
		return a.Config.HostInfo(r.Context()), nil
	})
}
func (a *API) usage(ctx context.Context, kind, id string) (Usage, error) {
	store := a.Config.Harness.Store
	value := Usage{Agents: []domain.Agent{}, Sessions: []domain.Session{}, Profiles: []domain.ModelProfile{}}
	agents, err := readAll[domain.Agent](ctx, store, "agents")
	if err != nil {
		return value, err
	}
	profiles, err := readAll[domain.ModelProfile](ctx, store, "models")
	if err != nil {
		return value, err
	}
	modelIDs := map[string]bool{id: true}
	for _, p := range profiles {
		if kind == "providers" && p.ProviderID == id {
			value.Profiles = append(value.Profiles, p)
			modelIDs[p.ID] = true
		}
	}
	for _, agent := range agents {
		used := kind == "search" && agent.SearchProviderID == id
		if kind == "models" || kind == "providers" {
			used = modelIDs[agent.DefaultModelID] || modelIDs[agent.ProbeModelID]
			for _, selection := range harness.AgentModelPriority(agent) {
				used = used || modelIDs[selection.ID]
			}
		}
		if kind == "computers" {
			for _, computer := range agent.AllowedComputers {
				if computer == id {
					used = true
				}
			}
		}
		if used {
			value.Agents = append(value.Agents, agent)
		}
	}
	all, err := readAll[domain.Session](ctx, store, "sessions")
	if err != nil {
		return value, err
	}
	for _, session := range all {
		usesModel := false
		if kind == "models" || kind == "providers" {
			selected, _ := a.Config.Harness.ModelSelection(ctx, session.ID)
			preferred, _ := a.Config.Harness.PreferredModelSelection(ctx, session.ID)
			usesModel = modelIDs[selected.ID] || modelIDs[preferred.ID]
		}
		if usesModel || kind == "computers" && session.ComputerID == id || kind == "agents" && session.AgentID == id {
			value.Sessions = append(value.Sessions, session)
		}
	}
	return value, nil
}

func (a *API) RegisterBots(list, create, update, remove bool) {
	h := a.Config.Harness
	if list {
		route[httpcontract.Empty, []domain.Agent](a, "GET", "/agents", "listAgents", "Agents", func(r *http.Request, _ httpcontract.Empty) ([]domain.Agent, error) {
			return readAll[domain.Agent](r.Context(), h.Store, "agents")
		})
	}
	if create || update {
		route[domain.Agent, domain.Agent](a, "POST", "/agents", "saveAgent", "Agents", func(r *http.Request, input domain.Agent) (domain.Agent, error) {
			save := h.SaveAgent
			if !create {
				save = h.UpdateAgent
			} else if !update {
				save = h.CreateAgent
			}
			err := save(r.Context(), &input)
			return input, err
		})
	}
	if update {
		route[httpcontract.Empty, AppliedModelPriority](a, "POST", "/agents/{id}/apply-model-priority", "applyAgentModelPriority", "Agents", func(r *http.Request, _ httpcontract.Empty) (AppliedModelPriority, error) {
			updated, err := h.ApplyAgentModelPriority(r.Context(), r.PathValue("id"))
			return AppliedModelPriority{Updated: updated}, err
		})
	}
	if remove {
		route[httpcontract.Empty, httpcontract.OK](a, "DELETE", "/agents/{id}", "deleteAgent", "Agents", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
			return httpcontract.OK{OK: true}, h.DeleteAgent(r.Context(), r.PathValue("id"), revision(r))
		}, httpcontract.Parameter{Name: "revision", Type: "integer", Required: true})
	}
}

func (a *API) RegisterModels() {
	h := a.Config.Harness

	a.registerProviderQuota()
	route[httpcontract.Empty, []domain.Provider](a, "GET", "/providers", "listProviders", "Models", func(r *http.Request, _ httpcontract.Empty) ([]domain.Provider, error) {
		return readAll[domain.Provider](r.Context(), h.Store, "providers")
	})
	route[httpcontract.Empty, modelbridge.Authorization](a, "POST", "/providers/{id}/authorize", "authorizeProvider", "Models", func(r *http.Request, _ httpcontract.Empty) (modelbridge.Authorization, error) {
		return h.Models.StartAuthorization(r.Context(), r.PathValue("id"))
	})
	route[httpcontract.Empty, modelbridge.Authorization](a, "GET", "/provider-authorizations/{id}", "providerAuthorization", "Models", func(r *http.Request, _ httpcontract.Empty) (modelbridge.Authorization, error) {
		return h.Models.PollAuthorization(r.Context(), r.PathValue("id"))
	})
	route[httpcontract.Empty, []modelbridge.ProviderPreset](a, "GET", "/provider-presets", "listProviderPresets", "Models", func(_ *http.Request, _ httpcontract.Empty) ([]modelbridge.ProviderPreset, error) {
		return modelbridge.ProviderPresets(), nil
	})
	route[httpcontract.Empty, []models.ReasoningFormat](a, "GET", "/reasoning-formats", "reasoningFormats", "Models", func(r *http.Request, _ httpcontract.Empty) ([]models.ReasoningFormat, error) {
		return models.ReasoningFormats(r.URL.Query().Get("protocol")), nil
	}, httpcontract.Parameter{Name: "protocol", Type: "string"})
	route[httpcontract.Empty, []modelbridge.Discovery](a, "GET", "/provider-presets/{id}/models", "presetModels", "Models", func(r *http.Request, _ httpcontract.Empty) ([]modelbridge.Discovery, error) {
		return h.Models.PresetCatalog(r.Context(), r.PathValue("id"))
	})
	route[httpcontract.Empty, modelbridge.RefreshResult](a, "POST", "/providers/{id}/refresh", "refreshProviderModels", "Models", func(r *http.Request, _ httpcontract.Empty) (modelbridge.RefreshResult, error) {
		return h.Models.RefreshProvider(r.Context(), r.PathValue("id"))
	})
	route[ProviderInput, domain.Provider](a, "POST", "/providers", "saveProvider", "Models", func(r *http.Request, input ProviderInput) (domain.Provider, error) {
		err := h.Models.SaveProvider(r.Context(), &input.Provider, input.APIKey, input.Headers)
		return input.Provider, err
	})
	route[httpcontract.Empty, []modelbridge.Discovery](a, "GET", "/providers/{id}/catalog", "modelCatalog", "Models", func(r *http.Request, _ httpcontract.Empty) ([]modelbridge.Discovery, error) {
		return h.Models.Catalog(r.Context(), r.PathValue("id"))
	})
	route[httpcontract.Empty, modelbridge.Discovery](a, "GET", "/providers/{id}/model-recommendation", "modelRecommendation", "Models", func(r *http.Request, _ httpcontract.Empty) (modelbridge.Discovery, error) {
		return h.Models.ModelRecommendation(r.Context(), r.PathValue("id"), r.URL.Query().Get("model_id"))
	}, httpcontract.Parameter{Name: "model_id", Type: "string", Required: true})
	route[httpcontract.Empty, []domain.ModelProfile](a, "GET", "/models", "listModels", "Models", func(r *http.Request, _ httpcontract.Empty) ([]domain.ModelProfile, error) {
		return h.Models.ListProfiles(r.Context())
	})
	route[domain.ModelProfile, domain.ModelProfile](a, "POST", "/models/describe", "describeModel", "Models", func(r *http.Request, input domain.ModelProfile) (domain.ModelProfile, error) {
		return h.Models.PreviewProfile(r.Context(), input), nil
	})
	route[domain.ModelProfile, domain.ModelProfile](a, "POST", "/models", "saveModel", "Models", func(r *http.Request, input domain.ModelProfile) (domain.ModelProfile, error) {
		err := h.Models.SaveProfile(r.Context(), &input)
		if err != nil {
			return input, err
		}
		return h.Models.DescribeProfile(r.Context(), input), nil
	})
	route[httpcontract.Empty, domain.ModelVerification](a, "POST", "/models/{id}/verify", "verifyModel", "Models", func(r *http.Request, _ httpcontract.Empty) (domain.ModelVerification, error) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		return h.Models.Verify(ctx, r.PathValue("id"))
	})
	route[httpcontract.Empty, httpcontract.OK](a, "DELETE", "/providers/{id}", "deleteProvider", "Models", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.Models.DeleteProvider(r.Context(), r.PathValue("id"), revision(r))
	}, httpcontract.Parameter{Name: "revision", Type: "integer", Required: true})
	route[httpcontract.Empty, httpcontract.OK](a, "DELETE", "/models/{id}", "deleteModel", "Models", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.Models.DeleteProfile(r.Context(), r.PathValue("id"), revision(r))
	}, httpcontract.Parameter{Name: "revision", Type: "integer", Required: true})
}

func (a *API) RegisterSearch() {
	h := a.Config.Harness
	route[httpcontract.Empty, []search.Adapter](a, "GET", "/search-adapters", "listSearchAdapters", "Search", func(_ *http.Request, _ httpcontract.Empty) ([]search.Adapter, error) {
		return search.Adapters(), nil
	})
	route[httpcontract.Empty, []domain.SearchProvider](a, "GET", "/search-providers", "listSearchProviders", "Search", func(r *http.Request, _ httpcontract.Empty) ([]domain.SearchProvider, error) {
		return readAll[domain.SearchProvider](r.Context(), h.Store, "search")
	})
	route[SearchInput, domain.SearchProvider](a, "POST", "/search-providers", "saveSearchProvider", "Search", func(r *http.Request, input SearchInput) (domain.SearchProvider, error) {
		if input.APIKey != nil {
			if input.Credentials == nil {
				input.Credentials = map[string]string{}
			}
			if value, ok := input.Credentials["api_key"]; ok && value != *input.APIKey {
				return domain.SearchProvider{}, domain.Invalid("conflicting api_key credentials")
			}
			input.Credentials["api_key"] = *input.APIKey
		}
		err := h.Search.Save(r.Context(), &input.SearchProvider, input.Credentials)
		return input.SearchProvider, err
	})
	route[SearchQuery, search.Response](a, "POST", "/search-providers/{id}/test", "testSearchProvider", "Search", func(r *http.Request, input SearchQuery) (search.Response, error) {
		return h.Search.Query(r.Context(), r.PathValue("id"), input)
	})
	route[httpcontract.Empty, httpcontract.OK](a, "DELETE", "/search-providers/{id}", "deleteSearchProvider", "Resources", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.DeleteSearchProvider(r.Context(), r.PathValue("id"), revision(r))
	}, httpcontract.Parameter{Name: "revision", Type: "integer", Required: true})
}

func (a *API) RegisterChannels() {
	a.registerSessionChats()
	a.registerChatAvatar()
	h, c := a.Config.Harness, a.Config.Channels
	route[channels.WeixinLoginInput, channels.WeixinLoginView](a, "POST", "/agents/{id}/weixin/login", "startWeixinLogin", "Channels", func(r *http.Request, input channels.WeixinLoginInput) (channels.WeixinLoginView, error) {
		return c.StartWeixinLogin(r.Context(), r.PathValue("id"), input)
	})
	route[channels.WeixinLoginPoll, channels.WeixinLoginView](a, "POST", "/weixin/logins/{id}/poll", "pollWeixinLogin", "Channels", func(r *http.Request, input channels.WeixinLoginPoll) (channels.WeixinLoginView, error) {
		return c.PollWeixinLogin(r.Context(), r.PathValue("id"), input)
	})
	route[httpcontract.Empty, []ConnectionView](a, "GET", "/connections", "listConnections", "Channels", func(r *http.Request, _ httpcontract.Empty) ([]ConnectionView, error) {
		all, err := readAll[domain.Connection](r.Context(), h.Store, "connections")
		if err != nil {
			return nil, err
		}
		result := []ConnectionView{}
		for _, item := range all {
			caps, _ := c.Capabilities(r.Context(), item.ID)
			result = append(result, ConnectionView{Connection: item, Status: c.Status(item.ID), Capabilities: caps})
		}
		return result, nil
	})
	route[ConnectionInput, domain.Connection](a, "POST", "/connections", "saveConnection", "Channels", func(r *http.Request, input ConnectionInput) (domain.Connection, error) {
		err := c.SaveConnection(r.Context(), &input.Connection, input.Token)
		return input.Connection, err
	})
	route[httpcontract.Empty, httpcontract.OK](a, "DELETE", "/connections/{id}", "deleteConnection", "Channels", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, c.DeleteConnection(r.Context(), r.PathValue("id"), revision(r))
	}, httpcontract.Parameter{Name: "revision", Type: "integer", Required: true})
	route[ConversationInput, domain.Conversation](a, "POST", "/connections/{id}/conversations", "resolveConversation", "Channels", func(r *http.Request, input ConversationInput) (domain.Conversation, error) {
		return c.ResolveConversation(r.Context(), r.PathValue("id"), input.ExternalID, input.TopicID)
	})
	route[httpcontract.Empty, []domain.Conversation](a, "GET", "/conversations", "listConversations", "Channels", func(r *http.Request, _ httpcontract.Empty) ([]domain.Conversation, error) {
		return readAll[domain.Conversation](r.Context(), h.Store, "conversations")
	})
	route[httpcontract.Empty, []domain.ConversationBinding](a, "GET", "/bindings", "listBindings", "Channels", func(r *http.Request, _ httpcontract.Empty) ([]domain.ConversationBinding, error) {
		return readAll[domain.ConversationBinding](r.Context(), h.Store, "bindings")
	})
	route[BindingInput, domain.ConversationBinding](a, "POST", "/bindings", "bindConversation", "Channels", func(r *http.Request, input BindingInput) (domain.ConversationBinding, error) {
		return c.Bind(r.Context(), input.ConversationID, input.SessionID)
	})
	route[ProactiveInput, domain.Conversation](a, "PATCH", "/conversations/{id}/proactive", "setConversationProactive", "Channels", func(r *http.Request, input ProactiveInput) (domain.Conversation, error) {
		return c.SetProactive(r.Context(), r.PathValue("id"), input.Revision, input.Enabled)
	})
	route[ObservationContextInput, domain.Conversation](a, "PATCH", "/conversations/{id}/observation-context", "setConversationObservationContext", "Channels", func(r *http.Request, input ObservationContextInput) (domain.Conversation, error) {
		if input.Enabled == nil {
			return domain.Conversation{}, domain.Invalid("enabled is required")
		}
		return c.SetObservationContext(r.Context(), r.PathValue("id"), input.Revision, *input.Enabled)
	})
	route[httpcontract.Empty, httpcontract.OK](a, "DELETE", "/bindings/{id}", "unbindConversation", "Channels", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, c.Unbind(r.Context(), r.PathValue("id"), revision(r))
	}, httpcontract.Parameter{Name: "revision", Type: "integer", Required: true})
	route[httpcontract.Empty, gateway.MessagePage](a, "GET", "/conversations/{id}/messages", "conversationMessages", "Channels", func(r *http.Request, _ httpcontract.Empty) (gateway.MessagePage, error) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		all, err := h.Store.Observations(r.Context(), r.PathValue("id"), after, limit(r, 100))
		next := after
		if len(all) > 0 {
			next = all[len(all)-1].Sequence
		}
		items := make([]gateway.StoredMessageObservationView, 0, len(all))
		for _, item := range all {
			items = append(items, gateway.StoredMessageObservationView{Sequence: item.Sequence, Observation: gateway.MessageObservation(item.Observation)})
		}
		return gateway.MessagePage{Items: items, NextSequence: next}, err
	}, httpcontract.Parameter{Name: "after", Type: "integer"}, httpcontract.Parameter{Name: "limit", Type: "integer"})
	route[httpcontract.Empty, channels.DeliveryView](a, "GET", "/observations/{id}/delivery", "observationDelivery", "Channels", func(r *http.Request, _ httpcontract.Empty) (channels.DeliveryView, error) {
		return c.Delivery(r.Context(), r.PathValue("id"))
	})
	route[httpcontract.Empty, []domain.Outbox](a, "GET", "/outbox", "listOutbox", "Channels", func(r *http.Request, _ httpcontract.Empty) ([]domain.Outbox, error) {
		all, err := readAll[domain.Outbox](r.Context(), h.Store, "outbox")
		if err != nil {
			return nil, err
		}
		result := []domain.Outbox{}
		for _, value := range all {
			if id := r.URL.Query().Get("session_id"); id != "" && value.SessionID != id {
				continue
			}
			result = append(result, value)
		}
		return result, nil
	}, httpcontract.Parameter{Name: "session_id"})
}
func (a *API) sessionRoutes() {
	a.registerSessionGroups()
	h := a.Config.Harness
	directoryRoute(a, "/sessions", "listSessions", "Sessions", func() uint64 { return h.DirectoryRevision() }, func(ctx context.Context) ([]harness.SessionSummary, error) { return h.Summaries(ctx) }, "sessions", "agents", "models", "providers", "im_inbox_pause", "bindings")
	botRoute[httpcontract.Empty, []harness.SessionSummary](a, "GET", "/sessions", "listSessions", "Sessions", func(r *http.Request, _ httpcontract.Empty) ([]harness.SessionSummary, error) {
		return h.BotSummaries(r.Context(), botID(r), "")
	})
	create := func(r *http.Request, agentID, title, groupID string) (harness.View, error) {
		record, err := h.CreateGroupedSession(r.Context(), agentID, title, groupID)
		if err != nil {
			return harness.View{}, err
		}
		return h.View(r.Context(), record.ID)
	}
	route[SessionInput, harness.View](a, "POST", "/sessions", "createSession", "Sessions", func(r *http.Request, input SessionInput) (harness.View, error) {
		return create(r, input.AgentID, input.Title, input.GroupID)
	})
	botRoute[BotSessionInput, harness.View](a, "POST", "/sessions", "createSession", "Sessions", func(r *http.Request, input BotSessionInput) (harness.View, error) {
		bot := botID(r)
		if input.AgentID != "" && input.AgentID != bot {
			return harness.View{}, domain.Forbidden("Session must belong to this Bot")
		}
		return create(r, bot, input.Title, "")
	})
	sessionRoute[httpcontract.Empty, harness.View](a, "GET", "/sessions/{id}", "getSession", "Sessions", func(r *http.Request, _ httpcontract.Empty) (harness.View, error) {
		return h.View(r.Context(), r.PathValue("id"))
	})
	sessionRoute[SessionPresentation, httpcontract.OK](a, "PATCH", "/sessions/{id}", "updateSession", "Sessions", func(r *http.Request, input SessionPresentation) (httpcontract.OK, error) {
		if input.GroupID != nil {
			if botID(r) != "" {
				return httpcontract.OK{}, domain.Forbidden("Only the Owner can organize sessions")
			}
			if input.Private != nil || input.Title != nil || input.Archived != nil {
				return httpcontract.OK{}, domain.Invalid("Organize the session separately from other settings")
			}
			return httpcontract.OK{OK: true}, h.OrganizeSession(r.Context(), r.PathValue("id"), *input.GroupID, input.Pinned)
		}
		if botID(r) != "" && input.Private != nil {
			return httpcontract.OK{}, domain.Forbidden("Session visibility is managed by the Owner")
		}
		return httpcontract.OK{OK: true}, h.SaveSessionPresentation(r.Context(), r.PathValue("id"), input.Title, input.Pinned, input.Archived, input.Private)
	})
	route[httpcontract.Empty, httpcontract.OK](a, "DELETE", "/sessions/{id}", "deleteSession", "Sessions", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.DeleteSession(r.Context(), r.PathValue("id"), revision(r))
	}, httpcontract.Parameter{Name: "revision", Type: "integer", Required: true})
	sessionRoute[harness.InputRequest, harness.InputReceipt](a, "POST", "/sessions/{id}/inputs", "submitInput", "Sessions", func(r *http.Request, input harness.InputRequest) (harness.InputReceipt, error) {
		if len(input.WorkRefs) > 0 && botID(r) != "" {
			return harness.InputReceipt{}, domain.Forbidden("Work references require an Owner session")
		}
		return h.Submit(r.Context(), r.PathValue("id"), input)
	})
	sessionRoute[httpcontract.Empty, harness.InputReceipt](a, "GET", "/sessions/{id}/inputs/{input}", "inputReceipt", "Sessions", func(r *http.Request, _ httpcontract.Empty) (harness.InputReceipt, error) {
		return h.Receipt(r.Context(), r.PathValue("id"), r.PathValue("input"))
	})
	sessionRoute[httpcontract.Empty, httpcontract.OK](a, "POST", "/sessions/{id}/stop", "stopSession", "Sessions", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.Stop(r.Context(), r.PathValue("id"))
	})
	sessionRoute[httpcontract.Empty, httpcontract.OK](a, "POST", "/sessions/{id}/continue", "continueSession", "Sessions", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.Continue(r.Context(), r.PathValue("id"))
	})
	sessionRoute[Compact, httpcontract.OK](a, "POST", "/sessions/{id}/compact", "compactSession", "Sessions", func(r *http.Request, input Compact) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.Compact(r.Context(), r.PathValue("id"), input.Instructions)
	})
	sessionRoute[SelectModel, httpcontract.OK](a, "POST", "/sessions/{id}/model", "selectModel", "Sessions", func(r *http.Request, input SelectModel) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.SelectModel(r.Context(), r.PathValue("id"), input.ProfileID, input.Reasoning)
	})
	sessionRoute[ClearInputs, httpcontract.OK](a, "POST", "/sessions/{id}/pending/clear", "clearPending", "Sessions", func(r *http.Request, input ClearInputs) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.ClearPending(r.Context(), r.PathValue("id"), input.Kind)
	})
	sessionRoute[harness.PendingEdit, httpcontract.OK](a, "PATCH", "/sessions/{id}/pending/{input}", "updatePending", "Sessions", func(r *http.Request, input harness.PendingEdit) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.UpdatePending(r.Context(), r.PathValue("id"), r.PathValue("input"), input)
	})
	sessionRoute[httpcontract.Empty, httpcontract.OK](a, "DELETE", "/sessions/{id}/pending/{input}", "removePending", "Sessions", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.RemovePending(r.Context(), r.PathValue("id"), r.PathValue("input"))
	})
	sessionRoute[MovePending, httpcontract.OK](a, "POST", "/sessions/{id}/pending/{input}/move", "movePending", "Sessions", func(r *http.Request, input MovePending) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.MovePending(r.Context(), r.PathValue("id"), r.PathValue("input"), input.BeforeID)
	})
	sessionRoute[Fork, domain.Session](a, "POST", "/sessions/{id}/fork", "forkSession", "Sessions", func(r *http.Request, input Fork) (domain.Session, error) {
		if botID(r) != "" && input.EntryID != "" {
			if _, err := a.readSessionEntry(r, input.EntryID); err != nil {
				return domain.Session{}, err
			}
		}
		return h.Fork(r.Context(), r.PathValue("id"), input.EntryID, input.Title, input.ID)
	})
	sessionRoute[Approval, httpcontract.OK](a, "POST", "/sessions/{id}/approvals/{approval}", "decideApproval", "Sessions", func(r *http.Request, input Approval) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.DecideApproval(r.Context(), r.PathValue("id"), r.PathValue("approval"), input.Decision)
	})
	sessionRoute[httpcontract.Empty, ContextStats](a, "GET", "/sessions/{id}/context", "sessionContext", "Sessions", func(r *http.Request, _ httpcontract.Empty) (ContextStats, error) {
		session, release, err := h.Core(r.Context(), r.PathValue("id"))
		if err != nil {
			return ContextStats{}, err
		}
		defer release()
		status, err := h.View(r.Context(), r.PathValue("id"))
		if err != nil {
			return ContextStats{}, err
		}
		// During a Run, report the actual frozen request. A model selection for
		// the next Attempt must not change the context ring of the current one.
		if status.RunID != "" {
			page, readErr := session.Attempts().Scan(r.Context(), core.AttemptQuery{Reverse: true, Limit: 1, MaxBytes: 128 << 20})
			if readErr != nil {
				return ContextStats{}, readErr
			}
			if len(page.Attempts) > 0 && page.Attempts[0].RunID == status.RunID {
				attempt := page.Attempts[0]
				request, rebuildErr := session.Attempts().Request(r.Context(), attempt.ID)
				if rebuildErr != nil {
					return ContextStats{}, rebuildErr
				}
				model, resolveErr := h.Models.RestoreModel(r.Context(), core.ModelSnapshot{Spec: attempt.Input.Model, Data: attempt.Input.Snapshot})
				if resolveErr != nil {
					return ContextStats{}, resolveErr
				}
				estimated, estimateErr := modelbridge.EstimateTokens(r.Context(), model, request)
				spec := attempt.Input.Model
				return ContextStats{EstimatedInput: estimated, ContextWindow: spec.ContextWindow, MaxInputTokens: spec.MaxInputTokens, OutputReservation: request.MaxOutputTokens, HeadID: attempt.Input.HeadID}, estimateErr
			}
		}
		view, err := h.InspectContext(r.Context(), r.PathValue("id"))
		if err != nil {
			return ContextStats{}, err
		}
		spec, err := h.Models.ReadSpec(r.Context(), view.Request.ModelID)
		if err != nil {
			return ContextStats{}, err
		}
		return ContextStats{EstimatedInput: view.EstimatedInput, ContextWindow: spec.ContextWindow, MaxInputTokens: spec.MaxInputTokens, OutputReservation: view.Request.MaxOutputTokens, HeadID: view.HeadID}, nil

	})
	botSessionRoute[httpcontract.Empty, []harness.SessionSummary](a, "GET", "/sessions/{id}/subagents", "listSubagents", "Sessions", func(r *http.Request, _ httpcontract.Empty) ([]harness.SessionSummary, error) {
		return h.BotSummaries(r.Context(), botID(r), r.PathValue("id"))
	})
}
func revision(r *http.Request) int64 {
	v, _ := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	return v
}
func limit(r *http.Request, fallback int) int {
	v, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if v <= 0 {
		return fallback
	}
	return min(v, 100)
}
func (a *API) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Header.Get("X-Request-ID") == "" {
			r.Header.Set("X-Request-ID", domain.ID("request"))
		}
		w.Header().Set("X-Request-ID", r.Header.Get("X-Request-ID"))
		if a.Config.Auth == nil {
			httpcontract.JSON(w, 401, httpcontract.Error{Code: "unauthorized", Message: "Sign in to this Server."})
			return
		}
		if err := a.Config.Auth.CheckOrigin(r); err != nil {
			httpcontract.Failure(w, r, err)
			return
		}
		identity, err := a.Config.Auth.Authenticate(r)
		if err != nil {
			httpcontract.Failure(w, r, err)
			return
		}
		ctx, release := a.Config.Auth.Bind(r.Context(), identity)
		defer release()
		if ctx.Err() != nil {
			httpcontract.JSON(w, 401, httpcontract.Error{Code: "unauthorized", Message: "This session has ended."})
			return
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Contract is constructed from runtime route declarations without touching
// external resources. The generated file is reproducible and contains no keys.
func Contract() *httpcontract.Contract {
	a := New(Config{})
	a.Contract.Merge(gateway.New(nil, nil).Contract)
	return a.Contract
}

// Raw entries include injected context that the chat projection omits.
func (a *API) registerRawHistory() {
	h := a.Config.Harness
	sessionRoute[httpcontract.Empty, gateway.HistoryPage](a, "GET", "/sessions/{id}/history", "sessionHistory", "Sessions", func(r *http.Request, _ httpcontract.Empty) (gateway.HistoryPage, error) {
		view := historyView(r, "history")
		cursor, err := a.historyCursor(r, view)
		if err != nil {
			return gateway.HistoryPage{}, err
		}
		page, err := gateway.History(r.Context(), h, r.PathValue("id"), cursor, limit(r, 50), r.URL.Query().Get("trace") == "true", false)
		page.NextCursor = a.historyNextCursor(r, view, page.NextCursor)
		return page, err
	}, httpcontract.Parameter{Name: "cursor"}, httpcontract.Parameter{Name: "limit", Type: "integer"}, httpcontract.Parameter{Name: "trace", Type: "boolean"})
	sessionRoute[httpcontract.Empty, core.Entry](a, "GET", "/sessions/{id}/entries/{entry}", "sessionEntry", "Sessions", func(r *http.Request, _ httpcontract.Empty) (core.Entry, error) {
		entry, err := a.readSessionEntry(r, r.PathValue("entry"))
		gateway.RemoveImageData(&entry)
		return entry, err
	})
}
