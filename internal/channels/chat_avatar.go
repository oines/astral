package channels

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/keylock"
	"github.com/oines/astral/internal/persistence"
)

// Avatar lookup is optional and only uses a chat already bound by this Owner.
// No external URL, credential or image is stored in a Session or Observation.
type chatAvatarSource interface {
	chatAvatar(context.Context, domain.Conversation) (Download, error)
}

type avatarKey struct {
	binding, account, conversation, external, topic, kind string
	revision                                              int64
}

type avatarEntry struct {
	image   []byte
	expires time.Time
}

type chatAvatarCache struct {
	flights keylock.Locks
	mu      sync.Mutex
	slots   chan struct{}
	entries map[avatarKey]avatarEntry
}

const (
	maxAvatarEntries = 256
	maxAvatarBytes   = 2 << 20
	avatarSide       = 64
)

func (s *Service) avatarTarget(ctx context.Context, id string) (avatarKey, domain.Conversation, domain.Connection, error) {
	var b domain.ConversationBinding
	if err := s.Store.Get(ctx, "bindings", id, &b); err != nil {
		return avatarKey{}, domain.Conversation{}, domain.Connection{}, err
	}
	if !b.Enabled || b.ConversationID == "" {
		return avatarKey{}, domain.Conversation{}, domain.Connection{}, domain.Missing("Binding", id)
	}
	current, chat, account, err := s.target(ctx, b.AgentID, b.SessionID, b.ConversationID)
	if err != nil {
		return avatarKey{}, chat, account, err
	}
	if current.ID != id || !current.Enabled || current.SessionID != b.SessionID {
		return avatarKey{}, chat, account, domain.Missing("Binding", id)
	}
	return avatarKey{id, account.ID, chat.ID, chat.ExternalID, chat.TopicID, chat.Kind, account.Revision}, chat, account, nil
}

// BindingAvatar returns an Owner-only thumbnail. A retired binding immediately
// loses access even if its thumbnail is still in this workspace's memory cache.
func (s *Service) BindingAvatar(ctx context.Context, id string) ([]byte, error) {
	if _, scoped := persistence.CurrentSessionScope(ctx); scoped {
		return nil, domain.Forbidden("Chat thumbnails require Owner access")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cache := &s.avatars
	unlock, err := cache.flights.Lock(ctx, id)
	if err != nil {
		return nil, err
	}
	defer unlock()
	key, chat, account, err := s.avatarTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	cache.mu.Lock()
	if cache.entries == nil {
		cache.entries = make(map[avatarKey]avatarEntry)
		cache.slots = make(chan struct{}, 4)
	}
	entry := cache.entries[key]
	cache.mu.Unlock()
	if time.Now().Before(entry.expires) {
		return entry.image, nil
	}

	select {
	case cache.slots <- struct{}{}:
		defer func() { <-cache.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	adapter, err := s.adapter(ctx, account)
	if err != nil {
		return nil, err
	}
	source, ok := adapter.(chatAvatarSource)
	if !ok {
		return nil, nil
	}
	download, err := source.chatAvatar(ctx, chat)
	var thumbnail []byte
	if err == nil && download.Body != nil {
		thumbnail = chatThumbnail(download)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	check, _, _, err := s.avatarTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	if check != key {
		return nil, domain.Conflict("Chat changed while loading its avatar")
	}
	ttl := 10 * time.Minute
	if thumbnail == nil {
		ttl = time.Minute
	}
	cache.mu.Lock()
	if len(cache.entries) >= maxAvatarEntries {
		var oldest avatarKey
		var expires time.Time
		for k, e := range cache.entries {
			if expires.IsZero() || e.expires.Before(expires) {
				oldest, expires = k, e.expires
			}
		}
		delete(cache.entries, oldest)
	}
	cache.entries[key] = avatarEntry{thumbnail, time.Now().Add(ttl)}
	cache.mu.Unlock()
	return thumbnail, nil
}

// The platform supplies the CDN URL. Keep it separate from its authenticated
// API client, including on a redirect or when a custom Bot endpoint is used.
func downloadChatAvatar(ctx context.Context, client *http.Client, raw string, domains ...string) (Download, error) {
	u, err := url.Parse(raw)
	if err == nil && u.Scheme == "https" && u.User == nil && u.Fragment == "" && (u.Port() == "" || u.Port() == "443") {
		host := strings.ToLower(u.Hostname())
		for _, allowed := range domains {
			if host == allowed || strings.HasSuffix(host, "."+allowed) {
				c := *client
				c.Jar = nil
				c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
				return qqDownloadURL(ctx, &c, raw, domain.Attachment{})
			}
		}
	}
	return Download{}, domain.Invalid("Invalid chat avatar source")
}

// Bound decoded pixels before allocating, discard animation and metadata, and
// keep only a small, re-encoded PNG. A failed decode is an ordinary fallback.
func chatThumbnail(d Download) []byte {
	defer d.Body.Close()
	if d.Size > maxAvatarBytes {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(d.Body, maxAvatarBytes+1))
	if err != nil || len(data) > maxAvatarBytes || d.Size > 0 && int64(len(data)) != d.Size {
		return nil
	}
	var cfg image.Config
	var pic image.Image
	media := http.DetectContentType(data)
	switch media {
	case "image/png", "image/jpeg", "image/gif":
		cfg, _, err = image.DecodeConfig(bytes.NewReader(data))
	case "image/webp":
		cfg, err = webp.DecodeConfig(bytes.NewReader(data))
	default:
		return nil
	}
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 2048 || cfg.Height > 2048 {
		return nil
	}
	if media == "image/webp" {
		pic, err = webp.Decode(bytes.NewReader(data))
	} else {
		pic, _, err = image.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return nil
	}
	b := pic.Bounds()
	side := min(b.Dx(), b.Dy())
	x, y := b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2
	r := min(side, avatarSide)
	thumb := image.NewRGBA(image.Rect(0, 0, r, r))
	draw.ApproxBiLinear.Scale(thumb, thumb.Bounds(), pic, image.Rect(x, y, x+side, y+side), draw.Src, nil)
	var buf bytes.Buffer
	if png.Encode(&buf, thumb) != nil {
		return nil
	}
	return buf.Bytes()
}
