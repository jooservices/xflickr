package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/jooservices/xflickr/internal/media/app"
)

func TestOriginalFromSizesPicksTheOriginalSource(t *testing.T) {
	sizes := []byte(`[{"label":"Large 1024","source":"https://cdn.example/l.jpg"},{"label":"Original","source":"https://cdn.example/o.jpg"}]`)
	got, err := originalFromSizes(sizes)
	if err != nil || got != "https://cdn.example/o.jpg" {
		t.Fatalf("originalFromSizes() = %q, %v", got, err)
	}
}

func TestOriginalFromSizesReportsAMissingOriginal(t *testing.T) {
	for name, sizes := range map[string]string{
		"no sizes":        `[]`,
		"other sizes":     `[{"label":"Large 1024","source":"https://cdn.example/l.jpg"}]`,
		"empty source":    `[{"label":"Original","source":""}]`,
		"not an http url": `[{"label":"Original","source":"ftp://cdn.example/o.jpg"}]`,
		"null":            `null`,
	} {
		if _, err := originalFromSizes([]byte(sizes)); !errors.Is(err, app.ErrNoOriginalSize) {
			t.Errorf("%s: error = %v, want ErrNoOriginalSize", name, err)
		}
	}
}

func TestOriginalFromSizesRejectsInvalidJSON(t *testing.T) {
	if _, err := originalFromSizes([]byte(`{`)); err == nil || errors.Is(err, app.ErrNoOriginalSize) {
		t.Fatalf("error = %v, want a decode error that is not ErrNoOriginalSize", err)
	}
}

func TestOriginalSourceRejectsInvalidArguments(t *testing.T) {
	if _, err := (OriginalSource{}).OriginalURL(t.Context(), 1, 1); err == nil {
		t.Fatal("OriginalURL accepted a nil pool")
	}
	if _, err := (OriginalSource{Pool: unusedPool{}}).OriginalURL(t.Context(), 1, 0); err == nil {
		t.Fatal("OriginalURL accepted an invalid photo id")
	}
	if _, err := (OriginalSource{Pool: unusedPool{}}).OriginalURL(t.Context(), 0, 1); err == nil {
		t.Fatal("OriginalURL accepted an invalid download id")
	}
}

// unusedPool proves a rejected request never reaches the database.
type unusedPool struct{}

func (unusedPool) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

// scriptedPool answers every lookup with one prepared row result.
type scriptedPool struct {
	sizes []byte
	err   error
	query string
}

func (p *scriptedPool) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	p.query = query
	return scriptedRow{sizes: p.sizes, err: p.err}
}

type scriptedRow struct {
	sizes []byte
	err   error
}

func (r scriptedRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*[]byte) = r.sizes
	return nil
}

func TestOriginalSourceReadsTheStoredSizes(t *testing.T) {
	pool := &scriptedPool{sizes: []byte(`[{"label":"Original","source":"https://cdn.example/o.jpg"}]`)}
	got, err := (OriginalSource{Pool: pool}).OriginalURL(t.Context(), 7, 42)
	if err != nil || got != "https://cdn.example/o.jpg" {
		t.Fatalf("OriginalURL() = %q, %v", got, err)
	}
	if pool.query == "" {
		t.Fatal("the sizes were not read from the database")
	}
}

func TestOriginalSourceMapsAMissingPhotoToNoOriginalSize(t *testing.T) {
	_, err := (OriginalSource{Pool: &scriptedPool{err: pgx.ErrNoRows}}).OriginalURL(t.Context(), 7, 42)
	if !errors.Is(err, app.ErrNoOriginalSize) {
		t.Fatalf("error = %v, want ErrNoOriginalSize", err)
	}
}

func TestOriginalSourceReturnsDatabaseErrorsForRetry(t *testing.T) {
	boom := errors.New("connection reset")
	_, err := (OriginalSource{Pool: &scriptedPool{err: boom}}).OriginalURL(t.Context(), 7, 42)
	if !errors.Is(err, boom) || errors.Is(err, app.ErrNoOriginalSize) {
		t.Fatalf("error = %v, want the database error and not ErrNoOriginalSize", err)
	}
}
