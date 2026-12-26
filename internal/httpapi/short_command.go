package httpapi

import (
	"crypto/rand"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/githubrelease"
	"github.com/oines/astral/internal/serviceurl"
)

type ShortCommandInput struct {
	Token       string `json:"token"`
	ServerURL   string `json:"server_url"`
	GitHubProxy string `json:"github_proxy,omitempty"`
}

type ShortCommand struct {
	Code              string    `json:"code"`
	Command           string    `json:"command"`
	PowerShellCommand string    `json:"powershell_command"`
	ExpiresAt         time.Time `json:"expires_at"`
}

type EnrollmentStatus struct {
	domain.Enrollment
	ShortCommandState string `json:"short_command_state,omitempty" enum:"waiting,claimed,expired"`
}

// The URL is typed unquoted in two shells. Allow plain HTTPS origins and
// simple reverse proxy prefixes only. Other URLs keep the full commands.
var shortCommandAddress = regexp.MustCompile(`^https://([a-zA-Z0-9._-]+|\[[a-fA-F0-9:]+\])(:[0-9]+)?(/[a-zA-Z0-9._~-]+)*$`)

func (a *API) createEnrollmentShortCommand(r *http.Request, input ShortCommandInput) (ShortCommand, error) {
	base := strings.TrimRight(input.ServerURL, "/")
	if !shortCommandAddress.MatchString(base) || serviceurl.Validate(base) != nil {
		return ShortCommand{}, domain.Invalid("Use a simple HTTPS Server address for short commands.")
	}
	u, _ := url.Parse(base)
	origin := "https://" + strings.TrimSuffix(strings.ToLower(u.Host), ":443")
	proxy, err := githubrelease.NormalizeProxy(input.GitHubProxy)
	if err != nil {
		return ShortCommand{}, domain.Invalid(err.Error())
	}
	result, err := a.Config.Harness.Hub.InstallerForEnrollment(r.Context(), r.PathValue("id"), input.Token, base, proxy)
	if err != nil {
		return ShortCommand{}, err
	}
	e := result.Enrollment
	expiry := time.Now().UTC().Add(10 * time.Minute)
	if e.ExpiresAt.Before(expiry) {
		expiry = e.ExpiresAt
	}
	code := a.shortCommands.issue(&shortCommandEntry{
		id: e.ID, origin: origin, expires: expiry, shell: result.Command, powershell: result.PowerShellCommand,
	}, e.ExpiresAt)
	shellURL := base + "/s/" + code
	if strings.Contains(u.Host, "[") { // IPv6 brackets are glob characters in zsh.
		shellURL = "'" + shellURL + "'"
	}
	return ShortCommand{Code: code, ExpiresAt: expiry,
		Command:           "curl -f " + shellURL + "|sh",
		PowerShellCommand: "irm " + base + "/w/" + code + "|iex",
	}, nil
}

// One code covers both platforms. Keep just the status for the owner's
// enrollment poll once the code is consumed. No script is persisted.
type shortCommandEntry struct {
	id, origin, shell, powershell string
	expires                       time.Time
	claimed                       bool
	cleanup                       *time.Timer
}

type shortCommandStore struct {
	mu      sync.Mutex
	entries map[string]*shortCommandEntry
}

func (s *shortCommandStore) issue(entry *shortCommandEntry, deadline time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[string]*shortCommandEntry)
	}
	// rand.Text uses base32 (no 0/1). Also omit letters easily confused
	// with those digits when reading a short command off another screen.
	var code string
	for {
		code = strings.ToLower(rand.Text()[:6])
		if !strings.ContainsAny(code, "ilo") && s.entries[code] == nil {
			break
		}
	}
	for old, e := range s.entries {
		if e.id == entry.id {
			e.cleanup.Stop()
			delete(s.entries, old)
		}
	}
	s.entries[code] = entry
	entry.cleanup = time.AfterFunc(time.Until(entry.expires), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.entries[code] != entry {
			return
		}
		entry.shell, entry.powershell = "", ""
		if remaining := time.Until(deadline); remaining > 0 {
			entry.cleanup.Reset(remaining)
			return
		}
		delete(s.entries, code)
	})
	return code
}

func (s *shortCommandStore) state(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if e.id == id {
			if e.claimed {
				return "claimed"
			}
			if !time.Now().Before(e.expires) {
				return "expired"
			}
			return "waiting"
		}
	}
	return ""
}

func (s *shortCommandStore) claim(code, origin string, windows bool) (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[code]
	if e == nil || e.origin != origin || e.claimed || !time.Now().Before(e.expires) {
		return "", ""
	}
	command := e.shell
	if windows {
		command = e.powershell
	}
	e.shell, e.powershell, e.claimed = "", "", true
	return e.id, command
}

// ServeShortCommand is reachable without an Owner cookie on the Computer
// listener. Only a GET from the selected HTTPS origin can claim the script.
func (a *API) ServeShortCommand(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodGet || r.URL.RawQuery != "" || r.Header.Get("Origin") != "" {
		http.NotFound(w, r)
		return
	}
	id, cmd := a.shortCommands.claim(r.PathValue("code"), a.Config.RequestOrigin(r), strings.HasPrefix(r.URL.Path, "/w/"))
	var e domain.Enrollment
	if id == "" || a.Config.Harness.Store.Get(r.Context(), "enrollments", id, &e) != nil || e.State != "waiting" || !time.Now().Before(e.ExpiresAt) {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write([]byte(cmd + "\n"))
}
