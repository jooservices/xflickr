package postgres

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
)

func TestHealthStatementsAvoidWorkItemScanOn400kRows(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("run with the isolated worktree database")
	}
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate test source")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../../../.."))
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
	name := fmt.Sprintf("health-plan-%d", time.Now().UnixNano())
	var userID, keyID int64
	if err := tx.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'unused','user') RETURNING id`, name+"@example.test").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO api_keys(user_id,label,key_public,secret_sealed,per_hour_limit,per_second_limit,burst,status) VALUES($1,'health plan',$2,'{}',3600,4,5,'valid') RETURNING id`, userID, name).Scan(&keyID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO work_items(kind,subject_key,user_id,key_id,state)
    SELECT 'sync_person',$1||n,$2,CASE WHEN n<=10 THEN NULL ELSE $3::bigint END,
      CASE WHEN n<=350000 THEN 'pending' WHEN n<=375000 THEN 'done'
           WHEN n<=390000 THEN 'failed' ELSE 'ready' END
    FROM generate_series(1,400000) n`, name, userID, keyID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ANALYZE work_items`); err != nil {
		t.Fatal(err)
	}
	queries := []string{workItemStateCountsSQL, riverJobStateCountsSQL, credentialFailuresSQL, pendingWorkSQL, photoSizesJobsSQL}
	baseScan := regexp.MustCompile(`Seq Scan on (work_items|river_job)(\s|$)`)
	for _, query := range queries {
		rows, err := tx.Query(ctx, "EXPLAIN (FORMAT TEXT) "+query)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			if baseScan.MatchString(line) {
				rows.Close()
				t.Fatalf("health query scans base table: %s", line)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		rows.Close()
	}
}
