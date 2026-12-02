package postgres

import (
	"context"
	"fmt"
	"testing"
	"time"

	catalogpg "github.com/jooservices/xflickr/internal/catalog/adapters/postgres"
	catalog "github.com/jooservices/xflickr/internal/catalog/domain"
)

func TestReconcilePreservesUnchangedPhotoSeenDuringScan(t *testing.T) {
	pool := openEngineTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	userID := insertInterestTestUser(t, ctx, pool)
	suffix := time.Now().UnixNano()
	person := fmt.Sprintf("reconcile-seen-%d", suffix)
	photoID := suffix
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_, _ = pool.Exec(cleanup, `DELETE FROM crawl_interests WHERE user_id=$1 AND person_nsid=$2`, userID, person)
		_, _ = pool.Exec(cleanup, `DELETE FROM photos WHERE id=$1`, photoID)
		_, _ = pool.Exec(cleanup, `DELETE FROM people WHERE nsid=$1`, person)
	})
	repo, err := catalogpg.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertPeople(ctx, []catalog.Person{{NSID: person, Username: person}}); err != nil {
		t.Fatal(err)
	}
	photo := catalog.Photo{ID: photoID, OwnerNSID: person, LastUpdate: time.Now().UTC(), Visibility: catalog.VisibilityPublic, Raw: []byte(`{"id":"present"}`)}
	if err := repo.UpsertPhotos(ctx, []catalog.Photo{photo}); err != nil {
		t.Fatal(err)
	}
	scannedAt := time.Now().UTC().Truncate(time.Second)
	if _, err := pool.Exec(ctx, `UPDATE photos SET last_seen_at=$2 WHERE id=$1`, photoID, scannedAt.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO crawl_interests(user_id,person_nsid,depth,via) VALUES($1,$2,0,'test')`, userID, person); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertPhotos(ctx, []catalog.Photo{photo}); err != nil {
		t.Fatal(err)
	}
	if err := repo.RefreshReconciledPhotos(ctx, person, []int64{photoID}, scannedAt); err != nil {
		t.Fatal(err)
	}
	if err := (reconcileTx{tx: pool}).Complete(ctx, userID, person, scannedAt, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var tombstoned bool
	if err := pool.QueryRow(ctx, `SELECT tombstoned_at IS NOT NULL FROM photos WHERE id=$1`, photoID).Scan(&tombstoned); err != nil {
		t.Fatal(err)
	}
	if tombstoned {
		t.Fatal("photo present in the reconciliation scan was tombstoned")
	}
}
