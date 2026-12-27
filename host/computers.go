//go:build !daemon

package host

import (
	"cmp"
	"context"
	"encoding/json"
	"time"

	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/computers"
	"github.com/oines/astral/internal/domain"
)

// Computer is a credential-free view of a registration. Online and BootID
// reflect the live authenticated tunnel, independent of model presentation.
type Computer struct {
	Meta
	Name                string     `json:"name"`
	Kind                string     `json:"kind"`
	Hostname            string     `json:"hostname,omitempty"`
	OS                  string     `json:"os,omitempty"`
	Arch                string     `json:"arch,omitempty"`
	Shell               string     `json:"shell,omitempty"`
	Home                string     `json:"home,omitempty"`
	Revoked             bool       `json:"revoked"`
	Temporary           bool       `json:"temporary,omitempty"`
	ComputerAPIDisabled bool       `json:"computer_api_disabled,omitempty"`
	OwnerAgentID        string     `json:"owner_agent_id,omitempty"`
	OwnerSessionID      string     `json:"owner_session_id,omitempty"`
	ExpiresAt           *time.Time `json:"expires_at,omitempty"`
	Online              bool       `json:"online"`
	BootID              string     `json:"boot_id,omitempty"`
	ConnectedAt         *time.Time `json:"connected_at,omitempty"`
}

func (w *Workspace) computerView(c domain.Computer) Computer {
	s := w.runtime.Hub.Status(c)
	if s.ConnectedAt != nil {
		at := *s.ConnectedAt
		s.ConnectedAt = &at
	}
	return Computer{
		Meta: s.Meta, Name: s.Name, Kind: s.Kind, Hostname: s.Hostname,
		OS: s.OS, Arch: s.Arch, Shell: s.Shell, Home: s.Home,
		Revoked: s.Revoked, Temporary: s.Temporary, ComputerAPIDisabled: s.ComputerAPIDisabled,
		OwnerAgentID: s.OwnerAgentID, OwnerSessionID: s.OwnerSessionID, ExpiresAt: s.ExpiresAt,
		Online: s.Online, BootID: s.BootID, ConnectedAt: s.ConnectedAt,
	}
}

func (w *Workspace) enterComputers(ctx context.Context) (context.Context, func(), error) {
	if w.runtime.Hub == nil {
		return nil, nil, domain.Offline("Computers disabled")
	}
	return w.enter(ctx)
}

