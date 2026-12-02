package postgres

import (
	"os"
	"testing"
	"time"
)

// Run explicitly with XFLICKR_MEASURE_TEST=1 on a disposable worktree database.
func TestMeasurePhotos100k(t *testing.T) {
	if os.Getenv("XFLICKR_MEASURE_TEST") != "1" {
		t.Skip("large worktree fixture is opt-in")
	}
	f := openPhotosFixture(t, 100000)
	photos := f.photos("same", f.ids)
	f.upsert(t, photos)
	walLSN := func() string {
		var lsn string
		if err := f.pool.QueryRow(f.ctx, `SELECT pg_current_wal_lsn()::text`).Scan(&lsn); err != nil {
			t.Fatal(err)
		}
		return lsn
	}
	walBytes := func(before string) int64 {
		var bytes int64
		if err := f.pool.QueryRow(f.ctx, `SELECT pg_wal_lsn_diff(pg_current_wal_lsn(), $1::pg_lsn)::bigint`, before).Scan(&bytes); err != nil {
			t.Fatal(err)
		}
		return bytes
	}
	updates := func() int64 {
		if _, err := f.pool.Exec(f.ctx, `SELECT pg_stat_clear_snapshot()`); err != nil {
			t.Fatal(err)
		}
		var count int64
		if err := f.pool.QueryRow(f.ctx, `SELECT COALESCE(sum(n_tup_upd),0)::bigint FROM pg_stat_user_tables WHERE relid IN (SELECT inhrelid FROM pg_inherits WHERE inhparent='photos'::regclass)`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	beforeStats := updates()
	beforeWal := walLSN()
	started := time.Now()
	tag, err := f.pool.Exec(f.ctx, `UPDATE photos SET last_seen_at=now() WHERE id=ANY($1::bigint[])`, f.ids)
	if err != nil {
		t.Fatal(err)
	}
	baselineDuration := time.Since(started)
	baselineWal := walBytes(beforeWal)
	if tag.RowsAffected() != 100000 {
		t.Fatalf("baseline updated %d rows", tag.RowsAffected())
	}
	time.Sleep(1200 * time.Millisecond)
	baselineStats := updates()
	t.Logf("phase=legacy-like-unchanged-refresh rows_updated=%d n_tup_upd_delta=%d wal_bytes=%d elapsed_ms=%d", tag.RowsAffected(), baselineStats-beforeStats, baselineWal, baselineDuration.Milliseconds())

	beforeWal = walLSN()
	started = time.Now()
	f.upsert(t, photos)
	ordinaryDuration := time.Since(started)
	ordinaryWal := walBytes(beforeWal)
	time.Sleep(1200 * time.Millisecond)
	ordinaryStats := updates()
	t.Logf("phase=unchanged-ordinary-crawl n_tup_upd_delta=%d wal_bytes=%d elapsed_ms=%d batches=200", ordinaryStats-baselineStats, ordinaryWal, ordinaryDuration.Milliseconds())
	if ordinaryStats != baselineStats {
		t.Fatalf("ordinary re-crawl updated %d rows", ordinaryStats-baselineStats)
	}

	checkpoint := time.Now().UTC().Truncate(time.Second)
	if _, err := f.pool.Exec(f.ctx, `UPDATE photos SET last_seen_at=$2 WHERE id=ANY($1::bigint[])`, f.ids, checkpoint.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	reconcileBefore := updates()
	beforeWal = walLSN()
	started = time.Now()
	if err := f.repo.RefreshReconciledPhotos(f.ctx, f.owner, f.ids, checkpoint); err != nil {
		t.Fatal(err)
	}
	reconcileDuration := time.Since(started)
	reconcileWal := walBytes(beforeWal)
	time.Sleep(1200 * time.Millisecond)
	reconcileStats := updates()
	t.Logf("phase=full-reconcile-confirm n_tup_upd_delta=%d wal_bytes=%d elapsed_ms=%d", reconcileStats-reconcileBefore, reconcileWal, reconcileDuration.Milliseconds())
	if reconcileStats-reconcileBefore != 100000 {
		t.Fatalf("reconcile updated %d rows, want 100000", reconcileStats-reconcileBefore)
	}
}
