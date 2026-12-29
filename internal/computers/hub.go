//go:build !daemon

// Package computers implements authenticated outbound Daemon connections.
package computers

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/keylock"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/securetransport"
	"github.com/oines/astral/internal/serviceurl"
	"github.com/oines/astral/internal/skills"
	"github.com/oines/astral/internal/transport"
)

type GatewayHandler func(context.Context, GatewayRequest) (GatewayResponse, error)
type WakeHandler func(context.Context, string, WakeRequest) (GatewayResponse, error)

type connection struct {
	peer                *transport.Peer
	hello               Hello
	connected           time.Time
	connectionIP        string
	computerAPIDisabled bool // guarded by Hub.mu
	temporary           bool // guarded by Hub.mu
	gracefulLeave       bool // guarded by Hub.mu
	skillChanges        chan struct{}
	grants              map[connectionGrantKey]domain.ExecutionBinding
}
type connectionGrantKey struct {
	agent, session, directory string
}

type authenticationBucket struct {
	tokens  float64
	updated time.Time
}

const (
	DefaultTemporaryTTL    = 4 * time.Hour
	MinTemporaryTTL        = 30 * time.Minute
	MaxTemporaryTTL        = 12 * time.Hour
	DefaultDisconnectGrace = 2 * time.Minute
)

type Hub struct {
	toolUses             toolUses
	AcquireComputer      schema.AcquireComputer
	updates              daemonUpdates
	Store                *persistence.Store
	Skills               *skills.Service
	Gateway              GatewayHandler
	Wake                 WakeHandler
	ContainerURL         func(*http.Request, string) string
	ResolveConnectionIP  func(*http.Request) string
	OnTemporaryConnected func(domain.Computer)
	CleanupTemporary     func(string)
	DisconnectGrace      time.Duration
	identity             *securetransport.Identity
	pending              chan struct{}
	authenticating       map[string]int
	attempts             map[string]authenticationBucket
	mu                   sync.RWMutex
	live                 map[string]*connection
	waiting              map[string]map[chan struct{}]struct{}
	nextConnection       uint64
	statusRevision       uint64
	admittedConnection   map[string]uint64
	grants               map[string]domain.ExecutionBinding
	grantPreparation     keylock.Locks
	commandCredentials   map[string]*commandCredential
	tempExpiryTimers     map[string]*time.Timer
	tempGraceTimers      map[string]*time.Timer
}

func NewHub(store *persistence.Store) *Hub {
	return &Hub{
		Store: store, live: map[string]*connection{}, admittedConnection: map[string]uint64{},
		waiting: map[string]map[chan struct{}]struct{}{},
		grants:  map[string]domain.ExecutionBinding{}, commandCredentials: map[string]*commandCredential{},
		tempExpiryTimers: map[string]*time.Timer{}, tempGraceTimers: map[string]*time.Timer{},
		pending: make(chan struct{}, 64), authenticating: map[string]int{}, attempts: map[string]authenticationBucket{},
	}
}

func (h *Hub) SetIdentity(identity *securetransport.Identity) { h.identity = identity }
func (h *Hub) ServerPin() string {
	if h.identity == nil {
		return ""
	}
	return h.identity.Pin()
}

