package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	catalog "github.com/jooservices/xflickr/internal/catalog/domain"
	quotadomain "github.com/jooservices/xflickr/internal/quota/domain"
	settingsdomain "github.com/jooservices/xflickr/internal/settings/domain"
	"github.com/jooservices/xflickr/pkg/flickr"
)

const (
	PhotoInfoFacet      = "info"
	PhotoExifFacet      = "exif"
	PhotoContextsFacet  = "contexts"
	PhotoCommentsFacet  = "comments"
	PhotoFavoritesFacet = "photo_favorites"
)

var (
	errInvalidPhotoFacetJob    = errors.New("crawl: invalid photo facet job")
	errInvalidPhotoFacetLimits = errors.New("crawl: invalid photo facet page limits")
	errPhotoFacetPageLimit     = errors.New("crawl: photo facet exceeded the configured page limit")
)

// PhotoFacetJob identifies one optional per-photo Flickr request.
type PhotoFacetJob struct {
	PhotoID int64             `json:"photo_id"`
	KeyID   int64             `json:"key_id"`
	Facet   string            `json:"facet"`
	Class   quotadomain.Class `json:"class,omitempty"`
}

// ParsePhotoFacetJob validates a durable optional photo-facet job payload.
func ParsePhotoFacetJob(args []byte) (PhotoFacetJob, error) {
	var job PhotoFacetJob
	if err := json.Unmarshal(args, &job); err != nil || job.PhotoID <= 0 || job.KeyID <= 0 || !validPhotoFacet(job.Facet) {
		return PhotoFacetJob{}, errInvalidPhotoFacetJob
	}
	if job.Class != "" && job.Class != quotadomain.Photo && job.Class != quotadomain.Interactive {
		return PhotoFacetJob{}, errInvalidPhotoFacetJob
	}
	return job, nil
}

func validPhotoFacet(facet string) bool {
	switch facet {
	case PhotoInfoFacet, PhotoExifFacet, PhotoContextsFacet, PhotoCommentsFacet, PhotoFavoritesFacet:
		return true
	default:
		return false
	}
}

// PhotoFacetStore loads a photo, stores a completed optional facet and keeps
// the pages of a paged facet that were fetched before a job stopped.
type PhotoFacetStore interface {
	LoadPhotoFacetSource(context.Context, int64) (catalog.PhotoFacetSource, bool, error)
	SetPhotoFacet(context.Context, catalog.PhotoFacetUpdate) error
	PhotoFacetCompleted(context.Context, int64, string, time.Time) (bool, error)
	LoadPhotoFacetProgress(context.Context, int64, string) (catalog.PhotoFacetProgress, bool, error)
	SavePhotoFacetProgress(context.Context, catalog.PhotoFacetProgress) error
}

// PhotoFacetClient performs the Flickr methods used for optional photo data.
// List methods fetch one page of the given size; each page consumes its own
// quota permit.
type PhotoFacetClient interface {
	PhotosGetInfo(context.Context, int64, string, string) (flickr.PhotoInfo, error)
	PhotosGetExif(context.Context, int64, string, string) (flickr.PhotoExif, error)
	PhotosGetAllContexts(context.Context, int64, string) (flickr.PhotoContexts, error)
	PhotosCommentsGetList(ctx context.Context, keyID int64, photoID string, page, perPage int) (flickr.Page[flickr.PhotoComment], error)
	PhotosGetFavorites(ctx context.Context, keyID int64, photoID string, page, perPage int) (flickr.Page[flickr.PhotoFavorite], error)
}

// PhotoFacetLimits bounds the paged optional facets: the most pages one photo
// may need and the size of each requested page.
type PhotoFacetLimits struct{ MaxPages, PageSize int }

// PhotoFacetLimitSource supplies the administrator's page limits.
type PhotoFacetLimitSource interface {
	PhotoFacetLimits(context.Context) (PhotoFacetLimits, error)
}

// PhotoFacets fetches optional metadata only after the size facet has
// confirmed a photo for its current Flickr version.
type PhotoFacets struct {
	States EntityStates
	Store  PhotoFacetStore
	Flickr PhotoFacetClient
	// Limits supplies the page limits; nil uses the settings defaults.
	Limits PhotoFacetLimitSource
	Now    func() time.Time
}

// Handle fetches and persists one optional per-photo facet. A facet already
// stored for the photo's current version is skipped without a Flickr call.
func (h PhotoFacets) Handle(ctx context.Context, job PhotoFacetJob) error {
	if err := h.ready(ctx, job); err != nil {
		return err
	}
	source, access, proceed, err := h.prepare(ctx, job)
	if err != nil || !proceed {
		return err
	}
	data, stored, err := h.collect(ctx, job, source, access)
	if err != nil || !stored {
		return err
	}
	update := catalog.PhotoFacetUpdate{PhotoID: job.PhotoID, Facet: job.Facet, Data: data, PhotoUpdatedAt: source.LastUpdate, FetchedAt: h.now()}
	if err := h.Store.SetPhotoFacet(ctx, update); err != nil {
		return fmt.Errorf("crawl: store photo %d %s facet: %w", job.PhotoID, job.Facet, err)
	}
	return nil
}

