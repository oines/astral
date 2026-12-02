package channels

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/testkit"
)

type stoppedModelTransport func(*http.Request) (*http.Response, error)

func (f stoppedModelTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBindingChangesDoNotWaitForAnotherChatToStop(t *testing.T) {
	for _, slowOperation := range []string{"rebind", "unbind"} {
		t.Run(slowOperation, func(t *testing.T) {
			bot := newBot(t)
			p := testkit.New(t, 0, func(context.Context, int, map[string]any) any { return testkit.Text("Done") })
			s := New(p.Store, p.Harness)
			account := bot.connection(t, s, p.Agent.ID)
			slow := createBinding(t, p, s, account, "-100", "")
			fast := createBinding(t, p, s, account, "-200", "")
			replacement, err := p.Harness.CreateSession(p.Context, p.Agent.ID, "Replacement for slow chat")
			if err != nil {
				t.Fatal(err)
			}
			entered, stopping, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			start := sync.OnceFunc(func() { close(entered) })
			stop := sync.OnceFunc(func() { close(stopping) })
			p.Harness.Models.HTTPClient.Transport = stoppedModelTransport(func(r *http.Request) (*http.Response, error) {
				start()
				<-r.Context().Done()
				stop()
				// Hold the request at the cancellation boundary until the
				// independent chat has completed its binding changes.
				<-release
				return nil, r.Context().Err()
			})
			ctx, cancel := context.WithTimeout(p.Context, 5*time.Second)
			defer cancel()
			if _, err := p.Harness.Submit(p.Context, slow.SessionID, harness.InputRequest{ID: "model-cancellation-gate", Text: "Start a model request before changing the binding."}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("slow session never entered its model request")
			}
			var operations sync.WaitGroup
			t.Cleanup(operations.Wait)
			slowDone := make(chan error, 1)
			operations.Go(func() {
				if slowOperation == "unbind" {
					slowDone <- s.Unbind(ctx, slow.ID, slow.Revision)
					return
				}
				_, err := s.Bind(ctx, slow.ConversationID, replacement.ID)
				slowDone <- err
			})
			select {
			case <-stopping:
			case err := <-slowDone:
				t.Fatalf("slow binding change exited before cancellation: %v", err)
			case <-ctx.Done():
				t.Fatal("slow binding change never asked the session to stop")
			}
			fastDone := make(chan error, 1)
			operations.Go(func() {
				if err := s.Unbind(ctx, fast.ID, fast.Revision); err != nil {
					fastDone <- err
					return
				}
				_, err := s.Bind(ctx, fast.ConversationID, p.Session.ID)
				fastDone <- err
			})
			select {
			case err := <-fastDone:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("independent chat waited for the slow session to stop")
			}
			active, err := s.activeBinding(ctx, fast.ConversationID)
			if err != nil || active.SessionID != p.Session.ID || active.ID == fast.ID {
				t.Fatalf("independent chat did not commit its new binding: %+v %v", active, err)
			}
			unblock()
			select {
			case err := <-slowDone:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("slow binding change did not finish after the session stopped")
			}
		})
	}
}

type limitedOutboxAdapter struct {
	Adapter
	account domain.Connection
	send    func(context.Context, Send) (Receipt, error)
}

func (a limitedOutboxAdapter) Validate(ctx context.Context) (Identity, error) {
	identity, err := a.Adapter.Validate(ctx)
	identity.ID = a.account.Name
	return identity, err
}

func (a limitedOutboxAdapter) Send(ctx context.Context, send Send) (Receipt, error) {
	return a.send(ctx, send)
}

func TestOutboxSaturatedAccountLeavesSlotsForOtherAccounts(t *testing.T) {
	bot := newBot(t)
	p := testkit.New(t, 0, func(context.Context, int, map[string]any) any { return nil })
	s := New(p.Store, p.Harness)
	slowStarted, fastStarted := make(chan string, maxOutboxSendsPerConnection+1), make(chan struct{}, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer func() { unblock(); s.workers.Wait() }()
	const fastAccountName = "Independent account"
	s.Registry["telegram.bot"] = func(c domain.Connection, token string, client *http.Client) (Adapter, error) {
		base, err := NewTelegram(c, token, client)
		return limitedOutboxAdapter{Adapter: base, account: c, send: func(ctx context.Context, request Send) (Receipt, error) {
			if c.Name == fastAccountName {
				fastStarted <- struct{}{}
			} else {
				slowStarted <- request.Target.ExternalID
				select {
				case <-ctx.Done():
					return Receipt{}, ctx.Err()
				case <-release:
				}
			}
			return Receipt{MessageIDs: []string{"accepted-" + request.Target.ExternalID}}, nil
		}}, err
	}
	slow := bot.connection(t, s, p.Agent.ID)
	slow.AccessMode = "all"
	if err := s.SaveConnection(p.Context, &slow, nil); err != nil {
		t.Fatal(err)
	}
	fast := domain.Connection{Name: fastAccountName, AgentID: p.Agent.ID, Adapter: slow.Adapter, Enabled: true, AccessMode: "all", Config: slow.Config}
	token := "test-token"
	if err := s.SaveConnection(p.Context, &fast, &token); err != nil {
		t.Fatal(err)
	}
	enqueue := func(account domain.Connection, id string) domain.Outbox {
		t.Helper()
		chat, err := s.ResolveConversation(p.Context, account.ID, id, "")
		if err != nil {
			t.Fatal(err)
		}
		receipts, err := s.Enqueue(p.Context, p.Agent.ID, p.Session.ID, SendRequest{IntentID: "message-" + id, ConversationID: chat.ID, Text: "Queued independently."})
		if err != nil || len(receipts) != 1 {
			t.Fatalf("enqueue %s: count=%d err=%v", id, len(receipts), err)
		}
		return receipts[0]
	}
	var receipts []domain.Outbox
	for i := range maxOutboxSendsPerConnection + 1 {
		receipts = append(receipts, enqueue(slow, fmt.Sprintf("-%d", 100+i)))
	}
	receipts = append(receipts, enqueue(fast, "-200"))
	ctx, cancel := context.WithTimeout(p.Context, 5*time.Second)
	defer cancel()
	s.ctx = ctx
	if !s.dispatchPending() {
		t.Fatal("pending work did not retain the periodic retry")
	}
	for range maxOutboxSendsPerConnection {
		select {
		case <-slowStarted:
		case <-ctx.Done():
			t.Fatal("slow account did not occupy all of its slots")
		}
	}
	select {
	case <-fastStarted:
	case <-ctx.Done():
		t.Fatal("independent account waited for the slow account")
	}
	var overflow domain.Outbox
	overflowID := receipts[maxOutboxSendsPerConnection].ID
	if err := p.Store.Get(ctx, "outbox", overflowID, &overflow); err != nil || overflow.Status != "pending" {
		t.Fatalf("account admitted more than %d sends: status=%s err=%v", maxOutboxSendsPerConnection, overflow.Status, err)
	}
	unblock()
	s.workers.Wait()
	s.dispatchPending()
	s.workers.Wait()
	for _, receipt := range receipts {
		var confirmed domain.Outbox
		if err := p.Store.Get(ctx, "outbox", receipt.ID, &confirmed); err != nil || confirmed.Status != "accepted" {
			t.Fatalf("send %s did not complete: status=%s err=%v", receipt.ID, confirmed.Status, err)
		}
	}
}
