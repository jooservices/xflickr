package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type cleanupFakePool struct {
	txs      []*cleanupFakeTx
	beginErr error
}

func (p *cleanupFakePool) Begin(context.Context) (pgx.Tx, error) {
	if p.beginErr != nil {
		return nil, p.beginErr
	}
	if len(p.txs) == 0 {
		return nil, errors.New("unexpected transaction")
	}
	tx := p.txs[0]
	p.txs = p.txs[1:]
	return tx, nil
}

type cleanupFakeTx struct {
	pgx.Tx
	ids       []int64
	queryErr  error
	scanErr   error
	rowsErr   error
	commitErr error
	execErrAt int
	execCount int
	committed bool
}

func (tx *cleanupFakeTx) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	tx.execCount++
	if tx.execCount == tx.execErrAt {
		return pgconn.CommandTag{}, errors.New("write failed")
	}
	return pgconn.NewCommandTag("UPDATE 2"), nil
}

func (tx *cleanupFakeTx) Query(context.Context, string, ...any) (pgx.Rows, error) {
	if tx.queryErr != nil {
		return nil, tx.queryErr
	}
	return &cleanupFakeRows{ids: tx.ids, scanErr: tx.scanErr, rowsErr: tx.rowsErr}, nil
}

func (tx *cleanupFakeTx) Commit(context.Context) error {
	tx.committed = true
	return tx.commitErr
}

func (tx *cleanupFakeTx) Rollback(context.Context) error { return nil }

type cleanupFakeRows struct {
	pgx.Rows
	ids     []int64
	index   int
	scanErr error
	rowsErr error
}

func (rows *cleanupFakeRows) Next() bool {
	if rows.index >= len(rows.ids) {
		return false
	}
	rows.index++
	return true
}

func (rows *cleanupFakeRows) Scan(dest ...any) error {
	if rows.scanErr != nil {
		return rows.scanErr
	}
	*dest[0].(*int64) = rows.ids[rows.index-1]
	return nil
}

func (rows *cleanupFakeRows) Err() error { return rows.rowsErr }
func (rows *cleanupFakeRows) Close()     {}

func TestCleanupEntityWorkPoolReportsActualCommittedCounts(t *testing.T) {
	pool := &cleanupFakePool{txs: []*cleanupFakeTx{
		{ids: []int64{10, 11}}, {}, {ids: []int64{20}}, {},
	}}
	report, err := CleanupEntityWorkPool(t.Context(), pool, 2)
	if err != nil || report.WorkItems != 2 || report.RiverJobs != 4 || report.PhotoJobs != 2 || report.Batches != 2 {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	if len(pool.txs) != 0 {
		t.Fatalf("unused transactions=%d", len(pool.txs))
	}
}

func TestCleanupEntityWorkPoolPreservesPartialCounts(t *testing.T) {
	t.Run("person error", func(t *testing.T) {
		pool := &cleanupFakePool{txs: []*cleanupFakeTx{{ids: []int64{10}}, {queryErr: errors.New("query failed")}}}
		report, err := CleanupEntityWorkPool(t.Context(), pool, 1)
		if err == nil || !strings.Contains(err.Error(), "after id 10") || report.WorkItems != 2 || report.Batches != 1 {
			t.Fatalf("report=%+v err=%v", report, err)
		}
	})
	t.Run("photo error", func(t *testing.T) {
		pool := &cleanupFakePool{txs: []*cleanupFakeTx{{}, {ids: []int64{20}}, {queryErr: errors.New("query failed")}}}
		report, err := CleanupEntityWorkPool(t.Context(), pool, 1)
		if err == nil || !strings.Contains(err.Error(), "after id 20") || report.PhotoJobs != 2 || report.Batches != 1 {
			t.Fatalf("report=%+v err=%v", report, err)
		}
	})
}

func TestCleanupEntityWorkPoolRejectsInvalidInput(t *testing.T) {
	for _, tc := range []struct {
		ctx  context.Context
		pool cleanupBeginner
		size int
	}{{nil, &cleanupFakePool{}, 1}, {t.Context(), nil, 1}, {t.Context(), &cleanupFakePool{}, 0}, {t.Context(), &cleanupFakePool{}, 501}} {
		if _, err := CleanupEntityWorkPool(tc.ctx, tc.pool, tc.size); err == nil {
			t.Fatalf("accepted invalid input %+v", tc)
		}
	}
}

func TestCleanupBatchesRollbackOnDatabaseErrors(t *testing.T) {
	tests := []struct {
		name     string
		photo    bool
		tx       cleanupFakeTx
		beginErr bool
	}{
		{"person begin", false, cleanupFakeTx{}, true},
		{"person lock setting", false, cleanupFakeTx{execErrAt: 1}, false},
		{"person query", false, cleanupFakeTx{queryErr: errors.New("query failed")}, false},
		{"person scan", false, cleanupFakeTx{ids: []int64{1}, scanErr: errors.New("scan failed")}, false},
		{"person rows", false, cleanupFakeTx{rowsErr: errors.New("rows failed")}, false},
		{"person River update", false, cleanupFakeTx{ids: []int64{1}, execErrAt: 2}, false},
		{"person work update", false, cleanupFakeTx{ids: []int64{1}, execErrAt: 3}, false},
		{"person commit", false, cleanupFakeTx{ids: []int64{1}, commitErr: errors.New("commit failed")}, false},
		{"person empty commit", false, cleanupFakeTx{commitErr: errors.New("commit failed")}, false},
		{"photo begin", true, cleanupFakeTx{}, true},
		{"photo lock setting", true, cleanupFakeTx{execErrAt: 1}, false},
		{"photo query", true, cleanupFakeTx{queryErr: errors.New("query failed")}, false},
		{"photo scan", true, cleanupFakeTx{ids: []int64{1}, scanErr: errors.New("scan failed")}, false},
		{"photo rows", true, cleanupFakeTx{rowsErr: errors.New("rows failed")}, false},
		{"photo update", true, cleanupFakeTx{ids: []int64{1}, execErrAt: 2}, false},
		{"photo commit", true, cleanupFakeTx{ids: []int64{1}, commitErr: errors.New("commit failed")}, false},
		{"photo empty commit", true, cleanupFakeTx{commitErr: errors.New("commit failed")}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pool := &cleanupFakePool{txs: []*cleanupFakeTx{&tc.tx}}
			if tc.beginErr {
				pool.beginErr = errors.New("begin failed")
			}
			var err error
			if tc.photo {
				_, _, err = cleanupPhotoBatch(t.Context(), pool, 0, 1)
			} else {
				_, _, _, err = cleanupPersonBatch(t.Context(), pool, 0, 1)
			}
			if err == nil {
				t.Fatal("database error was ignored")
			}
		})
	}
}
