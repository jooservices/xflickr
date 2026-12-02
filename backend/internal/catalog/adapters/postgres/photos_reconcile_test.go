package postgres

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

type photoConfirmationDB struct {
	*repositoryTestDB
	statements []string
	args       [][]any
	failAt     int
	failure    error
}

func (d *photoConfirmationDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	d.statements = append(d.statements, sql)
	d.args = append(d.args, args)
	if d.failure != nil && len(d.statements) == d.failAt {
		return pgconn.CommandTag{}, d.failure
	}
	return pgconn.CommandTag{}, nil
}

func TestRefreshReconciledPhotosSortsDeduplicatesAndChunks(t *testing.T) {
	db := &photoConfirmationDB{repositoryTestDB: &repositoryTestDB{}}
	repo, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	repo, err = repo.WithWriteBatchSize(2)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	if err := repo.RefreshReconciledPhotos(t.Context(), "owner", []int64{4, 2, 1, 2, 3}, at); err != nil {
		t.Fatal(err)
	}
	if len(db.statements) != 2 || db.statements[0] != refreshReconciledPhotosSQL || db.statements[1] != refreshReconciledPhotosSQL {
		t.Fatalf("statements = %v", db.statements)
	}
	if db.args[0][0] != "owner" || !reflect.DeepEqual(db.args[0][1], []int64{1, 2}) || !reflect.DeepEqual(db.args[1][1], []int64{3, 4}) || !db.args[0][2].(time.Time).Equal(at) {
		t.Fatalf("scoped sorted chunks = %v", db.args)
	}
	if err := repo.RefreshReconciledPhotos(t.Context(), "owner", nil, at); err != nil {
		t.Fatal(err)
	}
	if len(db.statements) != 2 {
		t.Fatal("empty confirmation issued SQL")
	}
}

func TestRefreshReconciledPhotosRejectsInvalidScopeAndWrapsDBFailure(t *testing.T) {
	db := &photoConfirmationDB{repositoryTestDB: &repositoryTestDB{}}
	repo, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	for _, tc := range []struct {
		repo   *Repository
		ctx    context.Context
		person string
		ids    []int64
		at     time.Time
	}{
		{nil, t.Context(), "owner", []int64{1}, at},
		{repo, nil, "owner", []int64{1}, at},
		{repo, t.Context(), "", []int64{1}, at},
		{repo, t.Context(), "owner", []int64{1}, time.Time{}},
		{repo, t.Context(), "owner", []int64{0}, at},
	} {
		if err := tc.repo.RefreshReconciledPhotos(tc.ctx, tc.person, tc.ids, tc.at); err == nil {
			t.Fatalf("accepted invalid confirmation: %+v", tc)
		}
	}
	if len(db.statements) != 0 {
		t.Fatal("invalid confirmation issued SQL")
	}
	failure := errors.New("database unavailable")
	db.failure, db.failAt = failure, 1
	if err := repo.RefreshReconciledPhotos(t.Context(), "owner", []int64{1}, at); !errors.Is(err, failure) {
		t.Fatalf("database failure = %v", err)
	}
}
