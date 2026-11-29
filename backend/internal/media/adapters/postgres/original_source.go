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

// OriginalSource reads the CDN URL of a photo's original size from the
// confirmed sizes stored with the photo.
type OriginalSource struct {
	Pool originalSourcePool
}

var _ app.OriginalSource = OriginalSource{}

// OriginalURL returns the original size URL of photoID, or app.ErrNoOriginalSize
// when the photo has none.
func (s OriginalSource) OriginalURL(ctx context.Context, photoID int64) (string, error) {
	if s.Pool == nil || ctx == nil || photoID <= 0 {
		return "", errors.New("media: original source database, context and photo id are required")
	}
	var sizes []byte
	if err := s.Pool.QueryRow(ctx, `SELECT sizes FROM photos WHERE id=$1`, photoID).Scan(&sizes); err != nil {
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
