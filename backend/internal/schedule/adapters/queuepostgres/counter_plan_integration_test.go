package queuepostgres

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jooservices/xflickr/internal/platform/config"
	"github.com/jooservices/xflickr/internal/platform/db/dbtest"
)

type checkedQueueDB struct {
	queueDB
	tx      pgx.Tx
	t       *testing.T
	checked int
}

var baseQueueScan = regexp.MustCompile(`Seq Scan on (work_items|river_job)(\s|$)`)

func (d *checkedQueueDB) explain(ctx context.Context, query string, args ...any) {
	d.t.Helper()
	if !strings.Contains(query, "work_items") && !strings.Contains(query, "river_job") && !strings.Contains(query, "_counters") {
		return
	}
	rows, err := d.tx.Query(ctx, "EXPLAIN (FORMAT TEXT) "+query, args...)
	if err != nil {
		d.t.Fatalf("EXPLAIN queue query: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			d.t.Fatal(err)
		}
		if baseQueueScan.MatchString(line) {
			d.t.Fatalf("unbounded queue plan: %s", line)
		}
	}
	if err := rows.Err(); err != nil {
		d.t.Fatal(err)
	}
	d.checked++
}

func (d *checkedQueueDB) Query(ctx context.Context, query string, args ...any) (rows, error) {
	d.explain(ctx, query, args...)
	return d.queueDB.Query(ctx, query, args...)
}

func (d *checkedQueueDB) QueryRow(ctx context.Context, query string, args ...any) row {
	d.explain(ctx, query, args...)
	return d.queueDB.QueryRow(ctx, query, args...)
}

func TestQueueReadsAvoidBaseTableScansOn400kRows(t *testing.T) {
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
	suffix := fmt.Sprintf("counter-plan-%d", time.Now().UnixNano())
	var userID, keyID int64
	if err := tx.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'unused','user') RETURNING id`, suffix+"@example.test").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO api_keys(user_id,label,key_public,secret_sealed,per_hour_limit,per_second_limit,burst,status) VALUES($1,'counter plan',$2,'{}',3600,4,5,'valid') RETURNING id`, userID, suffix).Scan(&keyID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO flickr_accounts(user_id,key_id,nsid,username,token_sealed,secret_sealed,status) VALUES($1,$2,$3,$3,'{}','{}','ok')`, userID, keyID, suffix); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO work_items(kind,subject_key,user_id,key_id,state,not_before)
    SELECT 'sync_person',$1||'-'||n,$2,$3,
      CASE WHEN n<=350000 THEN 'pending' WHEN n<=375000 THEN 'done'
           WHEN n<=385000 THEN 'failed' WHEN n<=392500 THEN 'ready' ELSE 'running' END,
      now()-interval '1 minute' FROM generate_series(1,400000) n`, suffix, userID, keyID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ANALYZE work_items`); err != nil {
		t.Fatal(err)
	}
	checked := &checkedQueueDB{queueDB: poolAdapter{pool: tx}, tx: tx, t: t}
	store := &Store{pool: checked}
	for _, request := range []struct {
		name string
		run  func() error
	}{
		{"user queue", func() error { _, err := store.UserQueue(ctx, userID); return err }},
		{"admin queue", func() error { _, err := store.AdminQueue(ctx); return err }},
		{"queue publisher", func() error { return store.PublishQueueState(ctx) }},
	} {
		var beforeSeq, beforeIdx int64
		if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&beforeSeq, &beforeIdx); err != nil {
			t.Fatal(err)
		}
		if err := request.run(); err != nil {
			t.Fatal(err)
		}
		var afterSeq, afterIdx int64
		if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&afterSeq, &afterIdx); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s work_items delta: seq_scan=%d idx_scan=%d", request.name, afterSeq-beforeSeq, afterIdx-beforeIdx)
		if afterSeq != beforeSeq {
			t.Fatalf("%s sequentially scanned work_items", request.name)
		}
	}
	if checked.checked < 6 {
		t.Fatalf("checked %d queue SQL statements, want at least 6", checked.checked)
	}
}
