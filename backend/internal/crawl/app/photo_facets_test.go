package app

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	catalog "github.com/jooservices/xflickr/internal/catalog/domain"
	quotadomain "github.com/jooservices/xflickr/internal/quota/domain"
	settingsdomain "github.com/jooservices/xflickr/internal/settings/domain"
	"github.com/jooservices/xflickr/pkg/flickr"
)

func TestParsePhotoFacetJob(t *testing.T) {
	job, err := ParsePhotoFacetJob([]byte(`{"photo_id":42,"key_id":7,"facet":"info","class":"photo"}`))
	if err != nil || job.PhotoID != 42 || job.KeyID != 7 || job.Facet != PhotoInfoFacet || job.Class != quotadomain.Photo {
		t.Fatalf("job=%+v err=%v", job, err)
	}
	for _, raw := range []string{
		`{`,
		`{"photo_id":0,"key_id":7,"facet":"info"}`,
		`{"photo_id":42,"key_id":0,"facet":"info"}`,
		`{"photo_id":42,"key_id":7,"facet":"unknown"}`,
		`{"photo_id":42,"key_id":7,"facet":"info","class":"admin"}`,
	} {
		if _, err := ParsePhotoFacetJob([]byte(raw)); err == nil {
			t.Errorf("ParsePhotoFacetJob(%s) succeeded", raw)
		}
	}
}

func TestPhotoFacetsFetchesEveryFacetAfterSizesAndStripsSecrets(t *testing.T) {
	checked := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	store := &photoFacetStoreFake{source: catalog.PhotoFacetSource{Secret: "photo-secret", LastUpdate: checked, SizesConfirmed: true}, exists: true}
	client := &photoFacetClientFake{
		info:     flickr.PhotoInfo{ID: "42", Secret: "private-secret", OriginalSecret: "original-secret"},
		exif:     flickr.PhotoExif{ID: "42", Secret: "private-secret", Camera: "Fake Camera"},
		contexts: flickr.PhotoContexts{Sets: []flickr.PhotoContext{{ID: "set-1"}}},
		comments: map[int]flickr.Page[flickr.PhotoComment]{
			1: {Page: 1, Pages: 2, Items: []flickr.PhotoComment{{ID: "c1"}}},
			2: {Page: 2, Pages: 2, Items: []flickr.PhotoComment{{ID: "c2"}}},
		},
		favorites: map[int]flickr.Page[flickr.PhotoFavorite]{
			1: {Page: 1, Pages: 2, Items: []flickr.PhotoFavorite{{NSID: "u1"}}},
			2: {Page: 2, Pages: 2, Items: []flickr.PhotoFavorite{{NSID: "u2"}}},
		},
	}
	handler := PhotoFacets{Store: store, Flickr: client, Now: func() time.Time { return checked.Add(time.Minute) }}
	for _, facet := range []string{PhotoInfoFacet, PhotoExifFacet, PhotoContextsFacet, PhotoCommentsFacet, PhotoFavoritesFacet} {
		if err := handler.Handle(context.Background(), PhotoFacetJob{PhotoID: 42, KeyID: 7, Facet: facet, Class: quotadomain.Photo}); err != nil {
			t.Fatalf("Handle(%s): %v", facet, err)
		}
		if got := store.lastFacet; got != facet {
			t.Fatalf("stored facet = %q, want %q", got, facet)
		}
		if !store.lastFetchedAt.Equal(checked.Add(time.Minute)) || !store.lastPhotoUpdatedAt.Equal(checked) {
			t.Fatalf("stored timestamps = %s / %s", store.lastPhotoUpdatedAt, store.lastFetchedAt)
		}
	}
	if client.infoSecret != "photo-secret" || client.exifSecret != "photo-secret" {
		t.Fatalf("photo secret was not passed to the API: info=%q exif=%q", client.infoSecret, client.exifSecret)
	}
	if client.commentCalls != 2 || client.favoriteCalls != 2 {
		t.Fatalf("page calls comments=%d favorites=%d, want 2 each", client.commentCalls, client.favoriteCalls)
	}
	if strings.Contains(string(store.data[PhotoInfoFacet]), "private-secret") || strings.Contains(string(store.data[PhotoInfoFacet]), "original-secret") {
		t.Fatalf("photo info persisted an API secret: %s", store.data[PhotoInfoFacet])
	}
	if strings.Contains(string(store.data[PhotoExifFacet]), "private-secret") {
		t.Fatalf("photo EXIF persisted an API secret: %s", store.data[PhotoExifFacet])
	}
	var comments []flickr.PhotoComment
	if err := json.Unmarshal(store.data[PhotoCommentsFacet], &comments); err != nil || len(comments) != 2 {
		t.Fatalf("comments=%+v err=%v", comments, err)
	}
	var favorites []flickr.PhotoFavorite
	if err := json.Unmarshal(store.data[PhotoFavoritesFacet], &favorites); err != nil || len(favorites) != 2 {
		t.Fatalf("favorites=%+v err=%v", favorites, err)
	}
}

