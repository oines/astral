//go:build !daemon

package host

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConditionalDirectoryIsPrivateAndScoped(t *testing.T) {
	for _, p := range []string{"sessions", "computers"} {
		t.Run(p, func(t *testing.T) {
			c := Config{Directory: t.TempDir(), Services: Services{Computers: true}, HTTP: HTTP{Authorize: owner, Routes: Routes{Sessions: true, Computers: true, Attachments: true}}}
			w := openWorkspace(t, c)
			read := func(tag string, status int) string {
				t.Helper()
				r := httptest.NewRequest("GET", "/api/v1/"+p, nil)
				r.Header.Set("If-None-Match", tag)
				out := httptest.NewRecorder()
				w.ServeHTTP(out, r)
				if out.Code != status || status == http.StatusNotModified && out.Body.Len() != 0 {
					t.Fatalf("got %d, want %d, %s", out.Code, status, out.Body.String())
				}
				return out.Header().Get("ETag")
			}
			tag := read("", 200)
			if tag == "" || read(tag, 304) != tag {
				t.Fatal("missing cache tag")
			}
			if p == "sessions" {
				if _, err := w.CreateBot(t.Context(), Bot{Name: "updated"}); err != nil {
					t.Fatal(err)
				}
			} else if _, err := w.RegisterComputer(t.Context(), ComputerRegistration{Name: "updated", ServerURL: "https://example.test"}); err != nil {
				t.Fatal(err)
			}
			updated := read(tag, 200)
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			w = openWorkspace(t, c)
			read(updated, 200)
			c.Directory = t.TempDir()
			c.HTTP.Authorize = nil
			w = openWorkspace(t, c)
			read(tag, 401)
		})
	}
}
