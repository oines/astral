package computers_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/oines/astral/host/schema"
)

func TestComputerUseResumesOnlyThePreparedGrant(t *testing.T) {
	s := fixture(t, 1)
	h := s.hub
	b := s.bind(t, 0)
	var acquired, released atomic.Int32
	done := make(chan struct{}, 4)
	h.AcquireComputer = func(_ context.Context, scope schema.ComputerScope) (func(), error) {
		if scope.BotID != b.AgentID || scope.ComputerID != b.ComputerID || scope.SessionID != b.SessionID {
			t.Fatal(scope)
		}
		acquired.Add(1)
		return func() { released.Add(1); done <- struct{}{} }, nil
	}
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	b, release, err := h.Acquire(ctx, b.AgentID, b.SessionID, b.ComputerID, b.CWD)
	if err != nil {
		t.Fatal(err)
	}
	h.PrepareToolUse(ctx, "prepared", release)
	cancel()
	select {
	case <-done:
	case <-s.ctx.Done():
		t.Fatal("prepared tool retained its acquisition")
	}
	// Core may have saved the binding before the original Run failed.
	if err = h.StartToolUse(s.ctx, "prepared", b); err != nil {
		t.Fatal(err)
	}
	if acquired.Load() != 2 || released.Load() != 1 {
		t.Fatal("prepared grant was not reacquired")
	}
	h.FinishToolUse("prepared")
	h.FinishToolUse("prepared")
	if released.Load() != 2 {
		t.Fatal("unbalanced releases")
	}
	h.ForgetSessionGrants(b.SessionID)
	if err = h.StartToolUse(s.ctx, "expired", b); err == nil || acquired.Load() != 2 {
		t.Fatal("expired execution target was reacquired")
	}
}

func TestComputerUseRechecksAuthorizationAfterPreparation(t *testing.T) {
	s := fixture(t, 1)
	b := s.bind(t, 0)
	var calls, releases int
	s.hub.AcquireComputer = func(context.Context, schema.ComputerScope) (func(), error) {
		calls++
		s.agent.AllowedComputers = nil
		if err := s.store.Save(s.ctx, "agents", &s.agent.Meta, &s.agent); err != nil {
			t.Fatal(err)
		}
		return func() { releases++ }, nil
	}
	for range 2 {
		if _, _, err := s.hub.Acquire(s.ctx, b.AgentID, b.SessionID, b.ComputerID, ""); err == nil {
			t.Fatal("revoked access succeeded")
		}
	}
	if calls != 1 || releases != 1 {
		t.Fatalf("calls=%d releases=%d", calls, releases)
	}
}