func TestPhotoFacetsRequiresCurrentSizeConfirmation(t *testing.T) {
	checked := time.Now().UTC()
	for _, source := range []catalog.PhotoFacetSource{{LastUpdate: checked}} {
		store := &photoFacetStoreFake{source: source, exists: true}
		client := &photoFacetClientFake{}
		if err := (PhotoFacets{Store: store, Flickr: client}).Handle(context.Background(), PhotoFacetJob{PhotoID: 42, KeyID: 7, Facet: PhotoInfoFacet}); err != nil {
			t.Fatalf("Handle with stale size state: %v", err)
		}
		if client.infoCalls != 0 || len(store.data) != 0 {
			t.Fatalf("stale size state called Flickr or stored data: calls=%d data=%v", client.infoCalls, store.data)
		}
	}
}

func TestPhotoFacetsTerminalErrorsStoreEmptyAndTransientErrorsRetry(t *testing.T) {
	checked := time.Now().UTC()
	source := catalog.PhotoFacetSource{LastUpdate: checked, SizesConfirmed: true}
	for facet, want := range map[string]string{
		PhotoInfoFacet:      `{}`,
		PhotoExifFacet:      `{}`,
		PhotoContextsFacet:  `{"set":[],"pool":[]}`,
		PhotoCommentsFacet:  `[]`,
		PhotoFavoritesFacet: `[]`,
	} {
		store := &photoFacetStoreFake{source: source, exists: true}
		client := &photoFacetClientFake{infoErr: flickr.ErrNotFound, exifErr: flickr.ErrPermission, contextsErr: flickr.ErrNotFound, commentsErr: flickr.ErrPermission, favoritesErr: flickr.ErrNotFound}
		if err := (PhotoFacets{Store: store, Flickr: client}).Handle(context.Background(), PhotoFacetJob{PhotoID: 42, KeyID: 7, Facet: facet}); err != nil {
			t.Fatalf("terminal Handle(%s): %v", facet, err)
		}
		if got := string(store.data[facet]); got != want {
			t.Errorf("stored %s = %s, want %s", facet, got, want)
		}
	}
	store := &photoFacetStoreFake{source: source, exists: true}
	client := &photoFacetClientFake{infoErr: errors.New("temporary transport failure")}
	err := (PhotoFacets{Store: store, Flickr: client}).Handle(context.Background(), PhotoFacetJob{PhotoID: 42, KeyID: 7, Facet: PhotoInfoFacet})
	if err == nil || len(store.data) != 0 {
		t.Fatalf("transient error=%v data=%v; want retryable error and no stored result", err, store.data)
	}
}

