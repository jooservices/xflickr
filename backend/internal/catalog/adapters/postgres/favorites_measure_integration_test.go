package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type measuredFavoritesDB struct {
	*pgxpool.Pool
	statements int
	calls      int
	affected   int64
}

func (m *measuredFavoritesDB) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	m.statements++
	m.calls++
	tag, err := m.Pool.Exec(ctx, query, args...)
	m.affected += tag.RowsAffected()
	return tag, err
}

func (m *measuredFavoritesDB) SendBatch(ctx context.Context, batch *pgx.Batch) pgx.BatchResults {
	m.statements += batch.Len()
	m.calls++
	return measuredBatchResults{BatchResults: m.Pool.SendBatch(ctx, batch), owner: m}
}

type measuredBatchResults struct {
	pgx.BatchResults
	owner *measuredFavoritesDB
}

func (r measuredBatchResults) Exec() (pgconn.CommandTag, error) {
	tag, err := r.BatchResults.Exec()
	r.owner.affected += tag.RowsAffected()
	return tag, err
}

func TestMeasureFavorites500(t *testing.T) {
	ctx, pool, _, person, ids, now := openFavoritesFixture(t, 500)
	favorites := make([]Favorite, len(ids))
	for i, id := range ids {
		favorites[i] = Favorite{PersonNSID: person, PhotoID: id, FaveDate: now.Add(time.Duration(i) * time.Microsecond), SeenAt: now}
	}
	measured := &measuredFavoritesDB{Pool: pool}
	repository, err := New(measured)
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"insert", "refresh"} {
		if run == "refresh" {
			for i := range favorites {
				favorites[i].SeenAt = now.Add(time.Minute)
			}
		}
		measured.statements, measured.calls, measured.affected = 0, 0, 0
		var before string
		if err := pool.QueryRow(ctx, `SELECT pg_current_wal_lsn()::text`).Scan(&before); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if err := repository.UpsertFavoritesBatch(ctx, favorites); err != nil {
			t.Fatal(err)
		}
		elapsed := time.Since(start)
		var wal int64
		if err := pool.QueryRow(ctx, `SELECT pg_wal_lsn_diff(pg_current_wal_lsn(), $1::pg_lsn)::bigint`, before).Scan(&wal); err != nil {
			t.Fatal(err)
		}
		var rows int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM favorites WHERE person_nsid=$1`, person).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		t.Logf("phase=%s statements=%d client_calls=%d total_rows=%d rows_written=%d wal_bytes=%d elapsed_ms=%.3f", run, measured.statements, measured.calls, rows, measured.affected, wal, float64(elapsed.Microseconds())/1000)
	}
}
