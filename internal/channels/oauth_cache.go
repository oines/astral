package channels

import (
	"crypto/sha256"
	"net/http"
	"sync"
	"time"

	"github.com/oines/astral/internal/domain"
)

const maxCachedAccessTokenBytes = 16 << 10
const maxCachedChannelTokens = 256

type channelAccessToken struct {
	sync.Mutex
	value string
	until time.Time
}

func (a *channelAccessToken) reject(used string) {
	if used == "" {
		return // The OAuth request itself can fail while holding this lock.
	}
	a.Lock()
	defer a.Unlock()
	if a.value == used {
		a.value = ""
		a.until = time.Time{}
	}
}

type channelTokenKey struct {
	credential string
	config     [sha256.Size]byte
	secret     [sha256.Size]byte
	adapter    string
	client     *http.Client
}

type channelTokenEntry struct {
	agentID string
	key     channelTokenKey
	token   *channelAccessToken
}

type channelTokenCache struct {
	mu      sync.Mutex
	entries map[string]channelTokenEntry
}

func (c *channelTokenCache) get(connection domain.Connection, secret string, client *http.Client) *channelAccessToken {
	key := channelTokenKey{
		credential: connection.CredentialID,
		config:     sha256.Sum256(connection.Config),
		secret:     sha256.Sum256([]byte(secret)),
		adapter:    connection.Adapter,
		client:     client,
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	prior, exists := c.entries[connection.ID]
	if exists && prior.agentID == connection.AgentID && prior.key == key {
		return prior.token
	}
	if c.entries == nil {
		c.entries = make(map[string]channelTokenEntry)
	}
	if !exists && len(c.entries) >= maxCachedChannelTokens {
		for id := range c.entries {
			delete(c.entries, id)
			break
		}
	}
	token := &channelAccessToken{}
	c.entries[connection.ID] = channelTokenEntry{agentID: connection.AgentID, key: key, token: token}
	return token
}

func (c *channelTokenCache) invalidate(connection domain.Connection) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if prior, ok := c.entries[connection.ID]; ok && prior.agentID == connection.AgentID && prior.key.credential == connection.CredentialID && prior.key.config == sha256.Sum256(connection.Config) {
		delete(c.entries, connection.ID)
	}
}

func (c *channelTokenCache) remove(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, id)
}

func (c *channelTokenCache) removeAgent(agentID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, entry := range c.entries {
		if entry.agentID == agentID {
			delete(c.entries, id)
		}
	}
}