func TestPhotoFacetsPropagatesStoreAndPaginationSafetyErrors(t *testing.T) {
	checked := time.Now().UTC()
	store := &photoFacetStoreFake{source: catalog.PhotoFacetSource{LastUpdate: checked, SizesConfirmed: true}, exists: true, setErr: errors.New("database unavailable")}
	client := &photoFacetClientFake{info: flickr.PhotoInfo{ID: "42"}}
	if err := (PhotoFacets{Store: store, Flickr: client}).Handle(context.Background(), PhotoFacetJob{PhotoID: 42, KeyID: 7, Facet: PhotoInfoFacet}); err == nil {
		t.Fatal("store error was swallowed")
	}

	store = &photoFacetStoreFake{source: catalog.PhotoFacetSource{LastUpdate: checked, SizesConfirmed: true}, exists: true}
	commentPages := make(map[int]flickr.Page[flickr.PhotoComment], settingsdomain.DefaultPhotoFacetMaxPages)
	for page := 1; page <= settingsdomain.DefaultPhotoFacetMaxPages; page++ {
		commentPages[page] = flickr.Page[flickr.PhotoComment]{Page: page, Pages: settingsdomain.DefaultPhotoFacetMaxPages + 1, Items: []flickr.PhotoComment{{ID: "c1"}}}
	}
	client = &photoFacetClientFake{comments: commentPages}
	err := (PhotoFacets{Store: store, Flickr: client}).Handle(context.Background(), PhotoFacetJob{PhotoID: 42, KeyID: 7, Facet: PhotoCommentsFacet})
	if err == nil || !errors.Is(err, errPhotoFacetPageLimit) || len(store.data) != 0 {
		t.Fatalf("pagination error=%v data=%v; want bounded retryable error", err, store.data)
	}
}

type photoFacetStoreFake struct {
	source             catalog.PhotoFacetSource
	exists             bool
	setErr             error
	completed          bool
	completedErr       error
	progress           *catalog.PhotoFacetProgress
	progressErr        error
	saveProgressErr    error
	saves              int
	lastFacet          string
	lastPhotoUpdatedAt time.Time
	lastFetchedAt      time.Time
	data               map[string][]byte
	saveCtxErr         error
	saveDeadline       time.Time
	saveHasDeadline    bool
}

func (s *photoFacetStoreFake) LoadPhotoFacetSource(context.Context, int64) (catalog.PhotoFacetSource, bool, error) {
	return s.source, s.exists, nil
}

func (s *photoFacetStoreFake) PhotoFacetCompleted(context.Context, int64, string, time.Time) (bool, error) {
	return s.completed, s.completedErr
}

func (s *photoFacetStoreFake) LoadPhotoFacetProgress(context.Context, int64, string) (catalog.PhotoFacetProgress, bool, error) {
	if s.progress == nil {
		return catalog.PhotoFacetProgress{}, false, s.progressErr
	}
	return *s.progress, true, s.progressErr
}

func (s *photoFacetStoreFake) SavePhotoFacetProgress(ctx context.Context, progress catalog.PhotoFacetProgress) error {
	s.saveCtxErr = ctx.Err()
	s.saveDeadline, s.saveHasDeadline = ctx.Deadline()
	if s.saveProgressErr != nil {
		return s.saveProgressErr
	}
	s.saves++
	s.progress = &progress
	return nil
}

func (s *photoFacetStoreFake) SetPhotoFacet(_ context.Context, update catalog.PhotoFacetUpdate) error {
	if s.setErr != nil {
		return s.setErr
	}
	if s.data == nil {
		s.data = make(map[string][]byte)
	}
	s.lastFacet, s.lastPhotoUpdatedAt, s.lastFetchedAt = update.Facet, update.PhotoUpdatedAt, update.FetchedAt
	s.data[update.Facet] = append([]byte(nil), update.Data...)
	return nil
}

type photoFacetClientFake struct {
	info          flickr.PhotoInfo
	exif          flickr.PhotoExif
	contexts      flickr.PhotoContexts
	comments      map[int]flickr.Page[flickr.PhotoComment]
	favorites     map[int]flickr.Page[flickr.PhotoFavorite]
	infoErr       error
	exifErr       error
	contextsErr   error
	commentsErr   error
	favoritesErr  error
	infoCalls     int
	exifCalls     int
	infoSecret    string
	exifSecret    string
	commentCalls  int
	favoriteCalls int
	pagesAsked    []int
	perPageAsked  int
	failAtPage    int
	failWith      error
	onFail        func()
}

