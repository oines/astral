package httpapi

import (
	"context"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/messages"
	"github.com/oines/astral/internal/testkit"
)

func TestPendingOwnerQueueSnapshotLiveAndReconnect(t *testing.T) {
	p := testkit.New(t, 0, func(context.Context, int, map[string]any) any { return testkit.Text("Unexpected run.") })
	_, server := apiFixture(t, p)
	id := p.Session.ID
	if err := p.Harness.WithSession(p.Context, id, func(session *core.Session) error {
		_, err := session.Steer(p.Context, core.Input{ID: "wake", Message: messages.ExternalTrigger("wake", "batch")})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	stream, snapshot := openInvalidationStream(t, p, server)
	if !snapshot.View.CanContinue || len(snapshot.View.Pending) != 0 {
		t.Fatalf("internal wake appeared as a user message or lost continuation: %+v", snapshot.View)
	}
	if err := p.Harness.WithSession(p.Context, id, func(session *core.Session) error {
		_, err := session.FollowUp(p.Context, core.Input{ID: "web", Message: messages.Web("web", "Check the patch", "Owner", time.Now(), nil)})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ownerOnly := func(view harness.View) bool {
		return len(view.Pending) == 1 && view.Pending[0].ID == "web" && view.Pending[0].Metadata.DisplayText == "Check the patch"
	}
	stream.view(t, p.Context, "queued owner message", ownerOnly)
	stream.cancel()
	next, snapshot := openInvalidationStream(t, p, server)
	if !ownerOnly(snapshot.View) {
		t.Fatalf("wrong queue after reconnect: %+v", snapshot.View.Pending)
	}
	if err := p.Harness.RemovePending(p.Context, id, "web"); err != nil {
		t.Fatal(err)
	}
	next.view(t, p.Context, "owner queue cleared without consuming wake", func(view harness.View) bool {
		return len(view.Pending) == 0 && view.CanContinue
	})
}
