package httpapi

import (
	"context"
	"maps"
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/httpcontract"
	"github.com/oines/astral/internal/keylock"
	"github.com/oines/astral/internal/persistence"
)

func (a *API) registerProviderQuota() {
	// Each Owner mux belongs to one workspace. Never share account data across
	// workspaces, even when their provider IDs happen to coincide.
	cache := &providerQuotaCache{now: time.Now}
	if h := a.Config.Harness; h != nil {
		cache.store = h.Store
		cache.fetch = h.Models.FetchProviderQuota
	}
	refresh := httpcontract.Parameter{Name: "refresh", Type: "boolean", Description: "Request fresh account data, respecting active rate limits."}
	route[httpcontract.Empty, domain.ProviderQuota](a, "GET", "/providers/{id}/quota", "getProviderQuota", "Models", func(r *http.Request, _ httpcontract.Empty) (domain.ProviderQuota, error) {
		return cache.get(r.Context(), r.PathValue("id"), r.URL.Query().Get("refresh") == "true")
	}, refresh)
}

type providerQuotaCache struct {
	store   *persistence.Store
	fetch   func(context.Context, domain.Provider) (domain.ProviderQuota, error)
	now     func() time.Time
	flights keylock.Locks
	mu      sync.Mutex
	entries map[string]providerQuotaEntry
}

type providerQuotaEntry struct {
	createdAt time.Time
	scope     int64
	expires   time.Time
	quota     domain.ProviderQuota
}

func (e providerQuotaEntry) matches(p domain.Provider) bool {
	return e.scope == p.ReplayRevision && e.createdAt.Equal(p.CreatedAt)
}

func (c *providerQuotaCache) get(ctx context.Context, id string, refresh bool) (domain.ProviderQuota, error) {
	unlock, err := c.flights.Lock(ctx, id)
	if err != nil {
		return domain.ProviderQuota{}, err
	}
	defer unlock()
	var p domain.Provider
	if err := c.store.Get(ctx, "providers", id, &p); err != nil {
		return domain.ProviderQuota{}, err
	}
	now := c.now()
	if p.Enabled != nil && !*p.Enabled {
		return domain.ProviderQuota{Status: "disabled", CheckedAt: now}, nil
	}
	c.mu.Lock()
	entry := c.entries[id]
	c.mu.Unlock()
	if entry.matches(p) && now.Before(entry.expires) {
		q := entry.quota
		if q.RetryAfterSeconds > 0 {
			q.RetryAfterSeconds = int(math.Ceil(entry.expires.Sub(now).Seconds()))
			return q, nil
		}
		if !refresh || now.Sub(q.CheckedAt) < 2*time.Second {
			return q, nil
		}
	}

	q, err := c.fetch(ctx, p)
	if ctx.Err() != nil {
		return domain.ProviderQuota{}, ctx.Err()
	}
	if err != nil {
		// Never forward provider bodies, authentication details or transport errors.
		q = domain.ProviderQuota{Status: "unavailable", RetryAfterSeconds: q.RetryAfterSeconds}
	} else if q.Status == "" {
		q.Status = "ready"
	}
	q.CheckedAt = c.now()
	entry = providerQuotaEntry{createdAt: p.CreatedAt, scope: p.ReplayRevision, quota: q, expires: q.CheckedAt.Add(30 * time.Second)}
	if q.RetryAfterSeconds > 0 {
		entry.expires = q.CheckedAt.Add(time.Duration(q.RetryAfterSeconds) * time.Second)
	}
	for _, window := range q.Windows {
		if reset := window.ResetsAt; reset != nil && reset.After(q.CheckedAt) && reset.Before(entry.expires) {
			entry.expires = *reset
		}
	}
	// A credential replacement, disable or deletion during the upstream call
	// must not publish the previous account's balance under the new connection.
	var current domain.Provider
	if err := c.store.Get(ctx, "providers", id, &current); err != nil {
		return domain.ProviderQuota{}, err
	}
	if !entry.matches(current) || current.Enabled != nil && !*current.Enabled {
		return domain.ProviderQuota{}, domain.Conflict("provider changed while checking its quota")
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]providerQuotaEntry)
	}
	maps.DeleteFunc(c.entries, func(_ string, e providerQuotaEntry) bool { return !q.CheckedAt.Before(e.expires) })
	c.entries[id] = entry
	c.mu.Unlock()
	return q, nil
}
