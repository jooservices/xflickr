package postgres

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type fakeCounterDB struct {
	tx  *fakeCounterTx
	err error
}

func (d fakeCounterDB) Begin(context.Context) (pgx.Tx, error) {
	if d.err != nil {
		return nil, d.err
	}
	return d.tx, nil
}

type fakeCounterTx struct {
	pgx.Tx
	rows      []fakeCounterRow
	call      int
	commitErr error
	committed bool
	execErr   error
	missing   bool
}

func (tx *fakeCounterTx) QueryRow(context.Context, string, ...any) pgx.Row {
	if tx.call >= len(tx.rows) {
		return fakeCounterRow{err: errors.New("unexpected counter query")}
	}
	row := tx.rows[tx.call]
	tx.call++
	return row
}

func (tx *fakeCounterTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	if tx.execErr != nil {
		return pgconn.CommandTag{}, tx.execErr
	}
	if tx.missing {
		return pgconn.NewCommandTag("UPDATE 0"), nil
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (tx *fakeCounterTx) Commit(context.Context) error {
	tx.committed = tx.commitErr == nil
	return tx.commitErr
}

func (tx *fakeCounterTx) Rollback(context.Context) error { return nil }

type fakeCounterRow struct {
	value any
	err   error
}

func (r fakeCounterRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	switch target := dest[0].(type) {
	case *bool:
		*target = r.value.(bool)
	case *int64:
		*target = r.value.(int64)
	}
	return nil
}

func TestCounterReconcilerReturnsDriftAndCommits(t *testing.T) {
	tx := &fakeCounterTx{rows: []fakeCounterRow{{value: true}, {value: int64(2)}, {value: int64(3)}, {value: int64(4)}, {value: int64(5)}}}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	reconciler := CounterReconciler{db: fakeCounterDB{tx: tx}, logger: logger}
	got, err := reconciler.Reconcile(t.Context())
	if err != nil || got.WorkItemGroups != 2 || got.RiverJobGroups != 3 || got.PrunedCompletionBuckets != 4 || got.CompletionBucketGroups != 5 || !tx.committed {
		t.Fatalf("Reconcile = %+v, %v, committed=%v; want 2/3/4/5 and commit", got, err, tx.committed)
	}
}

func TestCounterReconcilerReportsFailures(t *testing.T) {
	boom := errors.New("database unavailable")
	tests := []struct {
		name string
		db   counterDB
		want string
	}{
		{"begin", fakeCounterDB{err: boom}, "begin counter reconciliation"},
		{"lock", fakeCounterDB{tx: &fakeCounterTx{rows: []fakeCounterRow{{err: boom}}}}, "lock counter reconciliation"},
		{"busy", fakeCounterDB{tx: &fakeCounterTx{rows: []fakeCounterRow{{value: false}}}}, ErrCounterReconcileBusy.Error()},
		{"work", fakeCounterDB{tx: &fakeCounterTx{rows: []fakeCounterRow{{value: true}, {err: boom}}}}, "reconcile work item counters"},
		{"river", fakeCounterDB{tx: &fakeCounterTx{rows: []fakeCounterRow{{value: true}, {value: int64(0)}, {err: boom}}}}, "reconcile river job counters"},
		{"prune", fakeCounterDB{tx: &fakeCounterTx{rows: []fakeCounterRow{{value: true}, {value: int64(0)}, {value: int64(0)}, {err: boom}}}}, "prune completion buckets"},
		{"buckets", fakeCounterDB{tx: &fakeCounterTx{rows: []fakeCounterRow{{value: true}, {value: int64(0)}, {value: int64(0)}, {value: int64(0)}, {err: boom}}}}, "reconcile completion buckets"},
		{"mark", fakeCounterDB{tx: &fakeCounterTx{rows: []fakeCounterRow{{value: true}, {value: int64(0)}, {value: int64(0)}, {value: int64(0)}, {value: int64(0)}}, execErr: boom}}, "mark counters initialized"},
		{"missing state", fakeCounterDB{tx: &fakeCounterTx{rows: []fakeCounterRow{{value: true}, {value: int64(0)}, {value: int64(0)}, {value: int64(0)}, {value: int64(0)}}, missing: true}}, "counter state is missing"},
		{"commit", fakeCounterDB{tx: &fakeCounterTx{rows: []fakeCounterRow{{value: true}, {value: int64(0)}, {value: int64(0)}, {value: int64(0)}, {value: int64(0)}}, commitErr: boom}}, "commit counter reconciliation"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := (CounterReconciler{db: test.db}).Reconcile(t.Context())
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Reconcile error = %v, want %q", err, test.want)
			}
		})
	}
	if _, err := (CounterReconciler{}).Reconcile(t.Context()); err == nil {
		t.Fatal("missing database should fail")
	}
	if _, err := (CounterReconciler{db: fakeCounterDB{}}).Reconcile(nil); err == nil {
		t.Fatal("missing context should fail")
	}
	if NewCounterReconciler(nil, nil).db != nil {
		t.Fatal("nil pool should not produce a database adapter")
	}
	if NewCounterReconciler(&pgxpool.Pool{}, nil).db == nil {
		t.Fatal("pool should be retained by the adapter")
	}
}
