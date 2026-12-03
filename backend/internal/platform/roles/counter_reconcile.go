package roles

import (
	"context"
	"errors"
	"log/slog"
	"time"

	schedulepostgres "github.com/jooservices/xflickr/internal/schedule/adapters/postgres"
)

const (
	counterReconcileInterval      = time.Hour
	counterReconcileRetryInterval = time.Minute
)

type queueCounterReconciler interface {
	Reconcile(context.Context) (schedulepostgres.CounterDrift, error)
}

func startQueueCounterReconcile(ctx context.Context, reconciler queueCounterReconciler, logger *slog.Logger) func() {
	workCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, err := reconciler.Reconcile(workCtx)
			if err != nil && !errors.Is(err, schedulepostgres.ErrCounterReconcileBusy) && workCtx.Err() == nil {
				logger.WarnContext(workCtx, "queue counter reconciliation failed", "error", err)
			}
			timer := time.NewTimer(counterReconcileDelay(err))
			select {
			case <-workCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func counterReconcileDelay(err error) time.Duration {
	if err != nil {
		return counterReconcileRetryInterval
	}
	return counterReconcileInterval
}
