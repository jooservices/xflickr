package app

import (
	"context"
	"errors"
)

var ErrInvalidAdminQuota = errors.New("quota: invalid admin quota")

// KeyLimits are the configured limits of one Flickr API key.
type KeyLimits struct {
	Hourly    int64
	PerSecond int64
	Burst     int64
}

// AdminQuotaStore reads and updates quota configuration with an audit record.
type AdminQuotaStore interface {
	UsableHourly(context.Context) (int64, error)
	SetUsableHourly(context.Context, int64, int64) error
	SetKeyLimits(context.Context, int64, int64, KeyLimits) error
}

type AdminQuota struct{ Store AdminQuotaStore }

func (a AdminQuota) UsableHourly(ctx context.Context) (int64, error) {
	if a.Store == nil {
		return 0, errors.New("quota: admin store is required")
	}
	return a.Store.UsableHourly(ctx)
}

func (a AdminQuota) SetUsableHourly(ctx context.Context, actorID, value int64) error {
	if actorID <= 0 || value < 1 || value > 3600 {
		return ErrInvalidAdminQuota
	}
	if a.Store == nil {
		return errors.New("quota: admin store is required")
	}
	return a.Store.SetUsableHourly(ctx, actorID, value)
}

func (a AdminQuota) SetKeyLimits(ctx context.Context, actorID, keyID int64, limits KeyLimits) error {
	if actorID <= 0 || keyID <= 0 || limits.Hourly < 1 || limits.Hourly > 3600 || limits.PerSecond < 1 || limits.PerSecond > 3600 || limits.Burst < 1 || limits.Burst > 3600 {
		return ErrInvalidAdminQuota
	}
	if a.Store == nil {
		return errors.New("quota: admin store is required")
	}
	return a.Store.SetKeyLimits(ctx, actorID, keyID, limits)
}
