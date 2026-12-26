package platform

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/oines/astral/internal/computers"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/httpapi"
)

func TestComputerShortCommand(t *testing.T) {
	const host, base = "astral.example", "https://astral.example"
	const proxy = "192.0.2.1:443"
	ctx := t.Context()
	root := t.TempDir()
	s, err := newAuthenticatedTestServer(Config{
		Listen: "127.0.0.1:0", NoLocal: true, PublicURLs: []string{base}, TrustedProxies: []string{"192.0.2.1"},
		DataDirectory: filepath.Join(root, "server"), ComputerDirectory: filepath.Join(root, "computers"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	session := domain.Session{Meta: domain.Meta{ID: domain.ID("session")}, AgentID: domain.ID("agent")}
	if err := s.Store.Save(ctx, "sessions", &session.Meta, &session); err != nil {
		t.Fatal(err)
	}
	// Only the short command is public, even when the proxy terminates HTTPS.
	fetch := func(method, peer, hostname, proto, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+hostname+path, nil)
		r.RemoteAddr = peer
		r.Header.Set("X-Forwarded-Proto", proto)
		w := httptest.NewRecorder()
		s.HTTP.Handler.ServeHTTP(w, r)
		return w
	}
	if w := fetch("GET", proxy, host, "https", "/api/v1/bootstrap"); w.Code != 404 {
		t.Fatalf("remote management exposed through proxy: %d", w.Code)
	}

	const path = "/api/v1/computers/enrollments"
	codePattern := regexp.MustCompile(`^[a-z0-9]{6}$`)
	for _, tc := range []struct {
		name, platform, mirror string
		input                  httpapi.EnrollmentInput
	}{
		{"permanent", "s", "", httpapi.EnrollmentInput{}},
		{"temporary", "w", "https://mirror.example/gh", httpapi.EnrollmentInput{Temporary: true, SessionID: session.ID}},
		{"container", "s", "https://mirror.example/gh", httpapi.EnrollmentInput{Container: true}},
		{"full command first", "", "", httpapi.EnrollmentInput{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.input.ServerURL = base
			var pair computers.EnrollmentResult
			if err := desktopJSON(ctx, "POST", s.URL+path, testDesktopToken, tc.input, &pair); err != nil {
				t.Fatal(err)
			}
			endpoint := s.URL + path + "/" + pair.Enrollment.ID
			issue := func(server, token, mirror string) (string, error) {
				t.Helper()
				input := httpapi.ShortCommandInput{ServerURL: server, Token: token, GitHubProxy: mirror}
				var link httpapi.ShortCommand
				start := time.Now()
				if err := desktopJSON(ctx, "POST", endpoint+"/short-command", testDesktopToken, input, &link); err != nil {
					return "", err
				}
				if !codePattern.MatchString(link.Code) ||
					link.Command != "curl -f "+base+"/s/"+link.Code+"|sh" || link.PowerShellCommand != "irm "+base+"/w/"+link.Code+"|iex" ||
					link.ExpiresAt.Before(start.Add(10*time.Minute-time.Second)) || link.ExpiresAt.After(time.Now().Add(10*time.Minute)) {
					t.Fatal("expected two short commands sharing one six-character code valid for ten minutes")
				}
				return link.Code, nil
			}
			checkState := func(want string) {
				t.Helper()
				var got httpapi.EnrollmentStatus
				if err := desktopJSON(ctx, "GET", endpoint, testDesktopToken, nil, &got); err != nil || got.State != "waiting" || got.ShortCommandState != want {
					t.Fatalf("want waiting/%s, got %s/%s (%v)", want, got.State, got.ShortCommandState, err)
				}
			}
			rejected := func(w *httptest.ResponseRecorder) {
				t.Helper()
				if w.Code < 400 || strings.Contains(w.Header().Get("Content-Type"), "text/html") ||
					strings.Contains(w.Body.String(), pair.Token) || strings.Contains(w.Body.String(), "install-computer") {
					t.Fatalf("expected rejection without script or SPA, got %d", w.Code)
				}
			}
			register := func() {
				t.Helper()
				hello := computers.Hello{BootID: "boot", Hostname: "machine", OS: "linux", Home: "/home/user", Shell: "/bin/sh"}
				if _, err := s.Hub.Register(ctx, pair.Enrollment.ID, computers.EnrollmentRequest{Token: pair.Token, Hello: hello}); err != nil {
					t.Fatalf("enrollment failed: %v", err)
				}
			}
			if tc.name == "permanent" {
				if w := fetch("POST", "127.0.0.1:8080", host, "http", path+"/"+pair.Enrollment.ID+"/short-command"); w.Code != 401 {
					t.Fatalf("expected Owner authentication before issuance, got %d", w.Code)
				}
				if _, err := issue("http://"+host, pair.Token, ""); err == nil {
					t.Fatal("issued a command over plain HTTP")
				}
				if _, err := issue(base, "wrong", ""); err == nil {
					t.Fatal("issued a command without the enrollment token")
				}
			}
			code, err := issue(base, pair.Token, "")
			if err != nil {
				t.Fatal(err)
			}
			if tc.platform == "" {
				register()
				rejected(fetch("GET", proxy, host, "https", "/s/"+code))
				return
			}
			if tc.mirror != "" {
				previous := code
				code, err = issue(base, pair.Token, tc.mirror)
				if err != nil {
					t.Fatal(err)
				}
				rejected(fetch("GET", proxy, host, "https", "/s/"+previous))
			}
			target := "/" + tc.platform + "/" + code
			rejected(fetch("GET", proxy, host, "http", target))
			rejected(fetch("GET", "192.0.2.2:443", host, "https", target))
			rejected(fetch("GET", proxy, "other.example", "https", target))
			if w := fetch("HEAD", proxy, host, "https", target); strings.Contains(w.Body.String(), pair.Token) {
				t.Fatal("HEAD returned an installer")
			}
			checkState("waiting")
			// Two simultaneous downloads must never both return the enrollment.
			second := make(chan *httptest.ResponseRecorder, 1)
			go func() { second <- fetch("GET", proxy, host, "https", target) }()
			w, other := fetch("GET", proxy, host, "https", target), <-second
			if other.Code == 200 {
				w, other = other, w
			}
			rejected(other)
			command := pair.Command
			if tc.platform == "w" {
				command = pair.PowerShellCommand
			}
			mirror := tc.mirror
			if mirror != "" {
				mirror += "/"
			}
			if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), command) ||
				!strings.Contains(strings.ReplaceAll(w.Body.String(), " ", ""), "ASTRAL_GITHUB_PROXY='"+mirror+"'") {
				t.Fatalf("expected the original installer with explicit download source, got %d", w.Code)
			}
			rejected(fetch("GET", proxy, host, "https", "/s/"+code))
			rejected(fetch("GET", proxy, host, "https", "/w/"+code))
			checkState("claimed")
			register()
		})
	}
}