func tokenHash(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

type EnrollmentOptions struct {
	Container           bool
	Local               bool
	Temporary           bool
	OwnerSessionID      string
	OwnerAgentID        string
	TTL                 time.Duration
	ComputerAPIDisabled bool
}

func (h *Hub) Enroll(ctx context.Context, serverURL string, options EnrollmentOptions) (EnrollmentResult, error) {
	if h.identity == nil {
		return EnrollmentResult{}, errors.New("computer identity for this Server is not configured")
	}
	if err := serviceurl.Validate(serverURL); err != nil {
		return EnrollmentResult{}, err
	}
	ttlSeconds := 0
	if options.Temporary {
		if options.Container || options.Local {
			return EnrollmentResult{}, domain.Invalid("temporary Computers cannot use container or local mode")
		}
		if options.OwnerSessionID == "" || options.OwnerAgentID == "" {
			return EnrollmentResult{}, domain.Invalid("temporary Computer enrollment requires an owning Session and Bot")
		}
		ttl := options.TTL
		if ttl == 0 {
			ttl = DefaultTemporaryTTL
		}
		if ttl < MinTemporaryTTL || ttl > MaxTemporaryTTL {
			return EnrollmentResult{}, domain.Invalid("temporary Computer lifetime must be between 30 minutes and 12 hours")
		}
		ttlSeconds = int(ttl / time.Second)
		// Temporary Computers are untrusted hosts and never receive Astral API access.
		options.ComputerAPIDisabled = true
	}
	token := domain.ID("enroll")
	e := domain.Enrollment{
		Meta: domain.Meta{ID: domain.ID("enrollment")}, TokenHash: tokenHash(token), ExpiresAt: time.Now().UTC().Add(15 * time.Minute),
		Container: options.Container, Local: options.Local, Temporary: options.Temporary,
		OwnerSessionID: options.OwnerSessionID, OwnerAgentID: options.OwnerAgentID, TTLSeconds: ttlSeconds,
		ComputerAPIDisabled: options.ComputerAPIDisabled, State: "waiting",
	}
	if err := h.Store.Save(ctx, "enrollments", &e.Meta, &e); err != nil {
		return EnrollmentResult{}, err
	}
	return h.enrollmentCommands(e, serverURL, token), nil
}

// InstallerForEnrollment renders the same installer as Enroll without issuing
// another credential. Only the authenticated owner supplies the original token.
func (h *Hub) InstallerForEnrollment(ctx context.Context, id, token, serverURL, proxy string) (EnrollmentResult, error) {
	var e domain.Enrollment
	if err := h.Store.Get(ctx, "enrollments", id, &e); err != nil {
		return EnrollmentResult{}, err
	}
	if e.Local || e.State != "waiting" || !validEnrollmentToken(e, token) {
		return EnrollmentResult{}, domain.Forbidden("enrollment expired or invalid")
	}
	result := h.enrollmentCommands(e, serverURL, token)
	result.Command = "(export ASTRAL_GITHUB_PROXY=" + shellQuote(proxy) + "; " + result.Command + ")"
	result.PowerShellCommand = "& { $previousAstralProxy = $env:ASTRAL_GITHUB_PROXY; try { $env:ASTRAL_GITHUB_PROXY = " + powerShellQuote(proxy) + "; " + result.PowerShellCommand + " } finally { $env:ASTRAL_GITHUB_PROXY = $previousAstralProxy } }"
	return result, nil
}

func validEnrollmentToken(e domain.Enrollment, token string) bool {
	hash := tokenHash(token)
	return subtle.ConstantTimeCompare([]byte(e.TokenHash), []byte(hash)) == 1 && time.Now().Before(e.ExpiresAt)
}

func (h *Hub) enrollmentCommands(e domain.Enrollment, serverURL, token string) EnrollmentResult {
	cmd := "--server " + shellQuote(serverURL) + " --server-pin " + shellQuote(h.ServerPin()) + " --enrollment " + shellQuote(e.ID) + " --token " + shellQuote(token)
	ps := "-Server " + powerShellQuote(serverURL) + " -ServerPin " + powerShellQuote(h.ServerPin()) + " -Enrollment " + powerShellQuote(e.ID) + " -Token " + powerShellQuote(token)

	if e.Container {
		cmd += " --container"
		ps += " -Container"
	}
	if e.Temporary {
		cmd += " --temporary"
		ps += " -Temporary"
	}
	result := EnrollmentResult{
		Enrollment: e, Token: token, ServerPin: h.ServerPin(),
		Command: ShellInstallerCommand(cmd), PowerShellCommand: PowerShellInstallerCommand(ps),
	}
	if e.Temporary {
		result.DirectCommand = DirectShellCommand(cmd)
		result.DirectPowerShellCommand = DirectPowerShellCommand(ps)
	}
	return result
}

// PrepareContainer claims the normal short-lived enrollment before expensive
// image setup. Retries cannot extend it beyond the fixed creation-time limit.
func (h *Hub) PrepareContainer(ctx context.Context, id, token string) error {
	return h.Store.Update(ctx, func(tx *persistence.Tx) error {
		var enrollment domain.Enrollment
		if err := tx.Get(ctx, "enrollments", id, &enrollment); err != nil {
			return domain.Forbidden("invalid container enrollment")
		}
		if token == "" || !enrollment.Container || enrollment.State != "waiting" || !validEnrollmentToken(enrollment, token) {
			return domain.Forbidden("container enrollment expired or invalid")
		}
		deadline := enrollment.CreatedAt.Add(90 * time.Minute)
		if !enrollment.ExpiresAt.Before(deadline) {
			return nil
		}
		enrollment.ExpiresAt = deadline
		return tx.Save(ctx, "enrollments", &enrollment.Meta, &enrollment)
	})
}

func (h *Hub) Register(ctx context.Context, id string, request EnrollmentRequest) (Credentials, error) {
	var credentials Credentials
	var expiresAt *time.Time
	err := h.Store.Update(ctx, func(tx *persistence.Tx) error {
		var e domain.Enrollment
		if err := tx.Get(ctx, "enrollments", id, &e); err != nil {
			return domain.Forbidden("invalid enrollment")
		}
		if !validEnrollmentToken(e, request.Token) {
			return domain.Forbidden("enrollment expired or invalid")
		}
		if e.State != "waiting" {
			return domain.Conflict("enrollment is no longer available")
		}
		if err := validateHello(request.Hello); err != nil {
			return err
		}
		kind := "remote"
		if e.Local {
			kind = "local"
		}
		if e.Container {
			kind = "container"
		}
		if e.Temporary {
			kind = "temporary"
		}
		apiDisabled := e.ComputerAPIDisabled
		if e.Temporary {
			var ownerSession domain.Session
			if err := tx.Get(ctx, "sessions", e.OwnerSessionID, &ownerSession); err != nil || ownerSession.Deletion != nil || ownerSession.Archived || ownerSession.AgentID != e.OwnerAgentID {
				return domain.Forbidden("owning Session is no longer available for this temporary Computer")
			}
			ttl := time.Duration(e.TTLSeconds) * time.Second
			if ttl <= 0 {
				ttl = DefaultTemporaryTTL
			}
			exp := time.Now().UTC().Add(ttl)
			expiresAt = &exp
			apiDisabled = true
		}
		c := domain.Computer{Name: request.Hello.Hostname,
			Kind: kind, Local: e.Local && !e.Container && !e.Temporary,
			ComputerAPIDisabled: apiDisabled, Temporary: e.Temporary, OwnerSessionID: e.OwnerSessionID, OwnerAgentID: e.OwnerAgentID, ExpiresAt: expiresAt}
		applyEnvironment(&c, request.Hello)
		var err error
		credentials, err = h.issueCredentials(ctx, tx, &c)
		if err != nil {
			return err
		}
		e.State, e.ComputerID, e.CredentialID, e.TokenHash = "registered", c.ID, c.TokenID, ""
		return tx.Save(ctx, "enrollments", &e.Meta, &e)
	})
	if err != nil {
		return Credentials{}, err
	}
	if expiresAt != nil {
		h.scheduleTemporaryExpiry(credentials.ComputerID, *expiresAt)
	}
	return credentials, nil
}

func validateHello(hello Hello) error {
	if hello.LocalAPIURL != "" && !validLocalAPIURL(hello.LocalAPIURL) {
		return domain.Invalid("daemon reported an invalid local API address")
	}
	if hello.BootID == "" || len(hello.BootID) > 100 || hello.Hostname == "" || len(hello.Hostname) > 250 ||
		!supportedOS(hello.OS) || !AbsoluteTargetPath(hello.OS, hello.Home) || !AbsoluteTargetPath(hello.OS, hello.Shell) {
		return domain.Invalid("daemon reported an unsupported or incomplete environment")
	}
	if hello.Root != "" && (!AbsoluteTargetPath(hello.OS, hello.Root) || len(hello.Root) > 1024) {
		return domain.Invalid("daemon reported an invalid data directory")
	}
	if hello.InitialCWD != "" && (!AbsoluteTargetPath(hello.OS, hello.InitialCWD) || len(hello.InitialCWD) > 1024) {
		return domain.Invalid("daemon reported an invalid working directory")
	}
	if c := hello.Container; c != nil {
		if c.Name == "" || len(c.Name) > 250 || len(c.Host) > 250 || len(c.Image) > 512 || len(c.Volume) > 250 ||
			c.MountPath != "" && (!strings.HasPrefix(c.MountPath, "/") || len(c.MountPath) > 1024) {
			return domain.Invalid("daemon reported invalid container information")
		}
	}
	return nil
}

// Optional fields survive older Daemons reconnecting without them. The display
// name and Computer kind remain owned by the Server, not by reported metadata.
func applyEnvironment(c *domain.Computer, hello Hello) bool {
	previous := *c
	if hello.Version != "" {
		c.DaemonVersion = hello.Version
	}
	c.Hostname, c.OS, c.Arch, c.Shell, c.Home = hello.Hostname, hello.OS, hello.Arch, hello.Shell, hello.Home
	if hello.Root != "" {
		c.Root = hello.Root
	}
	if hello.InitialCWD != "" {
		c.InitialCWD = hello.InitialCWD
	}
	if c.Kind == "container" && hello.Container != nil {
		value := *hello.Container
		c.Container = &value
	}
	sameContainer := c.Container == previous.Container || c.Container != nil && previous.Container != nil && *c.Container == *previous.Container
	return c.Hostname != previous.Hostname || c.OS != previous.OS || c.Arch != previous.Arch || c.Shell != previous.Shell || c.Home != previous.Home || c.Root != previous.Root || c.InitialCWD != previous.InitialCWD || c.DaemonVersion != previous.DaemonVersion || !sameContainer
}

// Connect is the only network entry for enrollment and Computer authentication.
// No secret or Computer metadata is accepted in HTTP headers or query strings.
func (h *Hub) Connect(w http.ResponseWriter, r *http.Request) {
	if h.identity == nil {
		http.Error(w, "computer identity is unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Header.Get("Origin") != "" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Astral-Hello") != "" {
		http.Error(w, "invalid computer tunnel request", http.StatusForbidden)
		return
	}
	source, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		http.Error(w, "invalid peer", 400)
		return
	}
	h.mu.Lock()
	now := time.Now()
	bucket, known := h.attempts[source]
	if !known && len(h.attempts) >= 4096 {
		for key, previous := range h.attempts {
			if now.Sub(previous.updated) > 2*time.Minute {
				delete(h.attempts, key)
			}
		}
	}
	if !known && len(h.attempts) >= 4096 {
		h.mu.Unlock()
		http.Error(w, "computer authentication is busy", http.StatusTooManyRequests)
		return
	}
	if !known {
		bucket = authenticationBucket{tokens: 64, updated: now}
	}
	bucket.tokens = min(64, bucket.tokens+now.Sub(bucket.updated).Seconds()*16)
	allowed := bucket.tokens >= 1
	if allowed {
		bucket.tokens--
	}
	bucket.updated = now
	h.attempts[source] = bucket
	h.mu.Unlock()
	if !allowed {
		http.Error(w, "too many computer authentication attempts", http.StatusTooManyRequests)
		return
	}
	select {
	case h.pending <- struct{}{}:
	default:
		http.Error(w, "computer authentication is busy", http.StatusTooManyRequests)
		return
	}
	h.mu.Lock()
	h.authenticating[source]++
	count := h.authenticating[source]
	h.mu.Unlock()
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		<-h.pending
		h.mu.Lock()
		h.authenticating[source]--
		if h.authenticating[source] == 0 {
			delete(h.authenticating, source)
		}
		h.mu.Unlock()
	}
	defer release()
	if count > 16 {
		http.Error(w, "too many computer authentication attempts", http.StatusTooManyRequests)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	raw := websocket.NetConn(r.Context(), ws, websocket.MessageBinary)
	ws.SetReadLimit(64 << 10)
	defer raw.Close()
	conn := tls.Server(raw, h.identity.ServerConfig())
	handshakeCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	err = conn.HandshakeContext(handshakeCtx)
	cancel()
	if err != nil {
		return
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	var request tunnelRequest
	if readAuthentication(conn, &request) != nil {
		return
	}
	response := tunnelResponse{}
	var authedComputer domain.Computer
	switch request.Operation {
	case "register":
		credentials, err := h.Register(r.Context(), request.EnrollmentID, EnrollmentRequest{Token: request.Token, Hello: request.Hello})
		if err != nil {
			response.Error = err.Error()
		} else {
			response.Credentials = &credentials
		}
	case "prepare":
		err := h.PrepareContainer(r.Context(), request.EnrollmentID, request.Token)
		if err != nil {
			response.Error = err.Error()
		} else if h.ContainerURL != nil {
			response.LocalContainerURL = h.ContainerURL(r, request.Hostname)
		}
	case "status", "connect":
		computer, err := h.authenticateComputer(r.Context(), request.ComputerID, request.Token)
		if err != nil {
			response.Error = err.Error()
			response.ErrorCode = "forbidden"
		} else if request.Operation == "status" {
			status := h.Status(computer)
			status.TokenID = ""
			response.Status = &status
			response.UpdateTarget = h.daemonUpdateTarget(computer.ID)
		} else if err = validateHello(request.Hello); err != nil {
			response.Error = err.Error()
		} else {
			authedComputer = computer
		}
	default:
		response.Error = "unsupported Computer authentication operation"
	}
	var sequence uint64
	if request.Operation == "connect" && response.Error == "" {
		if err = h.saveEnvironment(r.Context(), request.ComputerID, request.Hello); err != nil {
			response.Error = "Computer is unavailable"
			response.ErrorCode = "forbidden"
		} else {
			sequence = h.reserveConnectionSequence()
			response.ManagedSkills = !authedComputer.Temporary && h.Skills != nil && slices.Contains(request.Hello.Capabilities, ManagedSkillsCapability)
		}
	}
	if writeAuthentication(conn, response) != nil || response.Error != "" || request.Operation != "connect" {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	release()
	connectionIP := source
	if h.ResolveConnectionIP != nil {
		connectionIP = h.ResolveConnectionIP(r)
	}
	h.serveConnection(r.Context(), conn, request.ComputerID, request.Hello, connectionIP, sequence)
}

func (h *Hub) authenticateComputer(ctx context.Context, id, token string) (domain.Computer, error) {
	var computer domain.Computer
	if token == "" || h.Store.Get(ctx, "computers", id, &computer) != nil || computer.Revoked {
		return computer, domain.Forbidden("invalid Computer credential")
	}
	if computer.Temporary && computer.ExpiresAt != nil && time.Now().After(*computer.ExpiresAt) {
		go h.triggerTemporaryCleanup(id)
		return computer, domain.Forbidden("temporary Computer expired")
	}
	secret, err := h.Store.Secret(ctx, computer.TokenID)
	if err != nil || secret == "" || subtle.ConstantTimeCompare([]byte(token), []byte(secret)) != 1 {
		return computer, domain.Forbidden("invalid Computer credential")
	}
	return computer, nil
}
func (h *Hub) saveEnvironment(ctx context.Context, id string, hello Hello) error {
	return h.Store.Update(ctx, func(tx *persistence.Tx) error {
		var computer domain.Computer
		if err := tx.Get(ctx, "computers", id, &computer); err != nil {
			return err
		}
		if computer.Revoked {
			return domain.Forbidden("Computer is revoked")
		}
		if !applyEnvironment(&computer, hello) {
			return nil
		}
		return tx.Save(ctx, "computers", &computer.Meta, &computer)
	})
}

// Reserve the ordering before sending the authentication acknowledgement. A
// client can reconnect as soon as it receives that acknowledgement, before this
// handler gets another chance to run. Reserving does not publish a connection or
// supersede an existing one: failed acknowledgements must leave both untouched.
func (h *Hub) reserveConnectionSequence() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextConnection++
	return h.nextConnection
}

func (h *Hub) serveConnection(ctx context.Context, conn net.Conn, id string, hello Hello, ip string, sequence uint64) {
	active := &connection{hello: hello, connected: time.Now().UTC(), connectionIP: ip}
	if h.Skills != nil && slices.Contains(hello.Capabilities, ManagedSkillsCapability) {
		active.skillChanges = make(chan struct{}, 1)
	}
	ready := make(chan struct{})
	active.peer = transport.New(conn, func(ctx context.Context, request transport.Request, out *transport.Responder) error {
		<-ready
		if request.Method == DaemonLeaveMethod {
			h.mu.Lock()
			if h.live[id] == active && active.temporary {
				active.gracefulLeave = true
			}
			h.mu.Unlock()
			return out.JSON(struct{}{})
		}
		if request.Method == skillManifestMethod || request.Method == skillDownloadMethod {
			return h.serveSkillSync(ctx, id, active, request, out)
		}
		if request.Method == "wake" && h.Wake != nil {
			h.mu.RLock()
			current := h.live[id] == active
			disabled := active.computerAPIDisabled
			h.mu.RUnlock()
			if !current {
				return domain.Offline("the original computer connection is unavailable")
			}
			if disabled {
				return computerAPIDisabled()
			}
			var call WakeRequest
			if json.Unmarshal(request.Params, &call) != nil || call.EndpointID == "" || len(call.Body) > localWakeBodyLimit {
				return domain.Invalid("invalid wake request")
			}
			result, err := h.Wake(ctx, id, call)
			if err != nil {
				return err
			}
			if err := out.Headers(result); err != nil {
				return err
			}
			_, err = out.Write(result.Body)
			return err
		}
		if request.Method != "gateway" || h.Gateway == nil {
			return domain.Missing("daemon method", request.Method)
		}
		var call GatewayRequest
		if err := json.Unmarshal(request.Params, &call); err != nil {
			return domain.Invalid("invalid gateway request")
		}
		ctx, call, release, err := h.commandRequest(ctx, active, call)
		if err != nil {
			return err
		}
		defer release()
		stopResponse := context.AfterFunc(ctx, func() { out.Abort(context.Cause(ctx)) })
		defer stopResponse()
		result, err := h.Gateway(ctx, call)
		if err != nil {
			return err
		}
		if result.Stream != nil {
			stopStream := context.AfterFunc(ctx, func() { _ = result.Stream.Close() })
			defer stopStream()
			defer result.Stream.Close()
		}
		if err := out.Headers(result); err != nil {
			return err
		}
		if result.Stream != nil {
			_, err = io.Copy(out, result.Stream)
		} else {
			_, err = out.Write(result.Body)
		}
		return err
	})
	h.mu.Lock()
	var current domain.Computer
	if sequence <= h.admittedConnection[id] || h.Store.Get(ctx, "computers", id, &current) != nil || current.Revoked || (current.Temporary && current.ExpiresAt != nil && time.Now().After(*current.ExpiresAt)) {
		h.mu.Unlock()
		close(ready)
		_ = active.peer.Close()
		return
	}
	old := h.live[id]
	h.dropConnectionGrantsLocked(old)
	// Keep this watermark after live is cleared. Otherwise an older handler
	// could resurrect its connection after the newer connection has exited.
	h.admittedConnection[id] = sequence
	active.temporary = current.Temporary
	active.computerAPIDisabled = current.ComputerAPIDisabled || current.Temporary
	if current.Temporary {
		active.skillChanges = nil
		if grace := h.tempGraceTimers[id]; grace != nil {
			grace.Stop()
			delete(h.tempGraceTimers, id)
		}
	}
	h.live[id] = active
	h.signalComputerLocked(id)
	onTempConnect := h.OnTemporaryConnected
	h.mu.Unlock()
	if current.Temporary && current.ExpiresAt != nil {
		h.scheduleTemporaryExpiry(id, *current.ExpiresAt)
	}
	close(ready)
	if old != nil {
		h.revokeConnectionCredentials(old)
		_ = old.peer.Close()
	}
	if current.Temporary && onTempConnect != nil {
		go onTempConnect(current)
	}
	if active.skillChanges != nil {
		go active.sendSkillNotifications()
	}
	<-active.peer.Done()
	h.revokeConnectionCredentials(active)
	var shouldCleanupNow, shouldScheduleGrace bool
	h.mu.Lock()
	if h.live[id] == active {
		h.dropConnectionGrantsLocked(active)
		delete(h.live, id)
		h.signalComputerLocked(id)
		if active.temporary {
			if active.gracefulLeave || (current.ExpiresAt != nil && time.Now().After(*current.ExpiresAt)) {
				shouldCleanupNow = true
			} else {
				shouldScheduleGrace = true
			}
		}
	}
	h.mu.Unlock()
	if shouldCleanupNow {
		go h.triggerTemporaryCleanup(id)
	} else if shouldScheduleGrace {
		h.scheduleTemporaryGrace(id)
	}
}

func (h *Hub) Status(c domain.Computer) domain.ComputerStatus {
	status, _ := h.connectionStatus(c)
	return status
}

func (h *Hub) OwnerStatus(c domain.Computer) domain.OwnerComputerStatus {
	c.TokenID = ""
	status, ip := h.connectionStatus(c)
	return domain.OwnerComputerStatus{ComputerStatus: status, ConnectionIP: ip}
}

func (h *Hub) connectionStatus(c domain.Computer) (domain.ComputerStatus, string) {
	status := domain.ComputerStatus{Computer: c}
	h.mu.RLock()
	active := h.live[c.ID]
	h.mu.RUnlock()
	if active != nil && !c.Revoked {
		select {
		case <-active.peer.Done():
			return status, ""
		default:
		}
		status.Online, status.BootID = true, active.hello.BootID
		status.ConnectedAt = &active.connected
		applyEnvironment(&status.Computer, active.hello)
		return status, active.connectionIP
	}
	return status, ""
}

func (h *Hub) Bind(ctx context.Context, agentID, sessionID, computerID, cwd string) (domain.ExecutionBinding, error) {
	key := connectionGrantKey{agentID, sessionID, cwd}
	b := domain.ExecutionBinding{AgentID: agentID, SessionID: sessionID, ComputerID: computerID, CWD: cwd}
	release, err := h.grantPreparation.Lock(ctx, sessionID)
	if err != nil {
		return b, err
	}
	defer release()
	if err := h.CheckAccess(ctx, b); err != nil {
		return b, err
	}
	h.mu.RLock()
	active := h.live[computerID]
	if active != nil {
		if existing, ok := active.grants[key]; ok {
			h.mu.RUnlock()
			return existing, nil
		}
	}
	h.mu.RUnlock()
	if active == nil {
		return b, domain.Offline("computer is offline")
	}
	b.GrantID = domain.ID("grant")
	b.BootID, b.Shell = active.hello.BootID, active.hello.Shell
	var prepared domain.ExecutionBinding
	if err := active.peer.JSON(ctx, "environment", Call{Binding: b}, &prepared); err != nil {
		return b, err
	}
	// The Daemon supplies its absolute paths and this binding's local API URL.
	if !AbsoluteTargetPath(active.hello.OS, prepared.CWD) || !AbsoluteTargetPath(active.hello.OS, prepared.AgentHome) {
		return b, domain.Invalid("daemon returned invalid directories")
	}
	b.CWD, b.AgentHome, b.APIURL = prepared.CWD, prepared.AgentHome, prepared.APIURL
	h.mu.Lock()
	if h.live[computerID] != active {
		h.mu.Unlock()
		return b, domain.Offline("computer reconnected while preparing its environment")
	}
	if existing, ok := active.grants[connectionGrantKey{agentID, sessionID, b.CWD}]; ok {
		active.grants[key] = existing
		h.mu.Unlock()
		return existing, nil
	}
	h.grants[b.GrantID] = b
	if active.grants == nil {
		active.grants = make(map[connectionGrantKey]domain.ExecutionBinding)
	}
	active.grants[key] = b
	key.directory = b.CWD
	active.grants[key] = b
	if b.CWD == b.AgentHome {
		key.directory = ""
		active.grants[key] = b
	}
	h.mu.Unlock()
	return b, nil
}

func (h *Hub) dropConnectionGrantsLocked(active *connection) {
	if active != nil {
		for _, grant := range active.grants {
			delete(h.grants, grant.GrantID)
		}
		active.grants = nil
	}
}

// ForgetSessionGrants releases cached grants after the durable Session seal.
func (h *Hub) ForgetSessionGrants(id string) {
	release, err := h.grantPreparation.Lock(context.Background(), id)
	if err != nil {
		return
	}
	defer release()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, active := range h.live {
		for key, grant := range active.grants {
			if key.session == id {
				delete(active.grants, key)
				delete(h.grants, grant.GrantID)
			}
		}
	}
}
func (h *Hub) CheckAccess(ctx context.Context, b domain.ExecutionBinding) error {
	var session domain.Session
	return h.authorizeSession(ctx, b, &session)
}

func (h *Hub) authorizeSession(ctx context.Context, b domain.ExecutionBinding, session *domain.Session) error {
	var agent domain.Agent
	if err := h.Store.Get(ctx, "agents", b.AgentID, &agent); err != nil {
		return err
	}
	if err := h.Store.Get(ctx, "sessions", b.SessionID, session); err != nil {
		return err
	}
	if session.Deletion != nil {
		return domain.Missing("Session", b.SessionID)
	}
	if session.AgentID != b.AgentID {
		return domain.Forbidden("session does not belong to this agent")
	}
	var computer domain.Computer
	if err := h.Store.Get(ctx, "computers", b.ComputerID, &computer); err != nil {
		return err
	}
	if computer.Revoked {
		return domain.Forbidden("computer access was revoked")
	}
	if computer.Temporary && computer.ExpiresAt != nil && time.Now().After(*computer.ExpiresAt) {
		return domain.Forbidden("temporary Computer expired")
	}
	if !domain.ComputerAllowedForSession(agent, *session, computer) {
		return domain.Forbidden("computer is not allowed for this session")
	}
	return nil
}
func (h *Hub) Validate(ctx context.Context, b domain.ExecutionBinding) error {
	h.mu.RLock()
	grant, exists := h.grants[b.GrantID]
	active := h.live[b.ComputerID]
	h.mu.RUnlock()
	if !exists || grant != b {
		return domain.Forbidden("execution binding is no longer valid")
	}
	if active == nil || active.hello.BootID != b.BootID {
		return domain.Offline("the original computer process is no longer connected")
	}
	return h.CheckAccess(ctx, b)
}
func (h *Hub) Peer(ctx context.Context, b domain.ExecutionBinding) (*transport.Peer, error) {
	if err := h.Validate(ctx, b); err != nil {
		return nil, err
	}
	h.mu.RLock()
	active := h.live[b.ComputerID]
	h.mu.RUnlock()
	if active == nil || active.hello.BootID != b.BootID {
		return nil, domain.Offline("the original computer connection is unavailable")
	}
	return active.peer, nil
}
func (h *Hub) Call(ctx context.Context, method string, call Call, body io.Reader) (json.RawMessage, io.ReadCloser, error) {
	p, err := h.Peer(ctx, call.Binding)
	if err != nil {
		return nil, nil, err
	}
	return p.Call(ctx, method, call, body)
}
func (h *Hub) JSON(ctx context.Context, method string, call Call, result any) error {
	p, err := h.Peer(ctx, call.Binding)
	if err != nil {
		return err
	}
	return p.JSON(ctx, method, call, result)
}

// UpdateComputer commits the Owner's settings and publishes API permission
// under the same lock that admits connections and issues command credentials.
func (h *Hub) UpdateComputer(ctx context.Context, id string, revision int64, name *string, apiDisabled *bool) (domain.Computer, error) {
	var computer domain.Computer
	if name == nil && apiDisabled == nil {
		return computer, domain.Invalid("Computer name or API setting is required")
	}
	if name != nil && strings.TrimSpace(*name) == "" {
		return computer, domain.Invalid("Computer name is required")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.Store.Update(ctx, func(tx *persistence.Tx) error {
		if err := tx.Get(ctx, "computers", id, &computer); err != nil {
			return err
		}
		if computer.Revision != revision {
			return domain.Conflict("Computer changed; reload before saving")
		}
		if name != nil {
			computer.Name = *name
		}
		if apiDisabled != nil {
			if computer.Temporary && !*apiDisabled {
				return domain.Invalid("temporary Computers cannot enable Astral API")
			}
			computer.ComputerAPIDisabled = *apiDisabled
		}
		return tx.Save(ctx, "computers", &computer.Meta, &computer)
	}); err != nil {
		return computer, err
	}
	if active := h.live[id]; active != nil {
		active.computerAPIDisabled = computer.ComputerAPIDisabled
	}
	if computer.ComputerAPIDisabled {
		for hash, credential := range h.commandCredentials {
			if credential.binding.ComputerID == id {
				delete(h.commandCredentials, hash)
				credential.cancel()
			}
		}
	}
	return computer, nil
}

func (h *Hub) ComputerAPIEnabled(id string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	active := h.live[id]
	return active != nil && !active.computerAPIDisabled
}

func (h *Hub) Revoke(ctx context.Context, id string) error {
	var c domain.Computer
	if err := h.Store.Get(ctx, "computers", id, &c); err != nil {
		return err
	}
	c.Revoked = true
	if err := h.Store.Save(ctx, "computers", &c.Meta, &c); err != nil {
		return err
	}
	h.mu.Lock()
	active := h.live[id]
	h.signalComputerLocked(id)
	h.mu.Unlock()
	if active != nil {
		h.revokeConnectionCredentials(active)
		_ = active.peer.Close()
	}
	return nil
}

func (h *Hub) disconnectGrace() time.Duration {
	if h.DisconnectGrace > 0 {
		return h.DisconnectGrace
	}
	return DefaultDisconnectGrace
}

func (h *Hub) scheduleTemporaryExpiry(id string, expiresAt time.Time) {
	delay := time.Until(expiresAt)
	if delay <= 0 {
		go h.triggerTemporaryCleanup(id)
		return
	}
	h.mu.Lock()
	if old := h.tempExpiryTimers[id]; old != nil {
		old.Stop()
	}
	h.tempExpiryTimers[id] = time.AfterFunc(delay, func() {
		h.triggerTemporaryCleanup(id)
	})
	h.mu.Unlock()
}

func (h *Hub) scheduleTemporaryGrace(id string) {
	delay := h.disconnectGrace()
	h.mu.Lock()
	if old := h.tempGraceTimers[id]; old != nil {
		old.Stop()
	}
	h.tempGraceTimers[id] = time.AfterFunc(delay, func() {
		h.mu.RLock()
		online := h.live[id] != nil
		h.mu.RUnlock()
		if !online {
			h.triggerTemporaryCleanup(id)
		}
	})
	h.mu.Unlock()
}

func (h *Hub) ArmTemporaryTimers(id string, expiresAt time.Time) {
	h.scheduleTemporaryExpiry(id, expiresAt)
	h.scheduleTemporaryGrace(id)
}

func (h *Hub) triggerTemporaryCleanup(id string) {
	h.mu.RLock()
	cleanup := h.CleanupTemporary
	h.mu.RUnlock()
	if cleanup != nil {
		cleanup(id)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = h.Revoke(ctx, id)
	h.Forget(id)
}

// Forget releases Server-side connection and execution grant state after a
// registration has been deleted. It does not manage the remote Daemon process.
func (h *Hub) Forget(id string) {
	h.mu.Lock()
	active := h.live[id]
	delete(h.live, id)
	delete(h.admittedConnection, id)
	h.signalComputerLocked(id)
	if timer := h.tempExpiryTimers[id]; timer != nil {
		timer.Stop()
		delete(h.tempExpiryTimers, id)
	}
	if timer := h.tempGraceTimers[id]; timer != nil {
		timer.Stop()
		delete(h.tempGraceTimers, id)
	}
	h.dropConnectionGrantsLocked(active)
	h.mu.Unlock()
	if active != nil {
		h.revokeConnectionCredentials(active)
		_ = active.peer.Close()
	}
}

// A temporary registration carries a grace period that cannot be restarted
// by idle eviction. Ordinary disconnected registrations do not pin the host.
func (h *Hub) RequiresRuntime() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.live) > 0 || len(h.tempExpiryTimers) > 0 || len(h.tempGraceTimers) > 0
}

func (h *Hub) Close() error {
	h.cancelDaemonUpdates()
	h.mu.Lock()
	peers := make([]*transport.Peer, 0, len(h.live))
	for _, active := range h.live {
		peers = append(peers, active.peer)
		h.dropConnectionGrantsLocked(active)
	}
	for id, timer := range h.tempExpiryTimers {
		timer.Stop()
		delete(h.tempExpiryTimers, id)
	}
	for id, timer := range h.tempGraceTimers {
		timer.Stop()
		delete(h.tempGraceTimers, id)
	}
	clear(h.grants)
	h.mu.Unlock()
	h.revokeConnectionCredentials(nil)
	var errs []error
	for _, peer := range peers {
		errs = append(errs, peer.Close())
	}
	return errors.Join(errs...)
}
