//go:build !daemon

package host

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oines/astral/internal/computers"
	"github.com/oines/astral/internal/domain"
)

func TestTrustedComputerRegistration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	server := httptest.NewUnstartedServer(nil)
	w := openWorkspace(t, Config{Directory: t.TempDir(), Services: Services{Computers: true}, HTTP: HTTP{
		PublicURL: "http://" + server.Listener.Addr().String(), Authorize: owner, Routes: Routes{ComputerTunnel: true},
	}})
	server.Config.Handler = w
	server.Start()
	defer server.Close()
	// The Go app controls pairing and registration without exposing owner routes.
	for _, path := range []string{"/computers", "/computers/enrollments"} {
		response := httptest.NewRecorder()
		w.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1"+path, nil))
		if response.Code != http.StatusNotFound {
			t.Fatalf("owner route %s unexpectedly active: %d", path, response.Code)
		}
	}
	credentials, err := w.RegisterComputer(ctx, ComputerRegistration{Name: "private", Container: true, OS: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	id := credentials.ComputerID
	before, err := w.GetComputer(ctx, id)
	if err != nil || before.Online || before.BootID != "" || before.Name != "private" || before.OS != "linux" || before.Kind != "container" || !before.ComputerAPIDisabled {
		t.Fatalf("expected offline registration: %+v, %v", before, err)
	}
	bot, err := w.CreateBot(ctx, Bot{Name: "bot", AllowedComputers: []string{id}, DefaultComputerID: id})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.DeleteComputer(ctx, id, before.Revision); err == nil {
		t.Fatal("deleted an unrevoked registration")
	}
	wrong := credentials
	wrong.Token += "-invalid"
	if _, err := computers.RemoteStatus(ctx, wrong); err == nil {
		t.Fatal("accepted invalid credentials")
	}
	waits := make(chan error, 2)
	for range cap(waits) {
		go func() { waits <- w.WaitComputer(ctx, id) }()
	}
	d, err := computers.NewDaemon(t.TempDir(), credentials)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(context.Background()) }()
	done := make(chan error, 1)
	go func() { done <- d.Connect(ctx) }()
	for range cap(waits) {
		select {
		case err := <-done:
			t.Fatalf("Daemon disconnected before readiness: %v", err)
		case err := <-waits:
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.WaitComputer(ctx, id); err != nil {
		t.Fatal(err)
	}
	all, err := w.ListComputers(ctx)
	if err != nil || len(all) != 1 || all[0].ID != id || !all[0].Online || all[0].BootID != d.Hello.BootID || all[0].Name != before.Name || all[0].OS != d.Hello.OS {
		t.Fatalf("bad live Computer: %+v, %v", all, err)
	}
	wire, err := json.Marshal(all)
	if err != nil || strings.Contains(string(wire), credentials.Token) {
		t.Fatal("invalid Computer view")
	}
	if err := w.RevokeComputer(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := w.WaitComputer(ctx, id); err == nil || ctx.Err() != nil {
		t.Fatalf("expected prompt failure after revocation: %v", err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("revocation did not terminate the tunnel")
	}
	c, err := w.GetComputer(ctx, id)
	if err != nil || !c.Revoked || c.Online {
		t.Fatal("registration still available", err)
	}
	if err := w.DeleteComputer(ctx, id, c.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := w.GetComputer(ctx, id); !domain.IsMissing(err) {
		t.Fatalf("registration not deleted: %v", err)
	}
	var saved domain.Agent
	if err := w.runtime.Store.Get(ctx, "agents", bot.ID, &saved); err != nil || len(saved.AllowedComputers) != 0 || saved.DefaultComputerID != "" {
		t.Fatalf("deletion retained Bot access: %v", err)
	}
}

func TestTrustedComputerEnrollment(t *testing.T) {
	ctx := t.Context()
	w := openWorkspace(t, Config{Directory: t.TempDir(), Services: Services{Computers: true}, HTTP: HTTP{
		Routes: Routes{ComputerTunnel: true},
	}})
	server := httptest.NewServer(w)
	defer server.Close()
	pairing, err := w.EnrollComputer(ctx, ComputerEnrollment{ServerURL: server.URL, EnableComputerAPI: true})
	if err != nil {
		t.Fatal(err)
	}
	e, err := w.GetComputerEnrollment(ctx, pairing.EnrollmentID)
	if err != nil || e.State != "waiting" || e.ComputerID != "" {
		t.Fatal("expected pending enrollment", err)
	}
	d, err := computers.NewDaemon(t.TempDir(), ComputerCredentials{ServerURL: pairing.ServerURL})
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := computers.RegisterRemote(ctx, pairing.ServerURL, pairing.ServerPin, pairing.EnrollmentID, pairing.Token, d.Hello)
	if err != nil {
		t.Fatal(err)
	}
	e, err = w.GetComputerEnrollment(ctx, pairing.EnrollmentID)
	if err != nil || e.State != "registered" || e.ComputerID != credentials.ComputerID {
		t.Fatal("missing registered identity", err)
	}
	c, err := w.GetComputer(ctx, e.ComputerID)
	if err != nil || c.ComputerAPIDisabled || c.Online {
		t.Fatal("expected registered, disconnected Computer", err)
	}
	waitCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := w.WaitComputer(waitCtx, c.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected caller cancellation, got %v", err)
	}
	result := make(chan error, 1)
	go func() { result <- w.WaitComputer(ctx, c.ID) }()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err == nil {
		t.Fatal("workspace close did not stop a pending wait")
	}
}

func TestComputerRegistrationValidation(t *testing.T) {
	ctx := t.Context()
	disabled := openWorkspace(t, Config{Directory: t.TempDir()})
	if _, err := disabled.RegisterComputer(ctx, ComputerRegistration{Name: "x", ServerURL: "https://example.org"}); err == nil {
		t.Fatal("disabled Computer service issued credentials")
	}
	w := openWorkspace(t, Config{Directory: t.TempDir(), Services: Services{Computers: true}})
	for _, input := range []ComputerRegistration{
		{Name: "x", ServerURL: "http://"},
		{Name: " ", ServerURL: "https://example.org"},
		{Name: "x", ServerURL: "https://example.org", OS: "unknown"},
	} {
		if c, err := w.RegisterComputer(ctx, input); err == nil || c.Token != "" {
			t.Fatal("invalid registration issued credentials")
		}
	}
	if all, err := w.ListComputers(ctx); err != nil || len(all) != 0 {
		t.Fatalf("invalid registration persisted: %+v %v", all, err)
	}
}
