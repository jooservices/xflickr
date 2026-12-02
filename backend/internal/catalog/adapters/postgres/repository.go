// Package postgres implements the catalog repository with PostgreSQL.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/jooservices/xflickr/internal/catalog/adapters/postgres/gen"
)

// Repository stores catalog records.
type Repository struct {
	queries        *gen.Queries
	db             gen.DBTX
	writeBatchSize int
}

// New creates a catalog repository backed by a pgx connection or pool.
func New(database gen.DBTX) (*Repository, error) {
	if database == nil {
		return nil, errors.New("catalog: postgres database is required")
	}
	return &Repository{queries: gen.New(database), db: database, writeBatchSize: UpsertPeopleBatchMax}, nil
}

// WithWriteBatchSize returns a repository using bounded catalog write chunks.
func (r *Repository) WithWriteBatchSize(size int) (*Repository, error) {
	if r == nil || size < 1 || size > UpsertPeopleBatchMax {
		return nil, errors.New("catalog: write batch size must be between 1 and 500")
	}
	copy := *r
	copy.writeBatchSize = size
	return &copy, nil
}

func validateBatchSize(size int) error {
	if size > UpsertPeopleBatchMax {
		return errors.New("catalog: batch exceeds 500 rows")
	}
	return nil
}

func validSizesStatus(status string) bool {
	return status == "none" || status == "provisional" || status == "confirmed" || status == "unavailable"
}

func jsonDocument(value []byte) bool { return json.Valid(value) }

func jsonOrObject(value []byte) []byte {
	if len(value) == 0 {
		return []byte(`{}`)
	}
	return value
}

func jsonOrArray(value []byte) []byte {
	if len(value) == 0 {
		return []byte(`[]`)
	}
	return value
}

func pgTime(value *time.Time) pgtype.Timestamptz {
	if value == nil {
		return pgtype.Timestamptz{}
	}
	return toPgTime(*value)
}

func toPgTime(value time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: value, Valid: true}
}

func seenAt(value time.Time) time.Time {
	if value.IsZero() {
		return time.Now().UTC()
	}
	return value
}

func executeBatch(ctx context.Context, db gen.DBTX, batch *pgx.Batch, facet string) error {
	if batch.Len() == 0 {
		return nil
	}
	results := db.SendBatch(ctx, batch)
	defer results.Close()
	for i := 0; i < batch.Len(); i++ {
		if _, err := results.Exec(); err != nil {
			return fmt.Errorf("catalog: upsert %s batch: %w", facet, err)
		}
	}
	return nil
}
