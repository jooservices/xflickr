package postgres

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	catalogpg "github.com/jooservices/xflickr/internal/catalog/adapters/postgres"
	catalog "github.com/jooservices/xflickr/internal/catalog/domain"
)

const (
	isolationWorkers = 12
	isolationRounds  = 30
	isolationBatch   = 200
)

// writePageBatches runs concurrent page-commit-shaped transactions without any
// retry and returns how many were cancelled with SQLSTATE 40001. Every worker
// upserts its owner and a batch of photos whose ids overlap the other workers',
// the shape of the crawl page commit that failed on production (JOOXF-532).
func writePageBatches(t *testing.T, pool *pgxpool.Pool, level pgx.TxIsoLevel) int64 {
	t.Helper()
	base := time.Now().UnixNano() % 1_000_000_000 * 1000
	pattern := fmt.Sprintf("iso-%d-%%", base)
	t.Cleanup(func() {
		ctx := context.Background()
		if _, err := pool.Exec(ctx, `DELETE FROM photos WHERE owner_nsid LIKE $1`, pattern); err != nil {
			t.Errorf("remove committed fixture photos: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM people WHERE nsid LIKE $1`, pattern); err != nil {
			t.Errorf("remove committed fixture people: %v", err)
		}
	})
	var conflicts atomic.Int64
	var wg sync.WaitGroup
	for worker := range isolationWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			owner := fmt.Sprintf("iso-%d-%d@N00", base, worker)
			for round := range isolationRounds {
				err := writeOnePage(t, pool, level, owner, base+int64(round*40+worker*10))
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) && pgErr.Code == "40001" {
					conflicts.Add(1)
					continue
				}
				if err != nil {
					t.Errorf("page commit at %v: %v", level, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	return conflicts.Load()
}

func writeOnePage(t *testing.T, pool *pgxpool.Pool, level pgx.TxIsoLevel, owner string, firstID int64) error {
	t.Helper()
	ctx := t.Context()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: level})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	repository, err := catalogpg.New(tx)
	if err != nil {
		return err
	}
	if err := repository.UpsertPeople(ctx, []catalog.Person{{NSID: owner, Username: owner}}); err != nil {
		return err
	}
	photos := make([]catalog.Photo, 0, isolationBatch)
	for offset := range isolationBatch {
		photos = append(photos, catalog.Photo{
			ID: firstID + int64(offset), OwnerNSID: owner, LastUpdate: time.Now().UTC(),
			Visibility: catalog.VisibilityPublic, Raw: []byte(`{"id":"iso"}`),
		})
	}
	if err := repository.UpsertPhotos(ctx, photos); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// At READ COMMITTED the crawl page commit never raises a serialization failure.
// SERIALIZABLE is measured alongside it to show what the change removes; its
// count depends on timing, so only the READ COMMITTED count is asserted.
func TestConcurrentPageCommitsRaiseNoSerializationFailureAtReadCommitted(t *testing.T) {
	pool := openEngineTestPool(t)
	serializable := writePageBatches(t, pool, pgx.Serializable)
	readCommitted := writePageBatches(t, pool, pgx.ReadCommitted)
	t.Logf("serialization failures over %d concurrent page commits: serializable=%d read committed=%d",
		isolationWorkers*isolationRounds, serializable, readCommitted)
	if readCommitted != 0 {
		t.Fatalf("read committed page commits raised %d serialization failures, want 0", readCommitted)
	}
}
