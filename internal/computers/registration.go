//go:build !daemon

package computers

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/serviceurl"
)

func supportedOS(os string) bool { return os == "darwin" || os == "linux" || os == "windows" }

// RegisterPermanent is only used by a trusted embedding application. Network
// registration still requires a valid one-time enrollment and Daemon hello.
func (h *Hub) RegisterPermanent(ctx context.Context, input schema.ComputerRegistration) (Credentials, error) {
	if h.identity == nil {
		return Credentials{}, errors.New("computer identity for this Server is not configured")
	}
	if err := serviceurl.Validate(input.ServerURL); err != nil {
		return Credentials{}, err
	}
	if strings.TrimSpace(input.Name) == "" {
		return Credentials{}, domain.Invalid("Computer name is required")
	}
	if input.OS != "" && !supportedOS(input.OS) {
		return Credentials{}, domain.Invalid("unsupported Computer OS")
	}
	c := domain.Computer{Name: input.Name, OS: input.OS, Arch: input.Arch, Kind: "remote", ComputerAPIDisabled: !input.EnableComputerAPI}
	if input.Container {
		c.Kind = "container"
	}
	var credentials Credentials
	err := h.Store.Update(ctx, func(tx *persistence.Tx) error {
		var err error
		credentials, err = h.issueCredentials(ctx, tx, &c)
		return err
	})
	if err != nil {
		return Credentials{}, err
	}
	credentials.ServerURL = input.ServerURL
	return credentials, nil
}

func (h *Hub) issueCredentials(ctx context.Context, tx *persistence.Tx, c *domain.Computer) (Credentials, error) {
	token := domain.ID("computer_token")
	credential, err := tx.PutSecret(ctx, token)
	if err != nil {
		return Credentials{}, err
	}
	c.ID, c.TokenID = domain.ID("computer"), credential
	if err := tx.Save(ctx, "computers", &c.Meta, c); err != nil {
		return Credentials{}, err
	}
	return Credentials{ComputerID: c.ID, Token: token, ServerPin: h.ServerPin(), Temporary: c.Temporary}, nil
}

// EnrollmentStatus never exposes the token hash or credential reference.
func (h *Hub) EnrollmentStatus(ctx context.Context, id string) (domain.Enrollment, error) {
	var e domain.Enrollment
	if err := h.Store.Get(ctx, "enrollments", id, &e); err != nil {
		return domain.Enrollment{}, err
	}
	e.TokenHash, e.CredentialID = "", ""
	if e.State == "waiting" && !time.Now().Before(e.ExpiresAt) {
		e.State = "expired"
	}
	return e, nil
}

// WaitComputer observes an authenticated connection. Subscribe before reading
// state so registration, revocation and connection changes can't be missed.
func (h *Hub) WaitComputer(ctx context.Context, id string) error {
	changed := make(chan struct{}, 1)
	h.mu.Lock()
	if h.waiting[id] == nil {
		h.waiting[id] = make(map[chan struct{}]struct{})
	}
	h.waiting[id][changed] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.waiting[id], changed)
		if len(h.waiting[id]) == 0 {
			delete(h.waiting, id)
		}
		h.mu.Unlock()
	}()
	for {
		var c domain.Computer
		if err := h.Store.Get(ctx, "computers", id, &c); err != nil {
			return err
		}
		if c.Revoked || (c.Temporary && c.ExpiresAt != nil && !time.Now().Before(*c.ExpiresAt)) {
			return domain.Forbidden("Computer is revoked or expired")
		}
		if h.Status(c).Online {
			return ctx.Err()
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (h *Hub) StatusRevision() uint64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.statusRevision
}
func (h *Hub) signalComputerLocked(id string) {
	h.statusRevision++
	for waiter := range h.waiting[id] {
		select {
		case waiter <- struct{}{}:
		default:
		}
	}
}
