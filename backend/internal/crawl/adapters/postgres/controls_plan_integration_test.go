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

	"github.com/jackc/pgx/v5"

	"github.com/jooservices/xflickr/internal/platform/config"
	"github.com/jooservices/xflickr/internal/platform/db/dbtest"
)

func TestCrawlStatusPlansStayBoundedOn400kWorkItems(t *testing.T) {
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
	email := fmt.Sprintf("crawl-status-plan-%d@example.test", time.Now().UnixNano())
	if err := tx.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'unused','user') RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO work_items(kind,subject_key,user_id,state)
  SELECT 'sync_person',$1||n,$2,CASE WHEN n<=350000 THEN 'pending' WHEN n<=375000 THEN 'done'
    WHEN n<=390000 THEN 'failed' ELSE 'ready' END
  FROM generate_series(1,400000) n`, email, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ANALYZE work_items`); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{facetStatusSQL, laneStatusSQL} {
		assertCrawlStatusPlan(t, ctx, tx, query, userID, 500)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO crawl_interests(user_id,person_nsid,depth,via,paused_at)
  SELECT $1,$2||n,0,'contact',now() FROM generate_series(1,100) n`, userID, email); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ANALYZE crawl_interests`); err != nil {
		t.Fatal(err)
	}
	assertCrawlStatusPlan(t, ctx, tx, laneStatusSQL, userID, 2000)
}

func assertCrawlStatusPlan(t *testing.T, ctx context.Context, tx pgx.Tx, query string, userID int64, maxBlocks int64) {
	t.Helper()
	var beforeSeq, beforeIdx int64
	if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relname='work_items'`).Scan(&beforeSeq, &beforeIdx); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, userID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var afterSeq, afterIdx int64
	if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relname='work_items'`).Scan(&afterSeq, &afterIdx); err != nil {
		t.Fatal(err)
	}
	t.Logf("crawl status work_items delta: seq_scan=%d idx_scan=%d", afterSeq-beforeSeq, afterIdx-beforeIdx)
	var plans []struct {
		Plan crawlStatusPlan `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode crawl status plan: %v", err)
	}
	plan := plans[0].Plan
	if plan.scansWorkItems() {
		t.Fatal("crawl status plan sequentially scans work_items")
	}
	blocks := plan.SharedHitBlocks + plan.SharedReadBlocks
	t.Logf("crawl status plan shared blocks=%d (limit=%d)", blocks, maxBlocks)
	if blocks >= maxBlocks {
		t.Fatalf("crawl status plan touched %d blocks, want fewer than %d", blocks, maxBlocks)
	}
}

type crawlStatusPlan struct {
	NodeType         string            `json:"Node Type"`
	RelationName     string            `json:"Relation Name"`
	SharedHitBlocks  int64             `json:"Shared Hit Blocks"`
	SharedReadBlocks int64             `json:"Shared Read Blocks"`
	Plans            []crawlStatusPlan `json:"Plans"`
}

func (p crawlStatusPlan) scansWorkItems() bool {
	if p.NodeType == "Seq Scan" && p.RelationName == "work_items" {
		return true
	}
	for _, child := range p.Plans {
		if child.scansWorkItems() {
			return true
		}
	}
	return false
}
