package handlers

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/binary141/avenue/audit"
)

// fakeAuditor records events in memory. onRecord, when set, runs for each
// call and may fail or panic, to exercise the background writer's error paths.
type fakeAuditor struct {
	mu       sync.Mutex
	events   []audit.Event
	calls    int
	onRecord func(call int) error

	// listEvents is returned by List, and lastFilter records the filter it got.
	listEvents []audit.Event
	lastFilter audit.Filter
}

func (f *fakeAuditor) Record(_ context.Context, event audit.Event) error {
	f.mu.Lock()
	f.calls++
	call := f.calls
	f.mu.Unlock()

	if f.onRecord != nil {
		if err := f.onRecord(call); err != nil {
			return err
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, event)
	return nil
}

func (f *fakeAuditor) List(_ context.Context, filter audit.Filter) ([]audit.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastFilter = filter
	return f.listEvents, nil
}

func (f *fakeAuditor) snapshot() []audit.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]audit.Event(nil), f.events...)
}

// waitForCalls polls until the fake has seen want calls, failing the test
// after a deadline. recordAudits returns before the write happens, so the
// test has to wait for it.
func waitForCalls(t *testing.T, f *fakeAuditor, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		f.mu.Lock()
		calls := f.calls
		f.mu.Unlock()
		if calls >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after 3s waiting for %d audit write(s); saw %d", want, calls)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRecordAuditsWritesEventsWithTime(t *testing.T) {
	t.Parallel()
	fake := &fakeAuditor{}
	s := &Server{audit: fake}

	s.recordAudits(
		audit.Event{Type: audit.FileDelete, UserID: 1},
		audit.Event{Type: audit.FileRestore, UserID: 1},
	)
	waitForCalls(t, fake, 2)

	events := fake.snapshot()
	if len(events) != 2 {
		t.Fatalf("recorded %d events, want 2", len(events))
	}
	for _, e := range events {
		if e.OccurredAt.IsZero() {
			t.Errorf("event %s has zero OccurredAt; recordAudits should stamp the time", e.Type)
		}
	}
}

func TestRecordAuditsContinuesAfterFailedWrite(t *testing.T) {
	t.Parallel()
	fake := &fakeAuditor{
		onRecord: func(call int) error {
			if call == 1 {
				return errors.New("database unavailable")
			}
			return nil
		},
	}
	s := &Server{audit: fake}

	s.recordAudits(
		audit.Event{Type: audit.FileDelete, UserID: 1},
		audit.Event{Type: audit.FileRestore, UserID: 1},
	)
	waitForCalls(t, fake, 2)

	events := fake.snapshot()
	if len(events) != 1 || events[0].Type != audit.FileRestore {
		t.Fatalf("recorded events = %+v, want only the second event after the first write failed", events)
	}
}

func TestRecordAuditsSurvivesPanic(t *testing.T) {
	t.Parallel()
	fake := &fakeAuditor{
		onRecord: func(call int) error {
			if call == 1 {
				panic("bad audit write")
			}
			return nil
		},
	}
	s := &Server{audit: fake}

	// The first write panics inside its goroutine. The recover there must
	// keep the process alive, so a later write still goes through.
	s.recordAudits(audit.Event{Type: audit.FileDelete, UserID: 1})
	waitForCalls(t, fake, 1)

	s.recordAudits(audit.Event{Type: audit.FileRestore, UserID: 1})
	waitForCalls(t, fake, 2)
}

func TestRecordAuditsWithoutAuditorDoesNotPanic(t *testing.T) {
	t.Parallel()
	s := &Server{}
	s.recordAudits(audit.Event{Type: audit.FileDelete, UserID: 1})
}
