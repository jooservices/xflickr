// Package river samples River queue, worker heartbeat and outbox backlog metrics.
package river

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jooservices/xflickr/internal/platform/metrics/domain"
)

// Querier is the database surface this collector needs.
type Querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Collector reads River and outbox tables once per Collect call.
type Collector struct {
	Pool  Querier
	Clock domain.Clock
	Role  string
	Node  string
}

var _ domain.Collector = (*Collector)(nil)

// NewCollector validates dependencies.
func NewCollector(pool Querier, clock domain.Clock, role, node string) (*Collector, error) {
	if pool == nil {
		return nil, errors.New("metrics: river pool is required")
	}
	if clock == nil {
		return nil, errors.New("metrics: river clock is required")
	}
	return &Collector{Pool: pool, Clock: clock, Role: role, Node: node}, nil
}

// Name identifies the collector.
func (c *Collector) Name() string { return "river" }

// Collect samples queue depths, heartbeats and outbox lag.
func (c *Collector) Collect(ctx context.Context) ([]domain.Sample, error) {
	if ctx == nil {
		return nil, errors.New("metrics: river collect context is required")
	}
	now := c.Clock.Now()
	samples, err := c.queueSamples(ctx, now)
	if err != nil {
		return nil, err
	}
	heartbeat := domain.Sample{
		Name: domain.MetricQueueWorkerHeartbeat,
		Labels: map[string]string{
			"role":    c.Role,
			"node_id": c.Node,
		},
		At:    now,
		Value: 1,
	}
	samples = append(samples, heartbeat)
	outbox, err := c.outboxSamples(ctx, now)
	if err != nil {
		return nil, err
	}
	return append(samples, outbox...), nil
}

const queueSamplesSQL = `WITH state_counts AS (
    SELECT queue,sum(total) AS all_jobs,
           COALESCE(sum(total) FILTER (WHERE state='available'),0) AS available,
           COALESCE(sum(total) FILTER (WHERE state='running'),0) AS running,
           COALESCE(sum(total) FILTER (WHERE state='retryable'),0) AS retryable,
           COALESCE(sum(total) FILTER (WHERE state='discarded'),0) AS discarded
    FROM river_job_counters GROUP BY queue
), recent AS (
    SELECT queue,sum(total) AS completed
    FROM river_job_completion_buckets
    WHERE second_at>=date_trunc('second',$1::timestamptz)
    GROUP BY queue
), queues AS (
    SELECT queue FROM state_counts WHERE all_jobs>0
    UNION SELECT queue FROM recent WHERE completed>0
)
SELECT q.queue,COALESCE(s.available,0)::bigint,COALESCE(s.running,0)::bigint,
       COALESCE(s.retryable,0)::bigint,COALESCE(s.discarded,0)::bigint,
       COALESCE(r.completed,0)::bigint,
       extract(epoch FROM ($2::timestamptz - (
           SELECT min(created_at) FROM river_job
           WHERE queue=q.queue AND state='available')))
FROM queues q LEFT JOIN state_counts s USING(queue) LEFT JOIN recent r USING(queue)
ORDER BY q.queue`

func (c *Collector) queueSamples(ctx context.Context, now time.Time) ([]domain.Sample, error) {
	var initialized bool
	if err := c.Pool.QueryRow(ctx, `SELECT initialized FROM queue_counter_state WHERE id=TRUE`).Scan(&initialized); err != nil {
		return nil, fmt.Errorf("metrics: read queue counter state: %w", err)
	}
	if !initialized {
		return nil, errors.New("metrics: queue counters are not initialized")
	}
	rows, err := c.Pool.Query(ctx, queueSamplesSQL, now.Add(-time.Minute), now)
	if err != nil {
		return nil, fmt.Errorf("metrics: query river_job: %w", err)
	}
	defer rows.Close()
	var samples []domain.Sample
	for rows.Next() {
		var queue string
		var available, running, retryable, discarded, completed float64
		var oldestAge *float64
		if err := rows.Scan(&queue, &available, &running, &retryable, &discarded, &completed, &oldestAge); err != nil {
			return nil, fmt.Errorf("metrics: scan river_job: %w", err)
		}
		labels := map[string]string{"queue": queue}
		samples = append(samples,
			domain.Sample{Name: domain.MetricQueueJobsAvailable, Labels: labels, At: now, Value: available},
			domain.Sample{Name: domain.MetricQueueJobsRunning, Labels: domain.CloneLabels(labels), At: now, Value: running},
			domain.Sample{Name: domain.MetricQueueJobsRetryable, Labels: domain.CloneLabels(labels), At: now, Value: retryable},
			domain.Sample{Name: domain.MetricQueueJobsDiscarded, Labels: domain.CloneLabels(labels), At: now, Value: discarded},
			domain.Sample{Name: domain.MetricQueueJobsCompleted1m, Labels: domain.CloneLabels(labels), At: now, Value: completed},
		)
		age := 0.0
		if oldestAge != nil && *oldestAge > 0 {
			age = *oldestAge
		}
		samples = append(samples, domain.Sample{Name: domain.MetricQueueOldestAvailableAge, Labels: domain.CloneLabels(labels), At: now, Value: age})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("metrics: iterate river_job: %w", err)
	}
	return samples, nil
}

func (c *Collector) outboxSamples(ctx context.Context, now time.Time) ([]domain.Sample, error) {
	var backlog int64
	var oldest *time.Time
	if err := c.Pool.QueryRow(ctx, `
SELECT count(*), min(created_at)
FROM outbox_events
WHERE processed_at IS NULL`).Scan(&backlog, &oldest); err != nil {
		return nil, fmt.Errorf("metrics: query outbox: %w", err)
	}
	lag := 0.0
	if oldest != nil {
		lag = now.Sub(*oldest).Seconds()
		if lag < 0 {
			lag = 0
		}
	}
	return []domain.Sample{
		{Name: domain.MetricOutboxBacklog, At: now, Value: float64(backlog)},
		{Name: domain.MetricOutboxLagSeconds, At: now, Value: lag},
	}, nil
}
