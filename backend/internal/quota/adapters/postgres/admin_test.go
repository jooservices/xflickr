package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jooservices/xflickr/internal/quota/app"
)

type adminRowFake struct {
	err error
	raw []byte
}

func (r adminRowFake) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) == 1 {
		raw := r.raw
		if raw == nil {
			raw = []byte("3400")
		}
		*dest[0].(*[]byte) = raw
	} else {
		*dest[0].(*int64) = 3600
		*dest[1].(*int64) = 4
		*dest[2].(*int64) = 5
	}
	return nil
}

type adminTxFake struct {
	pgx.Tx
	rowErr    error
	execErrAt int
	commitErr error
	execs     int
}

func (f *adminTxFake) QueryRow(context.Context, string, ...any) pgx.Row {
	return adminRowFake{err: f.rowErr}
}

func (f *adminTxFake) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	f.execs++
	if f.execs == f.execErrAt {
		return pgconn.CommandTag{}, errors.New("write failed")
	}
	return pgconn.CommandTag{}, nil
}

func (f *adminTxFake) Commit(context.Context) error   { return f.commitErr }
func (f *adminTxFake) Rollback(context.Context) error { return nil }

type adminPoolFake struct {
	tx  pgx.Tx
	err error
	raw []byte
}

func (f adminPoolFake) QueryRow(context.Context, string, ...any) pgx.Row {
	return adminRowFake{err: f.err, raw: f.raw}
}

func TestAdminQuotaUnitSuccessAndReadErrors(t *testing.T) {
	ctx := t.Context()
	globalTx := &adminTxFake{}
	admin := AdminQuota{Pool: adminPoolFake{tx: globalTx}}
	if value, err := admin.UsableHourly(ctx); err != nil || value != 3400 {
		t.Fatalf("usable quota = %d, %v", value, err)
	}
	if err := admin.SetUsableHourly(ctx, 7, 3200); err != nil || globalTx.execs != 2 {
		t.Fatalf("set usable quota: %v, execs=%d", err, globalTx.execs)
	}
	keyTx := &adminTxFake{}
	admin.Pool = adminPoolFake{tx: keyTx}
	if err := admin.SetKeyLimits(ctx, 7, 42, app.KeyLimits{Hourly: 3000, PerSecond: 3, Burst: 4}); err != nil || keyTx.execs != 2 {
		t.Fatalf("set key limits: %v, execs=%d", err, keyTx.execs)
	}
	if _, err := (AdminQuota{Pool: adminPoolFake{raw: []byte(`"invalid"`)}}).UsableHourly(ctx); err == nil {
		t.Fatal("invalid JSON setting accepted")
	}
	if _, err := (AdminQuota{Pool: adminPoolFake{err: errors.New("read failed")}}).UsableHourly(ctx); err == nil {
		t.Fatal("read error ignored")
	}
	if err := (AdminQuota{Pool: adminPoolFake{tx: &adminTxFake{rowErr: pgx.ErrNoRows}}}).SetKeyLimits(ctx, 7, 42, app.KeyLimits{Hourly: 3000, PerSecond: 3, Burst: 4}); !errors.Is(err, app.ErrKeyNotFound) {
		t.Fatalf("missing key error = %v", err)
	}
	if _, err := (AdminQuota{}).UsableHourly(ctx); err == nil {
		t.Fatal("missing database read accepted")
	}
	if err := (AdminQuota{}).SetUsableHourly(ctx, 7, 3200); err == nil {
		t.Fatal("missing database global update accepted")
	}
	if err := (AdminQuota{}).SetKeyLimits(ctx, 7, 42, app.KeyLimits{Hourly: 3000, PerSecond: 3, Burst: 4}); err == nil {
		t.Fatal("missing database key update accepted")
	}
}

func (f adminPoolFake) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) {
	return f.tx, f.err
}

func TestAdminQuotaTransactionErrors(t *testing.T) {
	for _, test := range []struct {
		name string
		pool adminPoolFake
	}{
		{name: "begin", pool: adminPoolFake{err: errors.New("begin failed")}},
		{name: "lock", pool: adminPoolFake{tx: &adminTxFake{rowErr: errors.New("lock failed")}}},
		{name: "update", pool: adminPoolFake{tx: &adminTxFake{execErrAt: 1}}},
		{name: "audit", pool: adminPoolFake{tx: &adminTxFake{execErrAt: 2}}},
		{name: "commit", pool: adminPoolFake{tx: &adminTxFake{commitErr: errors.New("commit failed")}}},
	} {
		t.Run("global "+test.name, func(t *testing.T) {
			if err := (AdminQuota{Pool: test.pool}).SetUsableHourly(t.Context(), 1, 3200); err == nil {
				t.Fatal("transaction error ignored")
			}
		})
		t.Run("key "+test.name, func(t *testing.T) {
			pool := test.pool
			if tx, ok := pool.tx.(*adminTxFake); ok {
				copyTx := *tx
				copyTx.execs = 0
				pool.tx = &copyTx
			}
			if err := (AdminQuota{Pool: pool}).SetKeyLimits(t.Context(), 1, 42, app.KeyLimits{Hourly: 3000, PerSecond: 3, Burst: 4}); err == nil {
				t.Fatal("transaction error ignored")
			}
		})
	}
}
