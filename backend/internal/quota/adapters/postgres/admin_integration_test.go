package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jooservices/xflickr/internal/quota/app"
)

func TestAdminQuotaAppliesImmediatelyAndAuditsChanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := budgetIntegrationPool(t)
	setBudgetSetting(ctx, t, pool, "usable_hourly_quota", "3400")
	keyID := insertBudgetAPIKey(ctx, t, pool, 3600)
	admin := AdminQuota{Pool: pool}
	budgets := Budgets{Pool: pool}
	actorID := time.Now().UnixNano()

	if err := admin.SetUsableHourly(ctx, actorID, 3200); err != nil {
		t.Fatal(err)
	}
	if value, err := admin.UsableHourly(ctx); err != nil || value != 3200 {
		t.Fatalf("usable threshold = %d, %v", value, err)
	}
	if budget, err := budgets.Budget(ctx, keyID); err != nil || budget.HourlyLimit != 3200 {
		t.Fatalf("budget after threshold change = %+v, %v", budget, err)
	}
	if err := admin.SetKeyLimits(ctx, actorID, keyID, app.KeyLimits{Hourly: 3000, PerSecond: 3, Burst: 4}); err != nil {
		t.Fatal(err)
	}
	if budget, err := budgets.Budget(ctx, keyID); err != nil || budget.HourlyLimit != 3000 || budget.PerSecondRate != 3 || budget.Burst != 4 {
		t.Fatalf("budget after key change = %+v, %v", budget, err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE actor=$1 AND action IN ('quota.settings.updated','quota.key.updated') AND target IN ('app_settings:usable_hourly_quota',$2)`, fmt.Sprintf("admin:%d", actorID), fmt.Sprintf("api_keys:%d", keyID)).Scan(&count); err != nil || count != 2 {
		t.Fatalf("audit count = %d, %v", count, err)
	}
}

func TestAdminQuotaReportsMissingKeyAndDatabaseErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := budgetIntegrationPool(t)
	admin := AdminQuota{Pool: pool}
	if err := admin.SetKeyLimits(ctx, 1, -1, app.KeyLimits{Hourly: 3600, PerSecond: 4, Burst: 5}); !errors.Is(err, app.ErrKeyNotFound) {
		t.Fatalf("missing key error = %v", err)
	}
	setBudgetSetting(ctx, t, pool, "usable_hourly_quota", `"invalid"`)
	if _, err := admin.UsableHourly(ctx); err == nil {
		t.Fatal("invalid setting accepted")
	}
	if _, err := (AdminQuota{}).UsableHourly(ctx); err == nil {
		t.Fatal("read without database accepted")
	}
	if err := (AdminQuota{}).SetUsableHourly(ctx, 1, 3400); err == nil {
		t.Fatal("global write without database accepted")
	}
	if err := (AdminQuota{}).SetKeyLimits(ctx, 1, 1, app.KeyLimits{Hourly: 3600, PerSecond: 4, Burst: 5}); err == nil {
		t.Fatal("key write without database accepted")
	}
	closed, err := pgxpool.NewWithConfig(ctx, pool.Config())
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	broken := AdminQuota{Pool: closed}
	if _, err := broken.UsableHourly(ctx); err == nil {
		t.Fatal("read from closed database accepted")
	}
	if err := broken.SetUsableHourly(ctx, 1, 3400); err == nil {
		t.Fatal("global write to closed database accepted")
	}
	if err := broken.SetKeyLimits(ctx, 1, 1, app.KeyLimits{Hourly: 3600, PerSecond: 4, Burst: 5}); err == nil {
		t.Fatal("key write to closed database accepted")
	}
}