func (f *photoFacetClientFake) PhotosGetInfo(_ context.Context, _ int64, _ string, secret string) (flickr.PhotoInfo, error) {
	f.infoCalls++
	f.infoSecret = secret
	return f.info, f.infoErr
}

func (f *photoFacetClientFake) PhotosGetExif(_ context.Context, _ int64, _ string, secret string) (flickr.PhotoExif, error) {
	f.exifCalls++
	f.exifSecret = secret
	return f.exif, f.exifErr
}

func (f *photoFacetClientFake) PhotosGetAllContexts(context.Context, int64, string) (flickr.PhotoContexts, error) {
	return f.contexts, f.contextsErr
}

func (f *photoFacetClientFake) PhotosCommentsGetList(_ context.Context, _ int64, _ string, page, perPage int) (flickr.Page[flickr.PhotoComment], error) {
	f.commentCalls++
	f.pagesAsked, f.perPageAsked = append(f.pagesAsked, page), perPage
	if f.failAtPage == page {
		if f.onFail != nil {
			f.onFail()
		}
		return flickr.Page[flickr.PhotoComment]{}, f.failWith
	}
	return f.comments[page], f.commentsErr
}

func (f *photoFacetClientFake) PhotosGetFavorites(_ context.Context, _ int64, _ string, page, perPage int) (flickr.Page[flickr.PhotoFavorite], error) {
	f.favoriteCalls++
	f.pagesAsked, f.perPageAsked = append(f.pagesAsked, page), perPage
	if f.failAtPage == page {
		return flickr.Page[flickr.PhotoFavorite]{}, f.failWith
	}
	return f.favorites[page], f.favoritesErr
}

type photoFacetLimitsFake struct {
	limits PhotoFacetLimits
	err    error
}

func (f photoFacetLimitsFake) PhotoFacetLimits(context.Context) (PhotoFacetLimits, error) {
	return f.limits, f.err
}

func commentPages(count int) map[int]flickr.Page[flickr.PhotoComment] {
	pages := make(map[int]flickr.Page[flickr.PhotoComment], count)
	for page := 1; page <= count; page++ {
		pages[page] = flickr.Page[flickr.PhotoComment]{Page: page, Pages: count, Items: []flickr.PhotoComment{{ID: "c" + strconv.Itoa(page)}}}
	}
	return pages
}

func readyCommentsStore(version time.Time) *photoFacetStoreFake {
	return &photoFacetStoreFake{source: catalog.PhotoFacetSource{LastUpdate: version, SizesConfirmed: true}, exists: true}
}

var commentsJob = PhotoFacetJob{PhotoID: 42, KeyID: 7, Facet: PhotoCommentsFacet}

// AC1: a facet already stored for the photo's current version is not fetched.
func TestPhotoFacetsSkipsAnAlreadyCompletedVersion(t *testing.T) {
	version := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	for _, facet := range []string{PhotoInfoFacet, PhotoCommentsFacet, PhotoFavoritesFacet} {
		store := readyCommentsStore(version)
		store.completed = true
		client := &photoFacetClientFake{}
		if err := (PhotoFacets{Store: store, Flickr: client}).Handle(context.Background(), PhotoFacetJob{PhotoID: 42, KeyID: 7, Facet: facet}); err != nil {
			t.Fatalf("Handle(%s): %v", facet, err)
		}
		if client.infoCalls+client.commentCalls+client.favoriteCalls != 0 || len(store.data) != 0 || store.progress != nil {
			t.Fatalf("%s: completed version still fetched or stored: calls=%d data=%v", facet, client.infoCalls+client.commentCalls+client.favoriteCalls, store.data)
		}
	}
	store := readyCommentsStore(version)
	store.completedErr = errors.New("status unavailable")
	if err := (PhotoFacets{Store: store, Flickr: &photoFacetClientFake{}}).Handle(context.Background(), commentsJob); err == nil {
		t.Fatal("completion check error was swallowed")
	}
}

