package schedule

import (
	"context"
	"testing"
	"time"
)

func TestResumeAfterControlledIdle(t *testing.T) {
	delivered := make(chan Occurrence, 2)
	deliver := func(_ context.Context, v Occurrence) error { delivered <- v; return nil }
	s, now := fixture(t, deliver)
	due := now.Add(time.Minute)
	plan := mustCreate(t, s, once(due))
	if _, ok, err := s.TrySuspend(t.Context(), func() bool { return false }); err != nil || ok {
		t.Fatalf("busy %t %v", ok, err)
	}
	if at, ok, err := s.TrySuspend(t.Context(), func() bool { return true }); err != nil || !ok || !at.Equal(due) {
		t.Fatalf("suspend %v %t %v", at, ok, err)
	}
	s2 := New(s.store, deliver, nil, nil)
	s2.now = func() time.Time { return due.Add(time.Second) }
	if _, ok, err := s2.TrySuspend(t.Context(), func() bool { return true }); err != nil || ok {
		t.Fatalf("suspended with due work %t %v", ok, err)
	}
	if err := s2.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer s2.Close(context.Background())
	select {
	case v := <-delivered:
		if v.ScheduleID != plan.ID || !v.ScheduledAt.Equal(due) {
			t.Fatalf("unexpected %+v", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("due occurrence skipped")
	}
	if err := s2.Step(t.Context(), s2.now()); err != nil {
		t.Fatal(err)
	}
	if len(delivered) != 0 {
		t.Fatal("double delivery")
	}
}
