package channels

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/oines/astral/internal/persistence"
)

func TestBindingAvatarCacheAndRevocation(t *testing.T) {
	f := newAvatarFixture(t)
	ctx := f.p.Context
	binding, err := f.s.Bind(ctx, f.chat.ID, f.p.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	scoped := persistence.WithSessionScope(ctx, f.account.AgentID, f.p.Session.ID)
	if _, err := f.s.BindingAvatar(scoped, binding.ID); err == nil || f.media != 0 {
		t.Fatal("execution binding used Owner avatar route")
	}
	results := make(chan []byte, 8)
	for range cap(results) {
		go func() {
			data, err := f.s.BindingAvatar(ctx, binding.ID)
			if err != nil {
				t.Error(err)
			}
			results <- data
		}()
	}
	for range cap(results) {
		if _, err := png.Decode(bytes.NewReader(<-results)); err != nil {
			t.Fatal(err)
		}
	}
	if f.media != 1 {
		t.Fatalf("made %d requests for one binding", f.media)
	}
	f.account.Name = "renamed"
	if err := f.p.Store.Save(ctx, "connections", &f.account.Meta, &f.account); err != nil {
		t.Fatal(err)
	}
	f.onGet = func() {
		f.account.Enabled = false
		if err := f.p.Store.Save(ctx, "connections", &f.account.Meta, &f.account); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := f.s.BindingAvatar(ctx, binding.ID); err == nil || data != nil || f.media != 2 {
		t.Fatal("an old or in-flight thumbnail survived an account change")
	}
	if data, err := f.s.BindingAvatar(ctx, binding.ID); err == nil || data != nil || f.media != 2 {
		t.Fatal("disabled account contacted avatar service")
	}
}

func TestBindingAvatarBrieflyCachesMissingPhoto(t *testing.T) {
	f := newAvatarFixture(t)
	ctx := f.p.Context
	binding, err := f.s.Bind(ctx, f.chat.ID, f.p.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.status = http.StatusNotFound
	for range 2 {
		if data, err := f.s.BindingAvatar(ctx, binding.ID); err != nil || data != nil {
			t.Fatalf("missing avatar: %v %v", data, err)
		}
	}
	if f.media != 1 {
		t.Fatal("retried a missing avatar immediately")
	}
	for key, entry := range f.s.avatars.entries {
		entry.expires = time.Now().Add(-time.Second)
		f.s.avatars.entries[key] = entry
	}
	f.status = http.StatusOK
	if data, err := f.s.BindingAvatar(ctx, binding.ID); err != nil || data == nil || f.media != 2 {
		t.Fatalf("expired negative entry did not retry: %v", err)
	}
}

func TestChatThumbnailValidatesAndCrops(t *testing.T) {
	photo := func(w, h int) []byte {
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	download := func(data []byte) Download {
		return Download{Body: io.NopCloser(bytes.NewReader(data)), Size: -1}
	}
	large := photo(180, 110)
	out, err := png.Decode(bytes.NewReader(chatThumbnail(download(large))))
	if err != nil || out.Bounds() != image.Rect(0, 0, 64, 64) {
		t.Fatalf("expected 64px PNG: %v", err)
	}
	incomplete := download(large)
	incomplete.Size = int64(len(large) + 2)
	for _, bad := range []Download{incomplete, download(large[:len(large)/2]), download(photo(1, 2049)),
		download(bytes.Repeat([]byte{1}, maxAvatarBytes+1)), download([]byte("<svg></svg>"))} {
		if chatThumbnail(bad) != nil {
			t.Fatal("invalid image was published")
		}
	}
}

func TestChatAvatarRejectsUnexpectedSources(t *testing.T) {
	client := &http.Client{Transport: avatarTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "pic.example.test" {
			t.Fatalf("untrusted source %s", r.URL.Host)
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://other.test/picture"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	for _, raw := range []string{"https://pic.example.test/avatar", "https://example.test@outside.test/pic", "https://me@example.test/pic", "https://example.test:8000/pic", "https://notexample.test/pic", "http://example.test/pic"} {
		if _, err := downloadChatAvatar(context.Background(), client, raw, "example.test"); err == nil {
			t.Fatalf("unexpected source accepted: %s", raw)
		}
	}
}
