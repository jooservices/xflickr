package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jooservices/xflickr/internal/catalog/domain"
)

type progressRow struct {
	completed bool
	progress  domain.PhotoFacetProgress
	err       error
}

func (r progressRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) == 1 {
		*dest[0].(*bool) = r.completed
		return nil
	}
	*dest[0].(*time.Time) = r.progress.PhotoUpdatedAt
	*dest[1].(*int) = r.progress.PageSize
	*dest[2].(*int) = r.progress.NextPage
	*dest[3].(*[]byte) = r.progress.Data
	*dest[4].(*time.Time) = r.progress.SavedAt
	return nil
}

func newProgressRepository(t *testing.T, db *photoFacetDBFake) *Repository {
	t.Helper()
	repository, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	return repository
}

func TestPhotoFacetCompleted(t *testing.T) {
	version := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	db := &photoFacetDBFake{row: progressRow{completed: true}}
	repository := newProgressRepository(t, db)
	if done, err := repository.PhotoFacetCompleted(context.Background(), 42, "info", version); err != nil || !done {
		t.Fatalf("PhotoFacetCompleted()=%t err=%v", done, err)
	}
	db.row = progressRow{}
	if done, err := repository.PhotoFacetCompleted(context.Background(), 42, "info", version); err != nil || done {
		t.Fatalf("PhotoFacetCompleted(open)=%t err=%v", done, err)
	}
	db.row = progressRow{err: errors.New("query failed")}
	if _, err := repository.PhotoFacetCompleted(context.Background(), 42, "info", version); err == nil {
		t.Fatal("PhotoFacetCompleted swallowed the query error")
	}
	var missing *Repository
	for name, call := range map[string]func() error{
		"nil repository": func() error {
			_, err := missing.PhotoFacetCompleted(context.Background(), 42, "info", version)
			return err
		},
		"nil context": func() error { _, err := repository.PhotoFacetCompleted(nil, 42, "info", version); return err },
		"invalid id": func() error {
			_, err := repository.PhotoFacetCompleted(context.Background(), 0, "info", version)
			return err
		},
		"empty facet": func() error {
			_, err := repository.PhotoFacetCompleted(context.Background(), 42, "", version)
			return err
		},
		"zero version": func() error {
			_, err := repository.PhotoFacetCompleted(context.Background(), 42, "info", time.Time{})
			return err
		},
	} {
		if call() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestLoadPhotoFacetProgress(t *testing.T) {
	saved := domain.PhotoFacetProgress{PhotoUpdatedAt: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC), PageSize: 50, NextPage: 3, Data: []byte(`[{"id":"c1"}]`), SavedAt: time.Date(2026, 11, 29, 13, 0, 0, 0, time.UTC)}
	db := &photoFacetDBFake{row: progressRow{progress: saved}}
	repository := newProgressRepository(t, db)
	got, found, err := repository.LoadPhotoFacetProgress(context.Background(), 42, "comments")
	if err != nil || !found || got.PhotoID != 42 || got.Facet != "comments" || got.NextPage != 3 || got.PageSize != 50 || string(got.Data) != `[{"id":"c1"}]` || !got.PhotoUpdatedAt.Equal(saved.PhotoUpdatedAt) {
		t.Fatalf("LoadPhotoFacetProgress()=%+v found=%t err=%v", got, found, err)
	}
	db.row = progressRow{err: pgx.ErrNoRows}
	if _, found, err := repository.LoadPhotoFacetProgress(context.Background(), 42, "comments"); err != nil || found {
		t.Fatalf("LoadPhotoFacetProgress(none) found=%t err=%v", found, err)
	}
	db.row = progressRow{err: errors.New("query failed")}
	if _, _, err := repository.LoadPhotoFacetProgress(context.Background(), 42, "comments"); err == nil {
		t.Fatal("LoadPhotoFacetProgress swallowed the query error")
	}
	var missing *Repository
	for name, call := range map[string]func() error{
		"nil repository": func() error {
			_, _, err := missing.LoadPhotoFacetProgress(context.Background(), 42, "comments")
			return err
		},
		"nil context": func() error { _, _, err := repository.LoadPhotoFacetProgress(nil, 42, "comments"); return err },
		"invalid id": func() error {
			_, _, err := repository.LoadPhotoFacetProgress(context.Background(), 0, "comments")
			return err
		},
		"empty facet": func() error { _, _, err := repository.LoadPhotoFacetProgress(context.Background(), 42, ""); return err },
	} {
		if call() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestSavePhotoFacetProgress(t *testing.T) {
	at := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	valid := domain.PhotoFacetProgress{PhotoID: 42, Facet: "comments", PhotoUpdatedAt: at, PageSize: 50, NextPage: 3, Data: []byte(`[]`), SavedAt: at}
	db := &photoFacetDBFake{}
	repository := newProgressRepository(t, db)
	if err := repository.SavePhotoFacetProgress(context.Background(), valid); err != nil || db.execCount != 1 {
		t.Fatalf("SavePhotoFacetProgress() err=%v execs=%d", err, db.execCount)
	}
	failing := newProgressRepository(t, &photoFacetDBFake{execErrAt: 1, execErr: errors.New("write failed")})
	if err := failing.SavePhotoFacetProgress(context.Background(), valid); err == nil {
		t.Fatal("SavePhotoFacetProgress swallowed the write error")
	}
	mutate := map[string]func(*domain.PhotoFacetProgress){
		"id":      func(p *domain.PhotoFacetProgress) { p.PhotoID = 0 },
		"facet":   func(p *domain.PhotoFacetProgress) { p.Facet = "" },
		"version": func(p *domain.PhotoFacetProgress) { p.PhotoUpdatedAt = time.Time{} },
		"size":    func(p *domain.PhotoFacetProgress) { p.PageSize = 0 },
		"page":    func(p *domain.PhotoFacetProgress) { p.NextPage = 1 },
		"saved":   func(p *domain.PhotoFacetProgress) { p.SavedAt = time.Time{} },
		"data":    func(p *domain.PhotoFacetProgress) { p.Data = []byte(`{`) },
	}
	for name, change := range mutate {
		invalid := valid
		change(&invalid)
		if err := repository.SavePhotoFacetProgress(context.Background(), invalid); err == nil {
			t.Errorf("invalid %s was accepted", name)
		}
	}
	var missing *Repository
	if missing.SavePhotoFacetProgress(context.Background(), valid) == nil || repository.SavePhotoFacetProgress(nil, valid) == nil {
		t.Fatal("nil repository or context was accepted")
	}
}
