package postgres

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jooservices/xflickr/internal/platform/config"
	"github.com/jooservices/xflickr/internal/platform/db/dbtest"
)

func TestCompletedPerHourUsesPartialIndexOn400kWorkItems(t *testing.T) {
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
	email := fmt.Sprintf("completed-plan-%d@example.test", time.Now().UnixNano())
	if err := tx.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'unused','user') RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO work_items(kind,subject_key,user_id,state)
  SELECT 'person',$1||n,$2,CASE WHEN n<=350000 THEN 'pending' WHEN n<=375000 THEN 'done'
    WHEN n<=390000 THEN 'failed' ELSE 'ready' END
  FROM generate_series(1,400000) n`, email, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ANALYZE work_items`); err != nil {
		t.Fatal(err)
	}
	var beforeSeq, beforeIdx int64
	if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&beforeSeq, &beforeIdx); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+completedPerHourSQL, time.Now().Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	var afterSeq, afterIdx int64
	if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&afterSeq, &afterIdx); err != nil {
		t.Fatal(err)
	}
	t.Logf("quota completed-per-hour work_items delta: seq_scan=%d idx_scan=%d", afterSeq-beforeSeq, afterIdx-beforeIdx)
	if !strings.Contains(plan.String(), "work_items_done_updated_kind_idx") || strings.Contains(plan.String(), "Seq Scan on work_items") {
		t.Fatalf("completed-per-hour plan is not index bounded:\n%s", plan.String())
	}
}
