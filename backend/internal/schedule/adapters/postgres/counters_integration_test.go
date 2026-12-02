package postgres_test

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	schedulepostgres "github.com/jooservices/xflickr/internal/schedule/adapters/postgres"
)

func TestWorkItemCountersTrackStateAndLane(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run with the isolated worktree database")
	}
	pool := openBacklogPool(t)
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	var userID, itemID int64
	email := fmt.Sprintf("counter-%d@example.test", time.Now().UnixNano())
	if err := tx.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'unused','user') RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO work_items(kind,subject_key,user_id,state) VALUES('sync_person',$1,$2,'pending') RETURNING id`, email, userID).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	read := func(state string) int64 {
		t.Helper()
		var count int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(total),0) FROM work_item_counters WHERE user_id=$1 AND state=$2 AND lane='person'`, userID, state).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if got := read("pending"); got != 1 {
		t.Fatalf("pending count after insert = %d, want 1", got)
	}
	var keyless int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(keyless_pending),0) FROM work_item_counters WHERE user_id=$1`, userID).Scan(&keyless); err != nil || keyless != 1 {
		t.Fatalf("keyless count after insert = %d, %v; want 1", keyless, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE work_items SET state='running' WHERE id=$1`, itemID); err != nil {
		t.Fatal(err)
	}
	if pending, running := read("pending"), read("running"); pending != 0 || running != 1 {
		t.Fatalf("counts after transition = pending %d, running %d; want 0, 1", pending, running)
	}
	if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(keyless_pending),0) FROM work_item_counters WHERE user_id=$1`, userID).Scan(&keyless); err != nil || keyless != 0 {
		t.Fatalf("keyless count after transition = %d, %v; want 0", keyless, err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM work_items WHERE id=$1`, itemID); err != nil {
		t.Fatal(err)
	}
	if got := read("running"); got != 0 {
		t.Fatalf("running count after delete = %d, want 0", got)
	}
}

func TestWorkItemCounterFailureKeepsStateChange(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run with the isolated worktree database")
	}
	pool := openBacklogPool(t)
	ctx := t.Context()
	name := fmt.Sprintf("counter-failure-%d", time.Now().UnixNano())
	var userID int64
	if err := pool.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'unused','user') RETURNING id`, name+"@example.test").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup := context.Background()
		_, _ = pool.Exec(cleanup, `ALTER TABLE work_item_counters DROP CONSTRAINT IF EXISTS counter_failure_test`)
		_, _ = pool.Exec(cleanup, `DELETE FROM work_items WHERE user_id=$1`, userID)
		_, _ = pool.Exec(cleanup, `DELETE FROM work_item_counters WHERE user_id=$1`, userID)
		_, _ = pool.Exec(cleanup, `DELETE FROM users WHERE id=$1`, userID)
	})
	if _, err := pool.Exec(ctx, `ALTER TABLE work_item_counters ADD CONSTRAINT counter_failure_test CHECK (total=0) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	var itemID int64
	if err := pool.QueryRow(ctx, `INSERT INTO work_items(kind,subject_key,user_id) VALUES('sync_person',$1,$2) RETURNING id`, name, userID).Scan(&itemID); err != nil {
		t.Fatalf("state change was lost when counter update failed: %v", err)
	}
	var state string
	if err := pool.QueryRow(ctx, `SELECT state FROM work_items WHERE id=$1`, itemID).Scan(&state); err != nil || state != "pending" {
		t.Fatalf("work item after failed counter update = %q, %v", state, err)
	}
}