// AC2: a failure late in the pagination keeps the pages already fetched, and
// the next attempt requests only the pages that remain.
func TestPhotoFacetsResumePaginationAfterALateFailure(t *testing.T) {
	version := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	saveAt := version.Add(time.Hour)
	for name, failure := range map[string]error{
		"quota wait":     NewQuotaWaitError(errors.New("quota exceeded"), time.Minute),
		"transport":      errors.New("temporary transport failure"),
		"canceled round": context.Canceled,
	} {
		t.Run(name, func(t *testing.T) {
			store := readyCommentsStore(version)
			client := &photoFacetClientFake{comments: commentPages(3), failAtPage: 3, failWith: failure}
			handler := PhotoFacets{Store: store, Flickr: client, Now: func() time.Time { return saveAt }}
			err := handler.Handle(context.Background(), commentsJob)
			var waiting *QuotaWaitError
			if name == "quota wait" && !errors.As(err, &waiting) || err == nil || !errors.Is(err, failure) {
				t.Fatalf("first attempt error = %v, want the original failure %v", err, failure)
			}
			if store.progress == nil || store.progress.NextPage != 3 || store.progress.PageSize != settingsdomain.DefaultPhotoFacetPageSize ||
				!store.progress.PhotoUpdatedAt.Equal(version) || !store.progress.SavedAt.Equal(saveAt) || len(store.data) != 0 {
				t.Fatalf("progress after failure = %+v data=%v", store.progress, store.data)
			}

			client.failAtPage, client.pagesAsked = 0, nil
			if err := handler.Handle(context.Background(), commentsJob); err != nil {
				t.Fatalf("second attempt: %v", err)
			}
			if len(client.pagesAsked) != 1 || client.pagesAsked[0] != 3 {
				t.Fatalf("second attempt asked pages %v, want only page 3", client.pagesAsked)
			}
			var comments []flickr.PhotoComment
			if err := json.Unmarshal(store.data[PhotoCommentsFacet], &comments); err != nil || len(comments) != 3 || comments[0].ID != "c1" || comments[2].ID != "c3" {
				t.Fatalf("stored comments = %+v err=%v", comments, err)
			}
		})
	}
}

func TestPhotoFacetsResumeFavoritesToo(t *testing.T) {
	version := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	store := readyCommentsStore(version)
	client := &photoFacetClientFake{favorites: map[int]flickr.Page[flickr.PhotoFavorite]{
		1: {Page: 1, Pages: 2, Items: []flickr.PhotoFavorite{{NSID: "u1"}}},
		2: {Page: 2, Pages: 2, Items: []flickr.PhotoFavorite{{NSID: "u2"}}},
	}, failAtPage: 2, failWith: errors.New("boom")}
	job := PhotoFacetJob{PhotoID: 42, KeyID: 7, Facet: PhotoFavoritesFacet}
	handler := PhotoFacets{Store: store, Flickr: client}
	if err := handler.Handle(context.Background(), job); err == nil || store.progress == nil || store.progress.NextPage != 2 {
		t.Fatalf("first attempt err=%v progress=%+v", err, store.progress)
	}
	client.failAtPage, client.pagesAsked = 0, nil
	if err := handler.Handle(context.Background(), job); err != nil || len(client.pagesAsked) != 1 || client.pagesAsked[0] != 2 {
		t.Fatalf("second attempt err=%v pages=%v", err, client.pagesAsked)
	}
}