func (w *Workspace) ListComputers(ctx context.Context) ([]Computer, error) {
	ctx, leave, err := w.enterComputers(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	rows, err := w.runtime.Store.List(ctx, "computers")
	if err != nil {
		return nil, err
	}
	result := make([]Computer, 0, len(rows))
	for _, row := range rows {
		var c domain.Computer
		if err := json.Unmarshal(row.Data, &c); err != nil {
			return nil, err
		}
		result = append(result, w.computerView(c))
	}
	return result, nil
}

func (w *Workspace) GetComputer(ctx context.Context, id string) (Computer, error) {
	ctx, leave, err := w.enterComputers(ctx)
	if err != nil {
		return Computer{}, err
	}
	defer leave()
	var c domain.Computer
	if err := w.runtime.Store.Get(ctx, "computers", id, &c); err != nil {
		return Computer{}, err
	}
	return w.computerView(c), nil
}

// ComputerRegistration describes a permanent Computer. ServerURL defaults
// to HTTP.PublicURL. OS and Arch are optional until the first connection.
type ComputerRegistration = schema.ComputerRegistration

// ComputerCredentials contains a long-lived secret. Its JSON form can be
// passed to astral-daemon computer daemon --credentials via a private file.
type ComputerCredentials = schema.ComputerCredentials

// RegisterComputer issues a new identity without requiring a running Daemon.
// Only the trusted application receives credentials. No Bot is granted access.
func (w *Workspace) RegisterComputer(ctx context.Context, in ComputerRegistration) (ComputerCredentials, error) {
	ctx, leave, err := w.enterComputers(ctx)
	if err != nil {
		return ComputerCredentials{}, err
	}
	defer leave()
	in.ServerURL = cmp.Or(in.ServerURL, w.api.Config.PublicURL)
	return w.runtime.Hub.RegisterPermanent(ctx, in)
}

// ComputerEnrollment requests one-time pairing for a permanent Computer.
// ServerURL defaults to HTTP.PublicURL.
type ComputerEnrollment struct {
	ServerURL                    string
	Container, EnableComputerAPI bool
}

// ComputerEnrollmentResult is a secret. Its JSON form is accepted by
// astral-daemon computer connect --enrollment-file.
type ComputerEnrollmentResult struct {
	ServerURL         string `json:"server_url"`
	ServerPin         string `json:"server_pin"`
	EnrollmentID      string `json:"enrollment_id"`
	Token             string `json:"token"`
	Command           string `json:"-"`
	PowerShellCommand string `json:"-"`
}

func (w *Workspace) EnrollComputer(ctx context.Context, in ComputerEnrollment) (ComputerEnrollmentResult, error) {
	ctx, leave, err := w.enterComputers(ctx)
	if err != nil {
		return ComputerEnrollmentResult{}, err
	}
	defer leave()
	server := cmp.Or(in.ServerURL, w.api.Config.PublicURL)
	pairing, err := w.runtime.Hub.Enroll(ctx, server, computers.EnrollmentOptions{
		Container: in.Container, ComputerAPIDisabled: !in.EnableComputerAPI,
	})
	if err != nil {
		return ComputerEnrollmentResult{}, err
	}
	return ComputerEnrollmentResult{
		ServerURL: server, ServerPin: pairing.ServerPin, EnrollmentID: pairing.Enrollment.ID,
		Token: pairing.Token, Command: pairing.Command, PowerShellCommand: pairing.PowerShellCommand,
	}, nil
}

// ComputerEnrollmentStatus identifies the paired Computer once registration
// succeeds. Use WaitComputer to wait for its authenticated tunnel.
type ComputerEnrollmentStatus struct {
	State, ComputerID string
	ExpiresAt         time.Time
}

func (w *Workspace) GetComputerEnrollment(ctx context.Context, id string) (ComputerEnrollmentStatus, error) {
	ctx, leave, err := w.enterComputers(ctx)
	if err != nil {
		return ComputerEnrollmentStatus{}, err
	}
	defer leave()
	e, err := w.runtime.Hub.EnrollmentStatus(ctx, id)
	if err != nil {
		return ComputerEnrollmentStatus{}, err
	}
	return ComputerEnrollmentStatus{State: e.State, ComputerID: e.ComputerID, ExpiresAt: e.ExpiresAt}, nil
}

// WaitComputer waits for an authenticated tunnel without requesting resources.
// The caller sets the deadline. This observation does not pin the connection.
func (w *Workspace) WaitComputer(ctx context.Context, id string) error {
	ctx, leave, err := w.enterComputers(ctx)
	if err != nil {
		return err
	}
	defer leave()
	return w.runtime.Hub.WaitComputer(ctx, id)
}

func (w *Workspace) RevokeComputer(ctx context.Context, id string) error {
	ctx, leave, err := w.enterComputers(ctx)
	if err != nil {
		return err
	}
	defer leave()
	return w.runtime.Hub.Revoke(ctx, id)
}

// DeleteComputer removes a revoked registration without touching the remote files.
func (w *Workspace) DeleteComputer(ctx context.Context, id string, revision int64) error {
	ctx, leave, err := w.enterComputers(ctx)
	if err != nil {
		return err
	}
	defer leave()
	return w.runtime.Harness.DeleteComputer(ctx, id, revision)
}

// SelectComputer changes an idle session's execution target. An empty cwd
// requests the default directory on the target.
func (w *Workspace) SelectComputer(ctx context.Context, sessionID, computerID, cwd string) error {
	ctx, leave, err := w.enterComputers(ctx)
	if err != nil {
		return err
	}
	defer leave()
	return w.runtime.Harness.SelectComputer(ctx, sessionID, computerID, cwd)
}
