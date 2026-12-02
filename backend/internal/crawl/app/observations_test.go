package app

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	catalog "github.com/jooservices/xflickr/internal/catalog/domain"
	"github.com/jooservices/xflickr/internal/crawl/domain"
	settingsdomain "github.com/jooservices/xflickr/internal/settings/domain"
)

type resolvingFlickr struct {
	*fakeFlickr
	err error
}

func (f resolvingFlickr) Resolve(_ context.Context, r Request) (Request, error) {
	r.KeyID = 10
	r.AccountID = 20
	return r, f.err
}

type scopedFakeCatalog struct {
	CatalogWriter
	user, account int64
	effective     settingsdomain.Effective
	err           error
}

func (w *scopedFakeCatalog) ForObserver(_ context.Context, user, account int64, effective settingsdomain.Effective) (CatalogWriter, error) {
	w.user = user
	w.account = account
	w.effective = effective
	return w.CatalogWriter, w.err
}

type scopedFakeUnit struct {
	tx      *fakeTx
	catalog *scopedFakeCatalog
	inTx    *bool
}

func (u scopedFakeUnit) Do(_ context.Context, fn func(Writers) error) error {
	if u.inTx != nil {
		*u.inTx = true
		defer func() { *u.inTx = false }()
	}
	return fn(Writers{Work: u.tx, Catalog: u.catalog, Interests: u.tx, Observations: u.tx})
}

type scopedGovernor struct{ key int64 }

func (g *scopedGovernor) Acquire(_ context.Context, key int64, _ domain.Lane) (Permit, time.Duration, error) {
	g.key = key
	return &fakePermit{}, 0, nil
}

func TestEngineBindsActualAccountBeforeQuotaAndWrites(t *testing.T) {
	for _, fail := range []string{"", "resolve", "writer"} {
		t.Run(fail, func(t *testing.T) {
			rig := newRig(t)
			resolver := resolvingFlickr{fakeFlickr: rig.flickr}
			writer := &scopedFakeCatalog{CatalogWriter: rig.tx}
			if fail == "resolve" {
				resolver.err = errors.New("no account")
			}
			if fail == "writer" {
				writer.err = errors.New("invalid attribution")
			}
			rig.engine.Flickr = resolver
			rig.engine.Units = scopedFakeUnit{tx: rig.tx, catalog: writer}
			governor := &scopedGovernor{}
			rig.engine.Governor = governor
			err := rig.engine.Handle(t.Context(), rig.store.item.ID)
			if fail == "resolve" {
				if err != nil || governor.key != 0 || len(rig.flickr.requests) != 0 || rig.store.deferral.ConsumeAttempt {
					t.Fatalf("resolution failure spent quota: %v", err)
				}
				return
			}
			if (err != nil) != (fail == "writer") {
				t.Fatalf("Handle=%v", err)
			}
			if governor.key != 10 || len(rig.flickr.requests) != 1 || rig.flickr.requests[0].AccountID != 20 || writer.user != rig.store.item.UserID || writer.account != 20 {
				t.Fatalf("governor=%+v requests=%+v writer=%+v", governor, rig.flickr.requests, writer)
			}
			if fail == "writer" && len(rig.tx.log) != 0 {
				t.Fatal("invalid attribution wrote catalog")
			}
		})
	}
}

type cacheSpy struct {
	calls             int
	userID, accountID int64
	people            []catalog.Person
	photos            []catalog.Photo
}

func (s *cacheSpy) Remember(userID, accountID int64, people []catalog.Person, photos []catalog.Photo) {
	s.calls++
	s.userID, s.accountID = userID, accountID
	s.people = append([]catalog.Person(nil), people...)
	s.photos = append([]catalog.Photo(nil), photos...)
}

func TestObservationCachePublishesOnlyAfterPageCommit(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail bool
	}{
		{name: "commit"}, {name: "rollback", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newRig(t)
			rig.store.item.AccountID = 20
			spy := &cacheSpy{}
			rig.engine.ObservationCache = spy
			rig.facet.result = domain.Result{People: []catalog.Person{{NSID: "p"}}, Photos: []catalog.Photo{{ID: 1}}}
			if tc.fail {
				rig.tx.failOn = "finish"
			}
			err := rig.engine.Handle(t.Context(), rig.store.item.ID)
			if (err != nil) != tc.fail {
				t.Fatalf("Handle error = %v, fail=%t", err, tc.fail)
			}
			if tc.fail {
				if spy.calls != 0 {
					t.Fatalf("rollback published %d times", spy.calls)
				}
				return
			}
			if spy.calls != 1 || spy.userID != 3 || spy.accountID != 20 ||
				!reflect.DeepEqual(spy.people, rig.facet.result.People) ||
				!reflect.DeepEqual(spy.photos, rig.facet.result.Photos) {
				t.Fatalf("published wrong observation payload: %+v", spy)
			}
		})
	}
}

type guardedSettings struct {
	inTx  *bool
	calls int
}

func (s *guardedSettings) Effective(_ context.Context, _ int64) (settingsdomain.Effective, error) {
	s.calls++
	if *s.inTx {
		return settingsdomain.Effective{}, errors.New("settings queried inside page transaction")
	}
	return settingsdomain.Effective{MaxDepth: 3, CatalogWriteBatchSize: 500}, nil
}

func TestObservationSettingsLoadedBeforePageTransaction(t *testing.T) {
	rig := newRig(t)
	inTx := false
	settings := &guardedSettings{inTx: &inTx}
	writer := &scopedFakeCatalog{CatalogWriter: rig.tx}
	rig.engine.Settings = settings
	rig.engine.Units = scopedFakeUnit{tx: rig.tx, catalog: writer, inTx: &inTx}
	rig.facet.result = domain.Result{People: []catalog.Person{{NSID: "p"}}}
	if err := rig.engine.Handle(t.Context(), rig.store.item.ID); err != nil {
		t.Fatal(err)
	}
	if settings.calls != 1 || writer.user != rig.store.item.UserID || writer.effective.CatalogWriteBatchSize != 500 {
		t.Fatalf("settings calls=%d writer=%+v", settings.calls, writer)
	}
}
