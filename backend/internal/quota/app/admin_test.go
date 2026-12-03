package app

import (
	"context"
	"errors"
	"testing"
)

type fakeAdminQuotaStore struct {
	writes int
}

func (f *fakeAdminQuotaStore) UsableHourly(context.Context) (int64, error) { return 3400, nil }

func (f *fakeAdminQuotaStore) SetUsableHourly(context.Context, int64, int64) error {
	f.writes++
	return nil
}

func (f *fakeAdminQuotaStore) SetKeyLimits(context.Context, int64, int64, KeyLimits) error {
	f.writes++
	return nil
}

func TestAdminQuotaRejectsInvalidValuesBeforeWriting(t *testing.T) {
	store := &fakeAdminQuotaStore{}
	admin := AdminQuota{Store: store}
	for _, value := range []int64{0, 3601} {
		if err := admin.SetUsableHourly(t.Context(), 1, value); !errors.Is(err, ErrInvalidAdminQuota) {
			t.Fatalf("usable %d: %v", value, err)
		}
	}
	for _, limits := range []KeyLimits{{Hourly: 0, PerSecond: 4, Burst: 5}, {Hourly: 3601, PerSecond: 4, Burst: 5}, {Hourly: 3600, PerSecond: 0, Burst: 5}, {Hourly: 3600, PerSecond: 4, Burst: 3601}} {
		if err := admin.SetKeyLimits(t.Context(), 1, 42, limits); !errors.Is(err, ErrInvalidAdminQuota) {
			t.Fatalf("key limits %+v: %v", limits, err)
		}
	}
	if store.writes != 0 {
		t.Fatalf("invalid values performed %d writes", store.writes)
	}
	if value, err := admin.UsableHourly(t.Context()); err != nil || value != 3400 {
		t.Fatalf("read usable = %d, %v", value, err)
	}
	if err := admin.SetUsableHourly(t.Context(), 1, 3200); err != nil {
		t.Fatal(err)
	}
	if err := admin.SetKeyLimits(t.Context(), 1, 42, KeyLimits{Hourly: 3000, PerSecond: 3, Burst: 4}); err != nil {
		t.Fatal(err)
	}
	if store.writes != 2 {
		t.Fatalf("valid values performed %d writes", store.writes)
	}
}

func TestAdminQuotaRequiresAStore(t *testing.T) {
	admin := AdminQuota{}
	if _, err := admin.UsableHourly(t.Context()); err == nil {
		t.Fatal("read without store accepted")
	}
	if err := admin.SetUsableHourly(t.Context(), 1, 3400); err == nil {
		t.Fatal("global write without store accepted")
	}
	if err := admin.SetKeyLimits(t.Context(), 1, 1, KeyLimits{Hourly: 3600, PerSecond: 4, Burst: 5}); err == nil {
		t.Fatal("key write without store accepted")
	}
}
