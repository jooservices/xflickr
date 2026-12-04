package roles

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jooservices/xflickr/internal/platform/config"
)

func TestConfiguredEntityCleanupRejectsBadDatabase(t *testing.T) {
	setCheckpointRepairDatabaseEnv(t)
	t.Setenv("DB_PORT", "invalid")
	if _, err := CleanupEntityWork(t.Context(), 1); err == nil {
		t.Fatal("invalid database configuration accepted")
	}
	t.Setenv("DB_PORT", "5432")
	previous := openRoleDatabase
	openRoleDatabase = func(context.Context, config.DBConfig) (*pgxpool.Pool, error) {
		return nil, errors.New("database unavailable")
	}
	t.Cleanup(func() { openRoleDatabase = previous })
	if _, err := CleanupEntityWork(t.Context(), 1); err == nil {
		t.Fatal("database open error ignored")
	}
}

func TestConfiguredEntityCleanupReportsCountsAndPartialFailure(t *testing.T) {
	setCheckpointRepairDatabaseEnv(t)
	withIdleRolePool(t)
	previous := cleanupEntityWorkPool
	var calls int
	cleanupEntityWorkPool = func(_ context.Context, pool *pgxpool.Pool, size int) (EntityCleanupReport, error) {
		if pool == nil || size != 500 {
			t.Fatalf("pool=%v size=%d", pool, size)
		}
		calls++
		if calls == 1 {
			return EntityCleanupReport{WorkItems: 2, RiverJobs: 3}, nil
		}
		return EntityCleanupReport{WorkItems: 1}, errors.New("locked batch")
	}
	t.Cleanup(func() { cleanupEntityWorkPool = previous })
	report, err := CleanupEntityWork(t.Context(), 500)
	if err != nil || report.WorkItems != 2 || report.RiverJobs != 3 {
		t.Fatalf("first report=%+v err=%v", report, err)
	}
	report, err = CleanupEntityWork(t.Context(), 500)
	if err == nil || report.WorkItems != 1 || calls != 2 {
		t.Fatalf("partial report=%+v err=%v calls=%d", report, err, calls)
	}
}
