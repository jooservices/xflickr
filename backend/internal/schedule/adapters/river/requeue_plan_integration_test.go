package river

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRequeueUsesIndexesOn400kWorkItems(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run with the isolated worktree database")
	}
	pool := internalIntegrationPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	var userID int64
	if err := tx.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'unused','user') RETURNING id`, fmt.Sprintf("requeue-plan-%d@example.test", time.Now().UnixNano())).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO work_items(kind,subject_key,user_id,state)
		SELECT 'sync_person','requeue-plan-'||($1::bigint)::text||'-'||n,$1::bigint,
		CASE WHEN n<=350000 THEN 'pending' WHEN n<=375000 THEN 'done'
		WHEN n<=390000 THEN 'failed' ELSE 'ready' END
		FROM generate_series(1,400000) n`, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ANALYZE work_items`); err != nil {
		t.Fatal(err)
	}
	var failedID int64
	if err := tx.QueryRow(ctx, `SELECT id FROM work_items WHERE user_id=$1 AND state='failed' LIMIT 1`, userID).Scan(&failedID); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		query   string
		args    []any
		indexes []string
	}{
		{"ids", requeueIDsSQL, []any{time.Now(), []int64{failedID}}, []string{"work_items_pkey", "work_items_failed_requeue_idx"}},
		{"all", requeueAllSQL, []any{time.Now()}, []string{"work_items_failed_requeue_idx"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var beforeSeq, beforeIdx int64
			if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&beforeSeq, &beforeIdx); err != nil {
				t.Fatal(err)
			}
			rows, err := tx.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+test.query, test.args...)
			if err != nil {
				t.Fatal(err)
			}
			var plan strings.Builder
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					rows.Close()
					t.Fatal(err)
				}
				plan.WriteString(line)
				plan.WriteByte('\n')
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			rows.Close()
			var afterSeq, afterIdx int64
			if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&afterSeq, &afterIdx); err != nil {
				t.Fatal(err)
			}
			t.Logf("requeue %s work_items delta: seq_scan=%d idx_scan=%d", test.name, afterSeq-beforeSeq, afterIdx-beforeIdx)
			indexed := false
			for _, index := range test.indexes {
				indexed = indexed || strings.Contains(plan.String(), index)
			}
			if afterSeq != beforeSeq || !indexed || strings.Contains(plan.String(), "Seq Scan on work_items") {
				t.Fatalf("requeue %s must use one of %v without a work_items sequential scan:\n%s", test.name, test.indexes, plan.String())
			}
		})
	}
}
