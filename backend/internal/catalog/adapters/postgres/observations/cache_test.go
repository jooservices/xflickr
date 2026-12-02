package observations

import (
	"context"
	"testing"
	"time"

	"github.com/jooservices/xflickr/internal/catalog/app"
	"github.com/jooservices/xflickr/internal/catalog/domain"
)

func TestCacheSkipsOnlyCommittedUnexpiredScope(t *testing.T) {
	cache := NewCache()
	now := time.Now()
	cache.now = func() time.Time { return now }
	cache.Configure(2, time.Minute)
	exec := &recordingExec{}
	o := observer{db: exec, chunkSize: 1, cache: cache}
	facts := photoFacts(2)
	if err := o.ObserveMany(context.Background(), facts); err != nil || len(exec.args) != 2 {
		t.Fatalf("uncached observations: %v, statements=%d", err, len(exec.args))
	}
	// A successful SQL call inside an uncommitted transaction cannot populate the cache.
	exec.args = nil
	if err := o.ObserveMany(context.Background(), facts); err != nil || len(exec.args) != 2 {
		t.Fatalf("uncommitted observations skipped: %v, statements=%d", err, len(exec.args))
	}
	cache.Remember(1, 2, nil, []domain.Photo{{ID: 1}, {ID: 2}})
	exec.args = nil
	if err := o.ObserveMany(context.Background(), facts); err != nil || len(exec.args) != 0 {
		t.Fatalf("committed observations written again: %v, statements=%d", err, len(exec.args))
	}
	if err := o.ObserveMany(context.Background(), []app.Observation{{UserID: 1, FlickrAccountID: 3, RecordKind: "photo", RecordID: "1"}}); err != nil || len(exec.args) != 1 {
		t.Fatalf("different account skipped: %v, statements=%d", err, len(exec.args))
	}
	now = now.Add(time.Minute)
	exec.args = nil
	if err := o.ObserveMany(context.Background(), facts[:1]); err != nil || len(exec.args) != 1 {
		t.Fatalf("expired observation skipped: %v, statements=%d", err, len(exec.args))
	}
	cache.Configure(0, time.Minute)
	exec.args = nil
	if err := o.ObserveMany(context.Background(), facts[:1]); err != nil || len(exec.args) != 1 {
		t.Fatalf("disabled cache skipped: %v, statements=%d", err, len(exec.args))
	}
}

func TestCacheEvictsOldest(t *testing.T) {
	cache := NewCache()
	cache.Configure(1, time.Minute)
	cache.Remember(1, 2, nil, []domain.Photo{{ID: 1}, {ID: 2}})
	if cache.Has(app.Observation{UserID: 1, FlickrAccountID: 2, RecordKind: "photo", RecordID: "1"}) ||
		!cache.Has(app.Observation{UserID: 1, FlickrAccountID: 2, RecordKind: "photo", RecordID: "2"}) {
		t.Fatal("cache did not enforce bound")
	}
}

func TestCacheSuppressesRepeatFiveHundredObservations(t *testing.T) {
	cache := NewCache()
	cache.Configure(500, time.Minute)
	exec := &recordingExec{}
	writer := observer{db: exec, chunkSize: 125, cache: cache}
	facts := photoFacts(500)
	if err := writer.ObserveMany(t.Context(), facts); err != nil || len(exec.args) != 4 {
		t.Fatalf("initial observation statements=%d err=%v, want 4", len(exec.args), err)
	}
	photos := make([]domain.Photo, 500)
	for i := range photos {
		photos[i].ID = int64(i + 1)
	}
	cache.Remember(1, 2, nil, photos)
	exec.args = nil
	if err := writer.ObserveMany(t.Context(), facts); err != nil || len(exec.args) != 0 {
		t.Fatalf("cached observation statements=%d err=%v, want 0", len(exec.args), err)
	}
}

func TestCacheReconfiguresAndRefreshesCommittedKeys(t *testing.T) {
	cache := NewCache()
	now := time.Now()
	cache.now = func() time.Time { return now }
	cache.Configure(3, time.Minute)
	cache.Remember(1, 2, []domain.Person{{NSID: ""}, {NSID: "p"}}, []domain.Photo{{ID: 1}, {ID: 2}})
	cache.Remember(1, 2, []domain.Person{{NSID: "p"}}, nil)
	cache.Configure(1, time.Minute)
	person := app.Observation{UserID: 1, FlickrAccountID: 2, RecordKind: "person", RecordID: "p"}
	if !cache.Has(person) {
		t.Fatal("recent committed person was evicted")
	}
	now = now.Add(time.Minute)
	if cache.Has(person) {
		t.Fatal("expired committed person was retained")
	}
	cache.Remember(1, 2, []domain.Person{{NSID: "p"}}, nil)
	cache.Configure(0, time.Minute)
	cache.Remember(1, 2, []domain.Person{{NSID: "p"}}, nil)
	if cache.Has(person) {
		t.Fatal("disabled cache retained entry")
	}
}
