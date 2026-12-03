package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jooservices/xflickr/internal/quota/app"
)

type adminPool interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

// AdminQuota stores admin configuration and its audit record atomically.
// Transaction-local SQL keeps the locked update and audit insert in one commit.
type AdminQuota struct{ Pool adminPool }

var (
	_ app.AdminQuotaStore = AdminQuota{}
	_ adminPool           = (*pgxpool.Pool)(nil)
)

func (a AdminQuota) UsableHourly(ctx context.Context) (int64, error) {
	if a.Pool == nil {
		return 0, errors.New("quota: admin database is required")
	}
	var raw []byte
	if err := a.Pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key='usable_hourly_quota'`).Scan(&raw); err != nil {
		return 0, fmt.Errorf("quota: read usable threshold: %w", err)
	}
	var value int64
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, fmt.Errorf("quota: decode usable threshold: %w", err)
	}
	return value, nil
}

func (a AdminQuota) SetUsableHourly(ctx context.Context, actorID, value int64) error {
	if a.Pool == nil {
		return errors.New("quota: admin database is required")
	}
	tx, err := a.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var old []byte
	if err := tx.QueryRow(ctx, `SELECT value FROM app_settings WHERE key='usable_hourly_quota' FOR UPDATE`).Scan(&old); err != nil {
		return fmt.Errorf("quota: lock usable threshold: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app_settings SET value=to_jsonb($1::bigint) WHERE key='usable_hourly_quota'`, value); err != nil {
		return fmt.Errorf("quota: update usable threshold: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO audit_events(actor,action,target,detail) VALUES ($1,'quota.settings.updated','app_settings:usable_hourly_quota',jsonb_build_object('old', $2::jsonb, 'new', $3::bigint))`, fmt.Sprintf("admin:%d", actorID), string(old), value); err != nil {
		return fmt.Errorf("quota: audit usable threshold: %w", err)
	}
	return tx.Commit(ctx)
}

func (a AdminQuota) SetKeyLimits(ctx context.Context, actorID, keyID int64, limits app.KeyLimits) error {
	if a.Pool == nil {
		return errors.New("quota: admin database is required")
	}
	tx, err := a.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var old app.KeyLimits
	err = tx.QueryRow(ctx, `SELECT per_hour_limit, per_second_limit, burst FROM api_keys WHERE id=$1 AND status='valid' FOR UPDATE`, keyID).Scan(&old.Hourly, &old.PerSecond, &old.Burst)
	if errors.Is(err, pgx.ErrNoRows) {
		return app.ErrKeyNotFound
	}
	if err != nil {
		return fmt.Errorf("quota: lock key limits: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE api_keys SET per_hour_limit=$2, per_second_limit=$3, burst=$4 WHERE id=$1`, keyID, limits.Hourly, limits.PerSecond, limits.Burst); err != nil {
		return fmt.Errorf("quota: update key limits: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO audit_events(actor,action,target,detail) VALUES ($1,'quota.key.updated',$2,jsonb_build_object('old',jsonb_build_object('per_hour_limit',$3::bigint,'per_second_limit',$4::bigint,'burst',$5::bigint),'new',jsonb_build_object('per_hour_limit',$6::bigint,'per_second_limit',$7::bigint,'burst',$8::bigint)))`, fmt.Sprintf("admin:%d", actorID), fmt.Sprintf("api_keys:%d", keyID), old.Hourly, old.PerSecond, old.Burst, limits.Hourly, limits.PerSecond, limits.Burst); err != nil {
		return fmt.Errorf("quota: audit key limits: %w", err)
	}
	return tx.Commit(ctx)
}
