package river

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
	"time"

	"github.com/jooservices/xflickr/internal/platform/config"
	"github.com/jooservices/xflickr/internal/platform/db/dbtest"
	"github.com/jooservices/xflickr/internal/platform/metrics/domain"
)

func TestQueueSamplesReadMaintainedCounters(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run with the isolated worktree database")
	}
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate test source")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../../../../"))
	cfg, err := config.LoadDatabaseWithDotEnv(filepath.Join(root, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	pool := dbtest.Open(t, cfg)
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	queue := fmt.Sprintf("counter-metric-%d", time.Now().UnixNano())
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := tx.Exec(ctx, `INSERT INTO river_job(args,kind,queue,created_at) VALUES('{}','sync_person',$1,$2)`, queue, now.Add(-30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO river_job(args,kind,queue,state,finalized_at) VALUES('{}','sync_person',$1,'completed',$2)`, queue, now.Add(-20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO river_job(args,kind,queue)
    SELECT '{}'::jsonb,'sync_person',$1 FROM generate_series(1,100000)`, queue+"-bulk"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ANALYZE river_job`); err != nil {
		t.Fatal(err)
	}
	planRows, err := tx.Query(ctx, "EXPLAIN (FORMAT TEXT) "+queueSamplesSQL, now.Add(-time.Minute), now)
	if err != nil {
		t.Fatal(err)
	}
	baseScan := regexp.MustCompile(`Seq Scan on river_job(\s|$)`)
	for planRows.Next() {
		var line string
		if err := planRows.Scan(&line); err != nil {
			planRows.Close()
			t.Fatal(err)
		}
		if baseScan.MatchString(line) {
			planRows.Close()
			t.Fatalf("metric query scans river_job: %s", line)
		}
	}
	if err := planRows.Err(); err != nil {
		planRows.Close()
		t.Fatal(err)
	}
	planRows.Close()
	samples, err := (&Collector{Pool: tx}).queueSamples(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, sample := range samples {
		if sample.Labels["queue"] == queue {
			got[sample.Name] = sample.Value
		}
	}
	if got[domain.MetricQueueJobsAvailable] != 1 || got[domain.MetricQueueJobsCompleted1m] != 1 || got[domain.MetricQueueOldestAvailableAge] < 29 {
		t.Fatalf("queue metrics from counters = %+v, want available=1 completed1m=1 oldest~30s", got)
	}
}
