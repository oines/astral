package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/oines/astral/internal/testkit"
)

func TestAttachmentHostStreamLimit(t *testing.T) {
	p := testkit.New(t, 1, func(context.Context, int, map[string]any) any { return testkit.Text("unused") })
	api, _ := apiFixture(t, p)
	path := "/api/v1/sessions/" + p.Session.ID + "/attachments?name=sample.bin"
	const limit = 1 << 20
	payload := strings.Repeat("a", limit)
	dir := filepath.Join(p.Daemons[0].Root, "agents", p.Agent.ID, "home", ".astral", "attachments")
	upload := func(body io.Reader, length int64) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(p.Context, http.MethodPost, path, body)
		r.ContentLength = length
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Authorization", "Desktop desktop-test-key")
		w := httptest.NewRecorder()
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		api.ServeHTTP(w, r)
		return w
	}
	w := upload(strings.NewReader(payload), -1)
	var saved UploadedAttachment
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &saved) != nil || saved.File.Size != limit {
		t.Fatalf("exact boundary: %d %s", w.Code, w.Body.String())
	}
	if raw, err := os.ReadFile(saved.File.Path); err != nil || string(raw) != payload {
		t.Fatalf("incomplete file at boundary: %d bytes, err=%v", len(raw), err)
	}
	for _, tc := range []struct {
		name    string
		body    io.Reader
		length  int64
		status  int
		message string
	}{
		{"chunked overflow", strings.NewReader(payload + "!"), -1, http.StatusRequestEntityTooLarge, "1 MiB"},
		{"interrupted", io.MultiReader(strings.NewReader(payload[:limit/2]), iotest.ErrReader(io.ErrUnexpectedEOF)), limit, http.StatusBadRequest, "interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := upload(tc.body, tc.length)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.message) {
				t.Fatalf("got %d %s", w.Code, w.Body.String())
			}
			if refs, err := p.Store.List(p.Context, "files"); err != nil || len(refs) != 1 {
				t.Fatalf("upload left an incomplete reference: count=%d err=%v", len(refs), err)
			}
			// The daemon receives cancellation asynchronously over its tunnel.
			testkit.Await(t, p.Context, func() bool {
				entries, err := os.ReadDir(dir)
				return err == nil && len(entries) == 1 && entries[0].Name() == filepath.Base(filepath.Dir(saved.File.Path))
			})
		})
	}
}