// prepare decides whether the job still has work: the photo must exist with
// confirmed sizes, the facet must not be stored for its current version and the
// caller must not be restricted. proceed is false when nothing is left to do.
func (h PhotoFacets) prepare(ctx context.Context, job PhotoFacetJob) (catalog.PhotoFacetSource, EntityAccess, bool, error) {
	source, exists, err := h.Store.LoadPhotoFacetSource(ctx, job.PhotoID)
	if err != nil {
		return catalog.PhotoFacetSource{}, EntityAccess{}, false, fmt.Errorf("crawl: load photo %d facet source: %w", job.PhotoID, err)
	}
	if !photoFacetSourceReady(source, exists) {
		return catalog.PhotoFacetSource{}, EntityAccess{}, false, nil
	}
	completed, err := h.Store.PhotoFacetCompleted(ctx, job.PhotoID, job.Facet, source.LastUpdate)
	if err != nil {
		return catalog.PhotoFacetSource{}, EntityAccess{}, false, fmt.Errorf("crawl: check photo %d %s facet completion: %w", job.PhotoID, job.Facet, err)
	}
	if completed {
		return catalog.PhotoFacetSource{}, EntityAccess{}, false, nil
	}
	access := EntityAccess{EntityRef: EntityRef{Kind: "photo", ID: strconv.FormatInt(job.PhotoID, 10)}, Facet: job.Facet, KeyID: job.KeyID, Version: source.LastUpdate}
	blocked, err := entitySuppressed(ctx, h.States, access, h.now())
	return source, access, !blocked && err == nil, err
}

// collect fetches the facet. A terminal Flickr error is recorded as a
// restriction when entity states are configured (stored is then false), and
// otherwise becomes an empty result; any other error is returned for retry.
func (h PhotoFacets) collect(ctx context.Context, job PhotoFacetJob, source catalog.PhotoFacetSource, access EntityAccess) (data []byte, stored bool, err error) {
	data, err = h.fetch(ctx, job, source)
	if err == nil {
		return data, true, nil
	}
	if !isTerminalPhotoFacetError(err) {
		return nil, false, fmt.Errorf("crawl: fetch photo %d %s facet: %w", job.PhotoID, job.Facet, err)
	}
	if h.States != nil {
		return nil, false, recordEntityFailure(ctx, h.States, access, err, h.now(), 0)
	}
	data, err = emptyPhotoFacet(job.Facet)
	return data, err == nil, err
}

func photoFacetSourceReady(source catalog.PhotoFacetSource, exists bool) bool {
	return exists && source.SizesConfirmed
}

func (h PhotoFacets) fetch(ctx context.Context, job PhotoFacetJob, source catalog.PhotoFacetSource) ([]byte, error) {
	photoID := strconv.FormatInt(job.PhotoID, 10)
	switch job.Facet {
	case PhotoInfoFacet:
		info, err := h.Flickr.PhotosGetInfo(ctx, job.KeyID, photoID, source.Secret)
		if err != nil {
			return nil, err
		}
		info.Secret, info.OriginalSecret = "", ""
		// #nosec G117 -- The secret fields are deliberately cleared above before serialization.
		return json.Marshal(info)
	case PhotoExifFacet:
		exif, err := h.Flickr.PhotosGetExif(ctx, job.KeyID, photoID, source.Secret)
		if err != nil {
			return nil, err
		}
		exif.Secret = ""
		// #nosec G117 -- The API response secret is deliberately cleared above before serialization.
		return json.Marshal(exif)
	case PhotoContextsFacet:
		contexts, err := h.Flickr.PhotosGetAllContexts(ctx, job.KeyID, photoID)
		if err != nil {
			return nil, err
		}
		return json.Marshal(contexts)
	case PhotoCommentsFacet:
		return fetchPhotoFacetPages(ctx, h, job, source, func(page, perPage int) (flickr.Page[flickr.PhotoComment], error) {
			return h.Flickr.PhotosCommentsGetList(ctx, job.KeyID, photoID, page, perPage)
		}, func(item flickr.PhotoComment) string { return item.ID })
	case PhotoFavoritesFacet:
		return fetchPhotoFacetPages(ctx, h, job, source, func(page, perPage int) (flickr.Page[flickr.PhotoFavorite], error) {
			return h.Flickr.PhotosGetFavorites(ctx, job.KeyID, photoID, page, perPage)
		}, func(item flickr.PhotoFavorite) string { return item.NSID })
	default:
		return nil, errInvalidPhotoFacetJob
	}
}

// limits returns the administrator's page limits, checked against the
// documented method maximum so no setting can request an oversized page.
func (h PhotoFacets) limits(ctx context.Context) (PhotoFacetLimits, error) {
	limits := PhotoFacetLimits{MaxPages: settingsdomain.DefaultPhotoFacetMaxPages, PageSize: settingsdomain.DefaultPhotoFacetPageSize}
	if h.Limits != nil {
		var err error
		if limits, err = h.Limits.PhotoFacetLimits(ctx); err != nil {
			return PhotoFacetLimits{}, fmt.Errorf("crawl: read photo facet page limits: %w", err)
		}
	}
	if limits.MaxPages < 1 || limits.PageSize < 1 || limits.PageSize > settingsdomain.MaxPhotoFacetPageSize {
		return PhotoFacetLimits{}, errInvalidPhotoFacetLimits
	}
	return limits, nil
}