func TestWorkItemCountersHandleConcurrentTransitions(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run with the isolated worktree database")
	}
	pool := openBacklogPool(t)
	ctx := t.Context()
	name := fmt.Sprintf("counter-concurrent-%d", time.Now().UnixNano())
	var userID int64
	if err := pool.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'unused','user') RETURNING id`, name+"@example.test").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup := context.Background()
		_, _ = pool.Exec(cleanup, `DELETE FROM users WHERE id=$1`, userID)
		_, _ = pool.Exec(cleanup, `DELETE FROM work_item_counters WHERE user_id=$1`, userID)
	})
	rows, err := pool.Query(ctx, `INSERT INTO work_items(kind,subject_key,user_id)
    SELECT 'sync_person',$1||'-'||n,$2 FROM generate_series(1,65) n RETURNING id`, name, userID)
	if err != nil {
		t.Fatal(err)
	}
	var allIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		allIDs = append(allIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	rows.Close()
	if len(allIDs) != 65 || allIDs[0]%64 != allIDs[64]%64 {
		t.Fatalf("counter fixture must contain two items in one shard: %v", allIDs)
	}
	ids := [2]int64{allIDs[0], allIDs[64]}
	var wg sync.WaitGroup
	errs := make(chan error, len(ids))
	start := make(chan struct{})
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := pool.Exec(ctx, `UPDATE work_items SET state='running' WHERE id=$1`, id)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var pending, running int64
	if err := pool.QueryRow(ctx, `SELECT COALESCE(sum(total) FILTER (WHERE state='pending'),0), COALESCE(sum(total) FILTER (WHERE state='running'),0) FROM work_item_counters WHERE user_id=$1`, userID).Scan(&pending, &running); err != nil {
		t.Fatal(err)
	}
	if pending != 63 || running != 2 {
		t.Fatalf("concurrent counts = pending %d, running %d; want 63, 2", pending, running)
	}
}

func TestRiverJobCountersTrackStateAndQueue(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run with the isolated worktree database")
	}
	pool := openBacklogPool(t)
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	queue := fmt.Sprintf("counter-%d", time.Now().UnixNano())
	var jobID int64
	if err := tx.QueryRow(ctx, `INSERT INTO river_job(args,kind,queue) VALUES('{"kind":"photo.sizes"}','sync_person',$1) RETURNING id`, queue).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	read := func(state string) (int64, int64) {
		t.Helper()
		var total, sizes int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(total),0),COALESCE(sum(photo_sizes),0) FROM river_job_counters WHERE queue=$1 AND state=$2`, queue, state).Scan(&total, &sizes); err != nil {
			t.Fatal(err)
		}
		return total, sizes
	}
	if total, sizes := read("available"); total != 1 || sizes != 1 {
		t.Fatalf("available counts after insert = %d, %d; want 1, 1", total, sizes)
	}
	if _, err := tx.Exec(ctx, `UPDATE river_job SET state='running' WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	if total, sizes := read("available"); total != 0 || sizes != 0 {
		t.Fatalf("available counts after start = %d, %d; want 0, 0", total, sizes)
	}
	if total, sizes := read("running"); total != 1 || sizes != 1 {
		t.Fatalf("running counts after start = %d, %d; want 1, 1", total, sizes)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM river_job WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	if total, sizes := read("running"); total != 0 || sizes != 0 {
		t.Fatalf("running counts after delete = %d, %d; want 0, 0", total, sizes)
	}
}

func TestCounterReconcileRepairsDrift(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run with the isolated worktree database")
	}
	pool := openBacklogPool(t)
	ctx := t.Context()
	name := fmt.Sprintf("counter-drift-%d", time.Now().UnixNano())
	var userID, itemID, jobID int64
	if err := pool.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'unused','user') RETURNING id`, name+"@example.test").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup := context.Background()
		_, _ = pool.Exec(cleanup, `DELETE FROM river_job WHERE id=$1`, jobID)
		_, _ = pool.Exec(cleanup, `DELETE FROM river_job_completion_buckets WHERE queue=$1`, name)
		_, _ = pool.Exec(cleanup, `DELETE FROM river_job_counters WHERE queue=$1`, name)
		_, _ = pool.Exec(cleanup, `DELETE FROM users WHERE id=$1`, userID)
		_, _ = pool.Exec(cleanup, `DELETE FROM work_item_counters WHERE user_id=$1`, userID)
	})
	if err := pool.QueryRow(ctx, `INSERT INTO work_items(kind,subject_key,user_id) VALUES('sync_person',$1,$2) RETURNING id`, name, userID).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO river_job(args,kind,queue) VALUES('{}','sync_person',$1) RETURNING id`, name).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE river_job SET state='completed',finalized_at=now() WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM river_job_completion_buckets WHERE queue=$1`, name); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE work_item_counters SET total=total-1 WHERE user_id=$1`, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE river_job_counters SET total=total-1 WHERE queue=$1`, name); err != nil {
		t.Fatal(err)
	}
	report, err := schedulepostgres.NewCounterReconciler(pool, nil).Reconcile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.WorkItemGroups == 0 || report.RiverJobGroups == 0 || report.CompletionBucketGroups == 0 {
		t.Fatalf("reconcile drift report = %+v, want both tables and recent buckets repaired", report)
	}
	var workCount, jobCount, bucketCount int64
	if err := pool.QueryRow(ctx, `SELECT COALESCE(sum(total),0) FROM work_item_counters WHERE user_id=$1`, userID).Scan(&workCount); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT COALESCE(sum(total),0) FROM river_job_counters WHERE queue=$1`, name).Scan(&jobCount); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT COALESCE(sum(total),0) FROM river_job_completion_buckets WHERE queue=$1`, name).Scan(&bucketCount); err != nil {
		t.Fatal(err)
	}
	if workCount != 1 || jobCount != 1 || bucketCount != 1 {
		t.Fatalf("reconciled counts = work %d, river %d, bucket %d; want 1, 1, 1", workCount, jobCount, bucketCount)
	}
}

func TestRiverJobCompletionBucketsFollowFinalization(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run with the isolated worktree database")
	}
	pool := openBacklogPool(t)
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	queue := fmt.Sprintf("counter-completion-%d", time.Now().UnixNano())
	var jobID int64
	if err := tx.QueryRow(ctx, `INSERT INTO river_job(args,kind,queue) VALUES('{}','sync_person',$1) RETURNING id`, queue).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE river_job SET state='completed',finalized_at=now() WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	var count int64
	read := func() int64 {
		t.Helper()
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(total),0) FROM river_job_completion_buckets WHERE queue=$1 AND second_at>=date_trunc('second',now()-interval '1 minute')`, queue).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if got := read(); got != 1 {
		t.Fatalf("completion count after finalization = %d, want 1", got)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM river_job WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != 0 {
		t.Fatalf("completion count after delete = %d, want 0", got)
	}
}

func TestRiverJobCompletionBucketsIgnoreOldFinalizations(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run with the isolated worktree database")
	}
	pool := openBacklogPool(t)
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	queue := fmt.Sprintf("counter-old-completion-%d", time.Now().UnixNano())
	var jobID int64
	if err := tx.QueryRow(ctx, `INSERT INTO river_job(args,kind,queue) VALUES('{}','sync_person',$1) RETURNING id`, queue).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE river_job SET state='completed',finalized_at=now()-interval '3 minutes' WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM river_job WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	var buckets int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM river_job_completion_buckets WHERE queue=$1`, queue).Scan(&buckets); err != nil {
		t.Fatal(err)
	}
	if buckets != 0 {
		t.Fatalf("old completed job created %d bucket rows, want 0", buckets)
	}
}
