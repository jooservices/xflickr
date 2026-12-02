package roles

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	schedulepostgres "github.com/jooservices/xflickr/internal/schedule/adapters/postgres"
)

type blockingCounterReconciler struct {
	started chan struct{}
	once    sync.Once
}

func (r *blockingCounterReconciler) Reconcile(ctx context.Context) (schedulepostgres.CounterDrift, error) {
	r.once.Do(func() { close(r.started) })
	<-ctx.Done()
	return schedulepostgres.CounterDrift{}, ctx.Err()
}

func TestQueueCounterReconcileStopsBeforeDatabaseClose(t *testing.T) {
	reconciler := &blockingCounterReconciler{started: make(chan struct{})}
	stop := startQueueCounterReconcile(t.Context(), reconciler, slog.Default())
	select {
	case <-reconciler.started:
	case <-time.After(time.Second):
		stop()
		t.Fatal("counter reconciliation did not start")
	}
	finished := make(chan struct{})
	go func() { stop(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("counter reconciliation did not stop on cancellation")
	}
}

func TestCounterReconcileRetriesFailuresSooner(t *testing.T) {
	if got := counterReconcileDelay(context.DeadlineExceeded); got != time.Minute {
		t.Fatalf("failure retry = %s, want 1m", got)
	}
	if got := counterReconcileDelay(nil); got != time.Hour {
		t.Fatalf("successful interval = %s, want 1h", got)
	}
}