// fetchPhotoFacetPages reads every page of a list facet and returns the items
// as one JSON array. It resumes from the pages a previous attempt saved for the
// same photo version and page size, and saves its own progress when it stops
// early, so a quota wait or retry does not request the same pages again.
func fetchPhotoFacetPages[T any](ctx context.Context, h PhotoFacets, job PhotoFacetJob, source catalog.PhotoFacetSource, fetch func(page, perPage int) (flickr.Page[T], error), identity func(T) string) ([]byte, error) {
	limits, err := h.limits(ctx)
	if err != nil {
		return nil, err
	}
	items, page, err := resumePhotoFacetPages[T](ctx, h, job, source, limits)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		seen[identity(item)] = struct{}{}
	}
	for ; page <= limits.MaxPages; page++ {
		result, err := fetch(page, limits.PageSize)
		if err != nil {
			return nil, keepPhotoFacetProgress(ctx, h, job, source, limits, items, page, err)
		}
		for _, item := range result.Items {
			// Pages shift while a photo gains items between attempts; keep one copy of each.
			if _, duplicate := seen[identity(item)]; !duplicate {
				seen[identity(item)] = struct{}{}
				items = append(items, item)
			}
		}
		if len(result.Items) == 0 || page >= result.Pages {
			return json.Marshal(items)
		}
	}
	return nil, keepPhotoFacetProgress(ctx, h, job, source, limits, items, page, errPhotoFacetPageLimit)
}

// resumePhotoFacetPages returns the saved items and the page to request next,
// or an empty start when no usable progress exists for this version and size.
func resumePhotoFacetPages[T any](ctx context.Context, h PhotoFacets, job PhotoFacetJob, source catalog.PhotoFacetSource, limits PhotoFacetLimits) ([]T, int, error) {
	saved, found, err := h.Store.LoadPhotoFacetProgress(ctx, job.PhotoID, job.Facet)
	if err != nil {
		return nil, 0, fmt.Errorf("crawl: load photo %d %s facet progress: %w", job.PhotoID, job.Facet, err)
	}
	if !found || !saved.PhotoUpdatedAt.Equal(source.LastUpdate) || saved.PageSize != limits.PageSize {
		return nil, 1, nil
	}
	var items []T
	if json.Unmarshal(saved.Data, &items) != nil {
		return nil, 1, nil
	}
	return items, saved.NextPage, nil
}

// photoFacetProgressSaveTimeout bounds the save of progress that runs after the job context ended.
const photoFacetProgressSaveTimeout = 10 * time.Second

// keepPhotoFacetProgress saves the pages fetched before cause stopped the job
// and returns cause. A terminal Flickr error leaves nothing worth resuming.
func keepPhotoFacetProgress[T any](ctx context.Context, h PhotoFacets, job PhotoFacetJob, source catalog.PhotoFacetSource, limits PhotoFacetLimits, items []T, next int, cause error) error {
	if next <= 1 || isTerminalPhotoFacetError(cause) {
		return cause
	}
	data, err := json.Marshal(items)
	if err == nil {
		// A canceled job context is the usual reason to stop, and the progress must still be kept.
		// Detaching from it also drops its deadline, so the save gets a short one of its own.
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), photoFacetProgressSaveTimeout)
		defer cancel()
		err = h.Store.SavePhotoFacetProgress(saveCtx, catalog.PhotoFacetProgress{
			PhotoID: job.PhotoID, Facet: job.Facet, PhotoUpdatedAt: source.LastUpdate,
			PageSize: limits.PageSize, NextPage: next, Data: data, SavedAt: h.now(),
		})
	}
	if err != nil {
		return errors.Join(cause, fmt.Errorf("crawl: save photo %d %s facet progress: %w", job.PhotoID, job.Facet, err))
	}
	return cause
}

func emptyPhotoFacet(facet string) ([]byte, error) {
	switch facet {
	case PhotoInfoFacet, PhotoExifFacet:
		return []byte(`{}`), nil
	case PhotoContextsFacet:
		return []byte(`{"set":[],"pool":[]}`), nil
	case PhotoCommentsFacet, PhotoFavoritesFacet:
		return []byte(`[]`), nil
	default:
		return nil, errInvalidPhotoFacetJob
	}
}

func isTerminalPhotoFacetError(err error) bool {
	return errors.Is(err, flickr.ErrNotFound) || errors.Is(err, flickr.ErrPermission)
}

func (h PhotoFacets) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

func (h PhotoFacets) ready(ctx context.Context, job PhotoFacetJob) error {
	if ctx == nil || h.Store == nil || h.Flickr == nil || job.PhotoID <= 0 || job.KeyID <= 0 || !validPhotoFacet(job.Facet) {
		return errors.New("crawl: photo facets dependencies and identifiers are required")
	}
	return ctx.Err()
}
