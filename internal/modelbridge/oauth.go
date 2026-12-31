package modelbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/oines/astral-core/models/auth"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

type Authorization struct {
	ID              string           `json:"id"`
	Status          string           `json:"status"`
	VerificationURL string           `json:"verification_url,omitempty"`
	UserCode        string           `json:"user_code,omitempty"`
	Interval        int              `json:"interval"`
	ExpiresAt       time.Time        `json:"expires_at"`
	Provider        *domain.Provider `json:"provider,omitempty"`
}
type authFlow struct {
	mu                   sync.Mutex
	public               Authorization
	providerID, presetID string
	state                auth.Flow
}
type oauthTokens = auth.Tokens

func (b *Bridge) oauthProtocol() *auth.Client {
	b.oauthOnce.Do(func() { b.oauthSDK.HTTPClient = b.HTTPClient })
	return &b.oauthSDK
}
func syncAuthorization(flow *authFlow) Authorization {
	flow.public.Status = flow.state.Status
	flow.public.VerificationURL = flow.state.VerificationURL
	flow.public.UserCode = flow.state.UserCode
	flow.public.Interval = flow.state.Interval
	flow.public.ExpiresAt = flow.state.ExpiresAt
	return flow.public
}
func (b *Bridge) StartAuthorization(ctx context.Context, providerID string) (Authorization, error) {
	var provider domain.Provider
	if err := b.Store.Get(ctx, "providers", providerID, &provider); err != nil {
		return Authorization{}, err
	}
	state, err := b.oauthProtocol().Start(ctx, provider.PresetID)
	if err != nil {
		return Authorization{}, err
	}
	flow := &authFlow{public: Authorization{ID: domain.ID("authorization")}, providerID: providerID, presetID: provider.PresetID, state: state}
	public := syncAuthorization(flow)
	release, err := b.authProviders.Lock(ctx, providerID)
	if err != nil {
		return Authorization{}, err
	}
	defer release()
	b.authMu.Lock()
	defer b.authMu.Unlock()
	if b.authFlows == nil {
		b.authFlows = map[string]*authFlow{}
	}
	for id, old := range b.authFlows {
		// The SDK sets the deadline at Start and keeps it fixed during polls.
		if time.Now().After(old.state.ExpiresAt) || old.providerID == providerID {
			delete(b.authFlows, id)
		}
	}
	b.authFlows[flow.public.ID] = flow
	return public, nil
}

func (b *Bridge) authorizationFlow(id string) *authFlow {
	b.authMu.Lock()
	defer b.authMu.Unlock()
	return b.authFlows[id]
}

func (b *Bridge) PollAuthorization(ctx context.Context, id string) (Authorization, error) {
	flow := b.authorizationFlow(id)
	if flow == nil {
		return Authorization{}, domain.Missing("authorization", id)
	}
	flow.mu.Lock()
	defer flow.mu.Unlock()
	if b.authorizationFlow(id) != flow {
		return Authorization{}, domain.Missing("authorization", id)
	}
	if flow.public.Status == "connected" {
		return flow.public, nil
	}
	tokens, err := b.oauthProtocol().Poll(ctx, &flow.state)
	syncAuthorization(flow)
	if flow.state.Status == "expired" {
		b.authMu.Lock()
		delete(b.authFlows, id)
		b.authMu.Unlock()
	}
	if err != nil {
		return flow.public, err
	}
	if tokens == nil {
		return flow.public, nil
	}
	// A replacement flow may start while the old flow polls. Serialize only
	// publication and credential commit for this provider, then recheck it.
	release, err := b.authProviders.Lock(ctx, flow.providerID)
	if err != nil {
		flow.state.Status = "failed"
		return syncAuthorization(flow), err
	}
	defer release()
	if b.authorizationFlow(id) != flow {
		return Authorization{}, domain.Missing("authorization", id)
	}
	var provider domain.Provider
	err = b.Store.Update(ctx, func(tx *persistence.Tx) error {
		if err := tx.Get(ctx, "providers", flow.providerID, &provider); err != nil {
			return err
		}
		if provider.PresetID != flow.presetID {
			return domain.Conflict("provider changed during authorization")
		}
		data, _ := json.Marshal(tokens)
		secretID, err := tx.PutSecret(ctx, string(data))
		if err != nil {
			return err
		}
		provider.CredentialID = secretID
		provider.ReplayRevision = provider.Revision + 1
		return tx.Save(ctx, "providers", &provider.Meta, provider)
	})
	if err != nil {
		flow.state.Status = "failed"
		syncAuthorization(flow)
		return flow.public, err
	}
	flow.public.Provider = &provider
	return flow.public, nil
}

type credentialStore struct {
	bridge *Bridge
	id     string
}

func (s credentialStore) CredentialID() string { return s.id }

func (s credentialStore) Load(ctx context.Context) (auth.Tokens, error) {
	var tokens auth.Tokens
	value, err := s.bridge.Store.Secret(ctx, s.id)
	if err != nil {
		return tokens, err
	}
	if value == "" || json.Unmarshal([]byte(value), &tokens) != nil || tokens.AccessToken == "" {
		return tokens, domain.Conflict("sign in to this provider first")
	}
	return tokens, nil
}
func (s credentialStore) Save(ctx context.Context, tokens auth.Tokens) error {
	data, err := json.Marshal(tokens)
	if err != nil {
		return err
	}
	// The provider has already rotated this grant and may have revoked the
	// previous refresh token. Finish this local write even if the caller left.
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	return s.bridge.Store.RotateSecret(commit, s.id, string(data))
}
func (b *Bridge) oauthCredentials(ctx context.Context, provider domain.Provider) (auth.Tokens, error) {
	return b.oauthProtocol().Credentials(ctx, provider.PresetID, credentialStore{bridge: b, id: provider.CredentialID})
}
func (b *Bridge) oauthClient(provider domain.Provider) *http.Client {
	return b.oauthProtocol().HTTP(provider.PresetID, credentialStore{bridge: b, id: provider.CredentialID})
}