func TestPhotoFacetsKeepNoProgressWhenNothingWasFetchedOrTheErrorIsTerminal(t *testing.T) {
	version := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	for name, test := range map[string]struct {
		failAt int
		cause  error
	}{
		"first page fails":         {failAt: 1, cause: errors.New("boom")},
		"later page not found":     {failAt: 2, cause: flickr.ErrNotFound},
		"later page permission no": {failAt: 2, cause: flickr.ErrPermission},
	} {
		store := readyCommentsStore(version)
		client := &photoFacetClientFake{comments: commentPages(3), failAtPage: test.failAt, failWith: test.cause}
		_ = (PhotoFacets{Store: store, Flickr: client}).Handle(context.Background(), commentsJob)
		if store.saves != 0 || store.progress != nil {
			t.Errorf("%s: progress was saved: %+v", name, store.progress)
		}
	}
}

func TestPhotoFacetsDiscardProgressThatDoesNotMatch(t *testing.T) {
	version := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	good := catalog.PhotoFacetProgress{PhotoUpdatedAt: version, PageSize: settingsdomain.DefaultPhotoFacetPageSize, NextPage: 2, Data: []byte(`[{"id":"c1"}]`)}
	older, otherSize, unreadable := good, good, good
	older.PhotoUpdatedAt = version.Add(-time.Hour)
	otherSize.PageSize = 25
	unreadable.Data = []byte(`{`)
	for name, saved := range map[string]catalog.PhotoFacetProgress{"older photo version": older, "other page size": otherSize, "unreadable data": unreadable} {
		store := readyCommentsStore(version)
		store.progress = &saved
		client := &photoFacetClientFake{comments: commentPages(2)}
		if err := (PhotoFacets{Store: store, Flickr: client}).Handle(context.Background(), commentsJob); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(client.pagesAsked) != 2 || client.pagesAsked[0] != 1 {
			t.Errorf("%s: asked pages %v, want a restart from page 1", name, client.pagesAsked)
		}
	}
	store := readyCommentsStore(version)
	store.progress = &good
	client := &photoFacetClientFake{comments: commentPages(2)}
	if err := (PhotoFacets{Store: store, Flickr: client}).Handle(context.Background(), commentsJob); err != nil || len(client.pagesAsked) != 1 || client.pagesAsked[0] != 2 {
		t.Fatalf("matching progress err=%v pages=%v", err, client.pagesAsked)
	}
}

func TestPhotoFacetsKeepOneCopyOfAnItemThatShiftedBetweenPages(t *testing.T) {
	version := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	store := readyCommentsStore(version)
	store.progress = &catalog.PhotoFacetProgress{PhotoUpdatedAt: version, PageSize: settingsdomain.DefaultPhotoFacetPageSize, NextPage: 2, Data: []byte(`[{"id":"c1"},{"id":"c2"}]`)}
	client := &photoFacetClientFake{comments: map[int]flickr.Page[flickr.PhotoComment]{
		2: {Page: 2, Pages: 2, Items: []flickr.PhotoComment{{ID: "c2"}, {ID: "c3"}}},
	}}
	if err := (PhotoFacets{Store: store, Flickr: client}).Handle(context.Background(), commentsJob); err != nil {
		t.Fatal(err)
	}
	var comments []flickr.PhotoComment
	if err := json.Unmarshal(store.data[PhotoCommentsFacet], &comments); err != nil || len(comments) != 3 {
		t.Fatalf("comments=%+v err=%v, want c1 c2 c3 once each", comments, err)
	}
}

func TestPhotoFacetsReportProgressStorageFailures(t *testing.T) {
	version := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	store := readyCommentsStore(version)
	store.progressErr = errors.New("progress unavailable")
	if err := (PhotoFacets{Store: store, Flickr: &photoFacetClientFake{}}).Handle(context.Background(), commentsJob); err == nil {
		t.Fatal("progress load error was swallowed")
	}
	store = readyCommentsStore(version)
	store.saveProgressErr = errors.New("save unavailable")
	failure := errors.New("temporary transport failure")
	client := &photoFacetClientFake{comments: commentPages(3), failAtPage: 2, failWith: failure}
	err := (PhotoFacets{Store: store, Flickr: client}).Handle(context.Background(), commentsJob)
	if !errors.Is(err, failure) || !errors.Is(err, store.saveProgressErr) {
		t.Fatalf("error = %v, want both the fetch failure and the save failure", err)
	}
}

