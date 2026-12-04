package postgres

import (
	"context"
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

func TestCleanupEntityWorkCancelsOnlyProvenGoneQueuedWork(t *testing.T) {
	if os.Getenv("XFLICKR_INTEGRATION_TEST") != "1" {
		t.Skip("set XFLICKR_INTEGRATION_TEST=1 to use this worktree's configured PostgreSQL database")
	}
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate integration test source")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../../../"))
	dbConfig, err := config.LoadDatabaseWithDotEnv(filepath.Join(root, ".env"))
	if err != nil {
		t.Fatalf("load worktree database configuration: %v", err)
	}
	pool := dbtest.Open(t, dbtest.IsolatedSchema(t, dbConfig))
	ctx := t.Context()
	userID := insertInterestTestUser(t, ctx, pool)
	suffix := fmt.Sprint(time.Now().UnixNano())
	gone, normal, restricted := "gone-"+suffix, "normal-"+suffix, "restricted-"+suffix
	for _, owner := range []string{gone, normal, restricted} {
		if _, err := pool.Exec(ctx, `INSERT INTO people(nsid,username) VALUES($1,$1)`, owner); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO entity_states(entity_type,entity_id,first_seen_at,reason)
		VALUES('person',$1,now(),'not_found')`, gone); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO entity_facet_restrictions
		(entity_type,entity_id,facet,user_id,key_id,first_seen_at,reason,recheck_at,photo_updated_at)
		VALUES('person',$1,'photos',1,1,now(),'permission_denied',now()+interval '1 day',now())`, restricted); err != nil {
		t.Fatal(err)
	}
	work := map[string]int64{}
	for name, item := range map[string]struct{ subject, state string }{
		"pending": {gone, "pending"}, "ready": {gone, "ready"}, "running_job": {gone, "ready"},
		"normal": {normal, "pending"}, "restricted": {restricted, "pending"},
	} {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO work_items(kind,subject_key,user_id,state)
			VALUES($1,$2,$3,$4) RETURNING id`, name, item.subject, userID, item.state).Scan(&id); err != nil {
			t.Fatal(err)
		}
		work[name] = id
	}
	insertJob := func(kind, state, args string) int64 {
		t.Helper()
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO river_job(kind,args,queue,state)
			VALUES($1,$2::jsonb,'sync',$3) RETURNING id`, kind, args, state).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	queuedWorkJob := insertJob("ready", "available", fmt.Sprintf(`{"args":{"work_item_id":%d}}`, work["ready"]))
	runningWorkJob := insertJob("ready", "running", fmt.Sprintf(`{"args":{"work_item_id":%d}}`, work["running_job"]))
	photoBase := time.Now().UnixNano()%1_000_000_000 + 9_000_000_000_000_000_000
	for i, photo := range []struct {
		owner     string
		tombstone bool
	}{{normal, true}, {gone, false}, {normal, false}} {
		var tombstone *time.Time
		if photo.tombstone {
			now := time.Now()
			tombstone = &now
		}
		if _, err := pool.Exec(ctx, `INSERT INTO photos
			(id,owner_nsid,last_update,visibility,sizes,sizes_status,raw,content_hash,tombstoned_at)
			VALUES($1,$2,now(),'public','[]'::jsonb,'provisional','{}',decode(repeat('ab',32),'hex'),$3)`, photoBase+int64(i), photo.owner, tombstone); err != nil {
			t.Fatal(err)
		}
	}
	tombstoneJob := insertJob("photo.sizes", "available", fmt.Sprintf(`{"args":{"photo_id":%d}}`, photoBase))
	goneOwnerJob := insertJob("photo.facet", "scheduled", fmt.Sprintf(`{"args":{"photo_id":%d}}`, photoBase+1))
	normalPhotoJob := insertJob("photo.sizes", "available", fmt.Sprintf(`{"args":{"photo_id":%d}}`, photoBase+2))
	runningPhotoJob := insertJob("photo.sizes", "running", fmt.Sprintf(`{"args":{"photo_id":%d}}`, photoBase))

	publish := func(ctx context.Context, tx pgx.Tx, photoID int64) error {
		_, err := tx.Exec(ctx, `INSERT INTO outbox_events(topic,key,payload)
			VALUES('photo.sizes_resolved',$1,jsonb_build_object('photo_id',$2::bigint,'status','unavailable'))`, fmt.Sprint(photoID), photoID)
		return err
	}
	report, err := CleanupEntityWorkPool(ctx, pool, 1, publish)
	if err != nil || report.WorkItems != 2 || report.RiverJobs != 3 || report.PhotoJobs != 2 || report.Batches < 3 {
		t.Fatalf("cleanup report = %+v, %v", report, err)
	}
	checkWork := func(name, want string) {
		t.Helper()
		var state string
		if err := pool.QueryRow(ctx, `SELECT state FROM work_items WHERE id=$1`, work[name]).Scan(&state); err != nil || state != want {
			t.Fatalf("work %s = %s, %v; want %s", name, state, err, want)
		}
	}
	for _, name := range []string{"pending", "ready"} {
		checkWork(name, "cancelled")
	}
	checkWork("running_job", "ready")
	checkWork("normal", "pending")
	checkWork("restricted", "pending")
	for id, want := range map[int64]string{
		queuedWorkJob: "cancelled", runningWorkJob: "running", tombstoneJob: "cancelled",
		goneOwnerJob: "cancelled", normalPhotoJob: "available", runningPhotoJob: "running",
	} {
		var state string
		if err := pool.QueryRow(ctx, `SELECT state FROM river_job WHERE id=$1`, id).Scan(&state); err != nil || state != want {
			t.Fatalf("job %d = %s, %v; want %s", id, state, err, want)
		}
	}
	var eventCount int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events
		WHERE topic='photo.sizes_resolved' AND key=$1 AND payload->>'status'='unavailable'`, fmt.Sprint(photoBase)).Scan(&eventCount); err != nil || eventCount != 1 {
		t.Fatalf("sizes continuation events=%d err=%v", eventCount, err)
	}
	again, err := CleanupEntityWorkPool(ctx, pool, 1, publish)
	if err != nil || again.WorkItems != 0 || again.RiverJobs != 0 || again.PhotoJobs != 0 {
		t.Fatalf("repeat cleanup = %+v, %v", again, err)
	}
}

func TestCleanupEntityWorkRejectsInvalidInputs(t *testing.T) {
	for _, size := range []int{0, 501} {
		if _, err := CleanupEntityWorkPool(context.Background(), nil, size, cleanupNoopPublisher); err == nil {
			t.Fatalf("accepted nil pool and batch size %d", size)
		}
	}
}
