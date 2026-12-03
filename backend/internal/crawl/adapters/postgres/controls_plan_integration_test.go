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

	crawlapp "github.com/jooservices/xflickr/internal/crawl/app"
	"github.com/jooservices/xflickr/internal/crawl/domain"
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
	var keyID int64
	if err := tx.QueryRow(ctx, `INSERT INTO api_keys(user_id,label,key_public,secret_sealed,per_hour_limit,per_second_limit,burst)
		VALUES($1,'cycle scan fixture',$2,'{}',3600,4,5) RETURNING id`, userID, email).Scan(&keyID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO flickr_accounts(user_id,key_id,nsid,username,token_sealed,secret_sealed)
		VALUES($1,$2,$3,'owner','{}','{}')`, userID, keyID, email+"1"); err != nil {
		t.Fatal(err)
	}
	cycle := &CycleRepository{begin: func(ctx context.Context) (cycleTx, error) { return tx.Begin(ctx) }}
	for tick := 1; tick <= 3; tick++ {
		var beforeSeq, beforeIdx int64
		if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&beforeSeq, &beforeIdx); err != nil {
			t.Fatal(err)
		}
		if _, err := cycle.ScheduleNext(ctx, userID, time.Now(), 24*time.Hour, 30*24*time.Hour); err != nil {
			t.Fatal(err)
		}
		if _, err := cycle.ScheduleContacts(ctx, userID, time.Now(), 24*time.Hour); err != nil {
			t.Fatal(err)
		}
		var afterSeq, afterIdx int64
		if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&afterSeq, &afterIdx); err != nil {
			t.Fatal(err)
		}
		t.Logf("crawl cycle tick %d work_items delta: seq_scan=%d idx_scan=%d", tick, afterSeq-beforeSeq, afterIdx-beforeIdx)
		if afterSeq != beforeSeq {
			t.Fatalf("crawl cycle tick %d sequentially scanned work_items", tick)
		}
	}
	controls := &Controls{pool: controlPlanTx{tx}}
	for _, request := range []struct {
		name string
		run  func() error
	}{
		{"star", func() error { return controls.SetStarred(ctx, userID, email+"1", true) }},
		{"select", func() error { return controls.Select(ctx, userID, email+"1", time.Now().Add(time.Hour)) }},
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
		t.Logf("crawl control %s work_items delta: seq_scan=%d idx_scan=%d", request.name, afterSeq-beforeSeq, afterIdx-beforeIdx)
		if afterSeq != beforeSeq {
			t.Fatalf("crawl control %s sequentially scanned work_items", request.name)
		}
	}
	pageCursor := domain.Cursor{Page: 1, Method: "flickr.people.getPhotos"}
	var pageID int64
	if err := tx.QueryRow(ctx, `INSERT INTO work_items(kind,subject_key,user_id,state,cursor)
		VALUES('photos',$1,$2,'running',$3) RETURNING id`, email+"-page", userID, `{"page":1,"method":"flickr.people.getPhotos"}`).Scan(&pageID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO work_items(kind,subject_key,user_id,state,cursor)
		VALUES('favorites',$1,$2,'done',$3)`, email+"-favorite", userID, `{"page":1,"method":"flickr.favorites.getList"}`); err != nil {
		t.Fatal(err)
	}
	engine := &Engine{conn: tx}
	writer := workTx{tx: tx}
	for tick := 1; tick <= 3; tick++ {
		var beforeSeq, beforeIdx int64
		if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&beforeSeq, &beforeIdx); err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Load(ctx, pageID); err != nil {
			t.Fatal(err)
		}
		if started, err := engine.Start(ctx, pageID); err != nil || !started {
			t.Fatalf("start page item: started=%t err=%v", started, err)
		}
		if err := engine.StampScanStart(ctx, pageID, time.Now().Unix(), pageCursor); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Lock(ctx, pageID); err != nil {
			t.Fatal(err)
		}
		favorite := crawlapp.NewWork{
			Kind:    "favorites",
			Subject: email + "-favorite",
			UserID:  userID,
			Cursor:  domain.Cursor{Page: 1, Method: "flickr.favorites.getList"},
		}
		if err := writer.Enqueue(ctx, favorite); err != nil {
			t.Fatal(err)
		}
		favorite.Reopen = true
		if err := writer.Enqueue(ctx, favorite); err != nil {
			t.Fatal(err)
		}
		pageCursor.Page = tick + 1
		if err := writer.Advance(ctx, pageID, pageCursor); err != nil {
			t.Fatal(err)
		}
		var afterSeq, afterIdx int64
		if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&afterSeq, &afterIdx); err != nil {
			t.Fatal(err)
		}
		t.Logf("crawl page tick %d work_items delta: seq_scan=%d idx_scan=%d", tick, afterSeq-beforeSeq, afterIdx-beforeIdx)
		if afterSeq != beforeSeq {
			t.Fatalf("crawl page tick %d sequentially scanned work_items", tick)
		}
		if _, err := tx.Exec(ctx, `UPDATE work_items SET state='running' WHERE id=$1`, pageID); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE work_items SET state='done' WHERE kind='favorites' AND subject_key=$1 AND user_id=$2`, email+"-favorite", userID); err != nil {
			t.Fatal(err)
		}
	}
	var stopUserID, stopKeyID int64
	if err := tx.QueryRow(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,'unused','user') RETURNING id`, email+"-stop").Scan(&stopUserID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO api_keys(user_id,label,key_public,secret_sealed,per_hour_limit,per_second_limit,burst)
		VALUES($1,'stop scan fixture',$2,'{}',3600,4,5) RETURNING id`, stopUserID, email+"-stop").Scan(&stopKeyID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO work_items(kind,subject_key,user_id,key_id,state)
		VALUES('stop_plan',$1,$2,$3,'pending')`, email+"-stop", stopUserID, stopKeyID); err != nil {
		t.Fatal(err)
	}
	engine.run = func(ctx context.Context, fn func(Conn) error) error {
		savepoint, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = savepoint.Rollback(context.Background()) }()
		if err := fn(savepoint); err != nil {
			return err
		}
		return savepoint.Commit(ctx)
	}
	for _, request := range []struct {
		name string
		run  func() error
	}{
		{"user", func() error {
			return engine.Stop(ctx, crawlapp.StopRequest{UserID: stopUserID, Reason: crawlapp.StopTokenRevoked})
		}},
		{"key", func() error {
			return engine.Stop(ctx, crawlapp.StopRequest{KeyID: stopKeyID, Reason: crawlapp.StopInvalidKey})
		}},
	} {
		if _, err := tx.Exec(ctx, `UPDATE work_items SET state='pending' WHERE user_id=$1 AND key_id=$2`, stopUserID, stopKeyID); err != nil {
			t.Fatal(err)
		}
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
		t.Logf("crawl stop %s work_items delta: seq_scan=%d idx_scan=%d", request.name, afterSeq-beforeSeq, afterIdx-beforeIdx)
		if afterSeq != beforeSeq {
			t.Fatalf("crawl stop %s sequentially scanned work_items", request.name)
		}
	}
	for _, operation := range []struct {
		name string
		run  func() error
	}{
		{"defer", func() error {
			return engine.Defer(ctx, pageID, crawlapp.Deferral{NotBefore: time.Now().Add(time.Minute)})
		}},
		{"fail", func() error { return engine.Fail(ctx, pageID, "fixture") }},
		{"finish", func() error { return engine.Finish(ctx, pageID) }},
		{"page finish", func() error { return writer.Finish(ctx, pageID) }},
	} {
		if _, err := tx.Exec(ctx, `UPDATE work_items SET state='running' WHERE id=$1`, pageID); err != nil {
			t.Fatal(err)
		}
		var beforeSeq, beforeIdx int64
		if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&beforeSeq, &beforeIdx); err != nil {
			t.Fatal(err)
		}
		if err := operation.run(); err != nil {
			t.Fatal(err)
		}
		var afterSeq, afterIdx int64
		if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&afterSeq, &afterIdx); err != nil {
			t.Fatal(err)
		}
		t.Logf("crawl %s work_items delta: seq_scan=%d idx_scan=%d", operation.name, afterSeq-beforeSeq, afterIdx-beforeIdx)
		if afterSeq != beforeSeq {
			t.Fatalf("crawl %s sequentially scanned work_items", operation.name)
		}
	}
}

type controlPlanTx struct{ pgx.Tx }

func (db controlPlanTx) Query(ctx context.Context, query string, args ...any) (controlRows, error) {
	return db.Tx.Query(ctx, query, args...)
}

func (db controlPlanTx) QueryRow(ctx context.Context, query string, args ...any) rowScanner {
	return db.Tx.QueryRow(ctx, query, args...)
}

func (db controlPlanTx) Exec(ctx context.Context, query string, args ...any) error {
	_, err := db.Tx.Exec(ctx, query, args...)
	return err
}

func assertCrawlStatusPlan(t *testing.T, ctx context.Context, tx pgx.Tx, query string, userID int64, maxBlocks int64) {
	t.Helper()
	var beforeSeq, beforeIdx int64
	if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&beforeSeq, &beforeIdx); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, userID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var afterSeq, afterIdx int64
	if err := tx.QueryRow(ctx, `SELECT seq_scan,idx_scan FROM pg_stat_xact_user_tables WHERE relid='work_items'::regclass`).Scan(&afterSeq, &afterIdx); err != nil {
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
