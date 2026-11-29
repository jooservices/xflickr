package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jooservices/xflickr/internal/catalog/domain"
)

// PhotoFacetCompleted reports whether the facet was already stored for the
// given photo version or a newer one, using the rule the photo lane applies
// when it selects optional work.
func (r *Repository) PhotoFacetCompleted(ctx context.Context, photoID int64, facet string, version time.Time) (bool, error) {
	if r == nil || r.db == nil || ctx == nil || photoID <= 0 || facet == "" || version.IsZero() {
		return false, errors.New("catalog: photo facet completion database, context, id, facet and version are required")
	}
	var completed bool
	err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM photo_facet_status WHERE photo_id=$1 AND facet=$2 AND photo_updated_at >= $3)`,
		photoID, facet, version).Scan(&completed)
	if err != nil {
		return false, fmt.Errorf("catalog: check photo %d %s facet completion: %w", photoID, facet, err)
	}
	return completed, nil
}

// LoadPhotoFacetProgress returns the saved partial pages of a paged facet.
func (r *Repository) LoadPhotoFacetProgress(ctx context.Context, photoID int64, facet string) (domain.PhotoFacetProgress, bool, error) {
	if r == nil || r.db == nil || ctx == nil || photoID <= 0 || facet == "" {
		return domain.PhotoFacetProgress{}, false, errors.New("catalog: photo facet progress database, context, id and facet are required")
	}
	progress := domain.PhotoFacetProgress{PhotoID: photoID, Facet: facet}
	err := r.db.QueryRow(ctx, `SELECT photo_updated_at, page_size, next_page, data, saved_at FROM photo_facet_progress WHERE photo_id=$1 AND facet=$2`,
		photoID, facet).Scan(&progress.PhotoUpdatedAt, &progress.PageSize, &progress.NextPage, &progress.Data, &progress.SavedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PhotoFacetProgress{}, false, nil
	}
	if err != nil {
		return domain.PhotoFacetProgress{}, false, fmt.Errorf("catalog: load photo %d %s facet progress: %w", photoID, facet, err)
	}
	return progress, true, nil
}

// SavePhotoFacetProgress stores the pages fetched so far, replacing any earlier
// progress of the same photo and facet.
func (r *Repository) SavePhotoFacetProgress(ctx context.Context, progress domain.PhotoFacetProgress) error {
	if r == nil || r.db == nil || ctx == nil || !progress.Valid() {
		return errors.New("catalog: invalid photo facet progress")
	}
	_, err := r.db.Exec(ctx, `INSERT INTO photo_facet_progress (photo_id, facet, photo_updated_at, page_size, next_page, data, saved_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (photo_id,facet) DO UPDATE SET photo_updated_at=EXCLUDED.photo_updated_at, page_size=EXCLUDED.page_size,
			next_page=EXCLUDED.next_page, data=EXCLUDED.data, saved_at=EXCLUDED.saved_at`,
		progress.PhotoID, progress.Facet, progress.PhotoUpdatedAt, progress.PageSize, progress.NextPage, progress.Data, progress.SavedAt)
	if err != nil {
		return fmt.Errorf("catalog: save photo %d %s facet progress: %w", progress.PhotoID, progress.Facet, err)
	}
	return nil
}
