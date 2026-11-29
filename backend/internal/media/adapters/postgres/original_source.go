package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/jooservices/xflickr/internal/media/app"
)

// originalLabel is the label Flickr gives the full-size file in a sizes list.
const originalLabel = "Original"

type originalSourcePool interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// originalSizeQuery returns the stored sizes that admitted the photo into the
// download and list an original: the shared sizes of a public photo first,
// then the sizes confirmed through the requesting user's own Flickr account.
// The conditions repeat the download candidate rule so a photo that was
// accepted can always be fetched.
const originalSizeQuery = `
SELECT sizes FROM (
  SELECT 1 AS rank, p.sizes FROM photos p
  WHERE p.id=$2 AND p.visibility='public' AND p.server<>'65535'
    AND p.sizes_status='confirmed' AND p.sizes_checked_at>=p.last_update
  UNION ALL
  SELECT 2 AS rank, pas.sizes FROM photo_account_sizes pas
  JOIN photos p ON p.id=pas.photo_id
  JOIN flickr_accounts fa ON fa.id=pas.account_id
  JOIN downloads d ON d.user_id=fa.user_id
  WHERE pas.photo_id=$2 AND d.id=$1 AND fa.status='ok' AND pas.sizes_status='confirmed'
    AND pas.photo_updated_at=p.last_update AND pas.photo_visibility=p.visibility
) s
WHERE jsonb_path_exists(s.sizes, '$[*] ? (@.label == "Original")')
ORDER BY rank LIMIT 1`

// OriginalSource reads the CDN URL of a photo's original size from the
// confirmed sizes that made the photo eligible for a download.
type OriginalSource struct {
	Pool originalSourcePool
}

var _ app.OriginalSource = OriginalSource{}

// OriginalURL returns the original size URL of photoID for downloadID, or
// app.ErrNoOriginalSize when no eligible sizes list one.
func (s OriginalSource) OriginalURL(ctx context.Context, downloadID, photoID int64) (string, error) {
	if s.Pool == nil || ctx == nil || downloadID <= 0 || photoID <= 0 {
		return "", errors.New("media: original source database, context, download id and photo id are required")
	}
	var sizes []byte
	if err := s.Pool.QueryRow(ctx, originalSizeQuery, downloadID, photoID).Scan(&sizes); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", app.ErrNoOriginalSize
		}
		return "", fmt.Errorf("media: load sizes of photo %d: %w", photoID, err)
	}
	return originalFromSizes(sizes)
}

func originalFromSizes(sizes []byte) (string, error) {
	var list []struct {
		Label  string `json:"label"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal(sizes, &list); err != nil {
		return "", fmt.Errorf("media: decode photo sizes: %w", err)
	}
	for _, size := range list {
		if size.Label != originalLabel {
			continue
		}
		if parsed, err := url.Parse(strings.TrimSpace(size.Source)); err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" {
			return parsed.String(), nil
		}
	}
	return "", app.ErrNoOriginalSize
}
