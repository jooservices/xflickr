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
	if _, err := (OriginalSource{}).OriginalURL(t.Context(), 1); err == nil {
		t.Fatal("OriginalURL accepted a nil pool")
	}
	if _, err := (OriginalSource{Pool: unusedPool{}}).OriginalURL(t.Context(), 0); err == nil {
		t.Fatal("OriginalURL accepted an invalid photo id")
	}
}

// unusedPool proves a rejected request never reaches the database.
type unusedPool struct{}

func (unusedPool) QueryRow(context.Context, string, ...any) pgx.Row { return nil }
