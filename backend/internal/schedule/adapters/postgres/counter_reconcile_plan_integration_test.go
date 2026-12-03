package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/jooservices/xflickr/internal/platform/config"
	"github.com/jooservices/xflickr/internal/platform/db/dbtest"
	"github.com/jooservices/xflickr/internal/schedule/domain"
)

func TestCounterReconcileUsesOneScheduledWorkItemsScanOn400k(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run with the isolated worktree database")
	}
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate test source")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../../../"))
	cfg, err := config.LoadDatabaseWithDotEnv(filepath.Join(root, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	pool := dbtest.Open(t, cfg)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	var userID int64
	if err := tx.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'unused','user') RETURNING id`, fmt.Sprintf("reconcile-plan-%d@example.test", time.Now().UnixNano())).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO work_items(kind,subject_key,user_id,state)
		SELECT 'sync_person','reconcile-plan-'||$1::text||'-'||n,$2,'pending' FROM generate_series(1,400000) n`, fmt.Sprint(userID), userID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ANALYZE work_items`); err != nil {
		t.Fatal(err)
	}
	var beforeSeq, beforeIdx int64
	if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&beforeSeq, &beforeIdx); err != nil {
		t.Fatal(err)
	}
	var corrected int64
	if err := tx.QueryRow(ctx, reconcileWorkItemCountersSQL).Scan(&corrected); err != nil {
		t.Fatal(err)
	}
	var afterSeq, afterIdx int64
	if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&afterSeq, &afterIdx); err != nil {
		t.Fatal(err)
	}
	t.Logf("hourly reconcile work_items delta: seq_scan=%d idx_scan=%d", afterSeq-beforeSeq, afterIdx-beforeIdx)
	if delta := afterSeq - beforeSeq; delta > 1 {
		t.Fatalf("hourly reconcile scanned work_items %d times, want at most one", delta)
	}
	measure := func(name string, run func() error) {
		t.Helper()
		var beforeSeq, beforeIdx int64
		if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&beforeSeq, &beforeIdx); err != nil {
			t.Fatal(err)
		}
		if err := run(); err != nil {
			t.Fatal(err)
		}
		var afterSeq, afterIdx int64
		if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&afterSeq, &afterIdx); err != nil {
			t.Fatal(err)
		}
		t.Logf("schedule %s work_items delta: seq_scan=%d idx_scan=%d", name, afterSeq-beforeSeq, afterIdx-beforeIdx)
		if afterSeq != beforeSeq {
			t.Fatalf("schedule %s sequentially scanned work_items", name)
		}
	}
	measure("enqueue duplicate", func() error {
		return Enqueue(ctx, tx, domain.WorkItem{Kind: "sync_person", SubjectKey: fmt.Sprintf("reconcile-plan-%d-1", userID), UserID: &userID})
	})
	var workID int64
	if err := tx.QueryRow(ctx, `SELECT id FROM work_items WHERE user_id=$1 AND kind='sync_person' LIMIT 1`, userID).Scan(&workID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE work_items SET state='running' WHERE id=$1`, workID); err != nil {
		t.Fatal(err)
	}
	measure("advance page", func() error {
		return Advance(ctx, tx, workID, json.RawMessage(`{"page":2,"method":"flickr.people.getPhotos"}`))
	})
}