// AC3: page limits come from the administrator's settings and stay within the
// method maximum of 50.
func TestPhotoFacetsUseConfiguredPageLimits(t *testing.T) {
	version := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	store := readyCommentsStore(version)
	client := &photoFacetClientFake{comments: commentPages(5)}
	handler := PhotoFacets{Store: store, Flickr: client, Limits: photoFacetLimitsFake{limits: PhotoFacetLimits{MaxPages: 2, PageSize: 20}}}
	err := handler.Handle(context.Background(), commentsJob)
	if err == nil || !errors.Is(err, errPhotoFacetPageLimit) || len(client.pagesAsked) != 2 || client.perPageAsked != 20 {
		t.Fatalf("limited run err=%v pages=%v perPage=%d", err, client.pagesAsked, client.perPageAsked)
	}
	if store.progress == nil || store.progress.NextPage != 3 || store.progress.PageSize != 20 {
		t.Fatalf("progress after the limit = %+v", store.progress)
	}

	// Raising the limit continues from the saved pages instead of starting over.
	client.pagesAsked = nil
	handler.Limits = photoFacetLimitsFake{limits: PhotoFacetLimits{MaxPages: 10, PageSize: 20}}
	if err := handler.Handle(context.Background(), commentsJob); err != nil || len(client.pagesAsked) != 3 || client.pagesAsked[0] != 3 {
		t.Fatalf("raised limit err=%v pages=%v", err, client.pagesAsked)
	}
}

func TestPhotoFacetsRejectUnusableLimits(t *testing.T) {
	version := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	for name, source := range map[string]photoFacetLimitsFake{
		"no pages":          {limits: PhotoFacetLimits{MaxPages: 0, PageSize: 50}},
		"no page size":      {limits: PhotoFacetLimits{MaxPages: 5, PageSize: 0}},
		"above the maximum": {limits: PhotoFacetLimits{MaxPages: 5, PageSize: settingsdomain.MaxPhotoFacetPageSize + 1}},
		"settings failure":  {err: errors.New("settings unavailable")},
	} {
		client := &photoFacetClientFake{comments: commentPages(1)}
		err := (PhotoFacets{Store: readyCommentsStore(version), Flickr: client, Limits: source}).Handle(context.Background(), commentsJob)
		if err == nil || client.commentCalls != 0 {
			t.Errorf("%s: err=%v calls=%d, want a refusal before any Flickr call", name, err, client.commentCalls)
		}
	}
}

// The progress of a canceled job is still saved, but under a deadline of its
// own so a stuck database cannot hold the worker.
func TestPhotoFacetProgressIsSavedAfterCancellationUnderItsOwnDeadline(t *testing.T) {
	version := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	store := readyCommentsStore(version)
	parent, cancel := context.WithCancel(context.Background())
	client := &photoFacetClientFake{comments: commentPages(3), failAtPage: 3, failWith: context.Canceled, onFail: cancel}
	handler := PhotoFacets{Store: store, Flickr: client, Now: func() time.Time { return version }}

	if err := handler.Handle(parent, commentsJob); !errors.Is(err, context.Canceled) {
		t.Fatalf("Handle() error = %v, want context canceled", err)
	}
	if store.saves != 1 || store.saveCtxErr != nil {
		t.Fatalf("progress saves = %d, context error at save = %v; want one save under a live context", store.saves, store.saveCtxErr)
	}
	if !store.saveHasDeadline || time.Until(store.saveDeadline) > photoFacetProgressSaveTimeout {
		t.Fatalf("progress save deadline = %v, %v; want a finite deadline of at most %s", store.saveDeadline, store.saveHasDeadline, photoFacetProgressSaveTimeout)
	}
}
