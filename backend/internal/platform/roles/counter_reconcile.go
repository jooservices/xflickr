package roles

import (
	"context"
	"errors"
	"log/slog"
	"time"

	schedulepostgres "github.com/jooservices/xflickr/internal/schedule/adapters/postgres"
)

const counterReconcileInterval = time.Hour

type queueCounterReconciler interface {
	Reconcile(context.Context) (schedulepostgres.CounterDrift, error)
}

func startQueueCounterReconcile(ctx context.Context, reconciler queueCounterReconciler, logger *slog.Logger) func() {
	workCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(counterReconcileInterval)
		defer ticker.Stop()
		for {
			_, err := reconciler.Reconcile(workCtx)
			if err != nil && !errors.Is(err, schedulepostgres.ErrCounterReconcileBusy) && workCtx.Err() == nil {
				logger.WarnContext(workCtx, "queue counter reconciliation failed", "error", err)
			}
			select {
			case <-workCtx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
