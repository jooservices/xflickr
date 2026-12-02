// Package observations records catalog upserts together with their provenance.
package observations

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5/pgconn"

	basepostgres "github.com/jooservices/xflickr/internal/catalog/adapters/postgres"
	"github.com/jooservices/xflickr/internal/catalog/adapters/postgres/gen"
	"github.com/jooservices/xflickr/internal/catalog/app"
	"github.com/jooservices/xflickr/internal/catalog/domain"
)

type upserter interface {
	EnsurePeople(context.Context, []domain.Person) error
	RefreshChangedPeople(context.Context, []domain.Person) error
	UpsertPhotos(context.Context, []domain.Photo) error
}

type execer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

type observer struct {
	db        execer
	chunkSize int
	cache     *Cache
}

// observationChunkMax bounds the ids sent in one set-based statement.
const observationChunkMax = 500

func validObservation(fact app.Observation) bool {
	return fact.UserID > 0 && fact.FlickrAccountID > 0 && fact.RecordID != "" && (fact.RecordKind == "person" || fact.RecordKind == "photo")
}

func (o observer) Observe(ctx context.Context, fact app.Observation) error {
	if ctx == nil || !validObservation(fact) {
		return errors.New("catalog: invalid observation")
	}
	_, err := o.db.Exec(ctx, `INSERT INTO observations (user_id, flickr_account_id, record_kind, record_id) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, fact.UserID, fact.FlickrAccountID, fact.RecordKind, fact.RecordID)
	return err
}

type observationScope struct {
	userID    int64
	accountID int64
	kind      string
}

// ObserveMany validates every fact first, then writes each user, account and
// kind group with one unnest statement per chunk of unique ids.
func (o observer) ObserveMany(ctx context.Context, facts []app.Observation) error {
	if ctx == nil {
		return errors.New("catalog: invalid observation")
	}
	scopes := make([]observationScope, 0, 2)
	ids := map[observationScope][]string{}
	seen := map[observationScope]map[string]bool{}
	for _, fact := range facts {
		if !validObservation(fact) {
			return errors.New("catalog: invalid observation")
		}
		scope := observationScope{fact.UserID, fact.FlickrAccountID, fact.RecordKind}
		if seen[scope] == nil {
			seen[scope] = map[string]bool{}
			scopes = append(scopes, scope)
		}
		if !seen[scope][fact.RecordID] && !o.cache.Has(fact) {
			seen[scope][fact.RecordID] = true
			ids[scope] = append(ids[scope], fact.RecordID)
		}
	}
	for _, scope := range scopes {
		err := basepostgres.ForEachChunk(ids[scope], o.batchSize(), func(chunk []string) error {
			_, err := o.db.Exec(ctx, `INSERT INTO observations (user_id, flickr_account_id, record_kind, record_id) SELECT $1, $2, $3, id FROM unnest($4::text[]) AS ids(id) ON CONFLICT DO NOTHING`, scope.userID, scope.accountID, scope.kind, chunk)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (o observer) batchSize() int {
	if o.chunkSize < 1 || o.chunkSize > observationChunkMax {
		return observationChunkMax
	}
	return o.chunkSize
}

// Writer performs user-scoped catalog upserts through the supplied database
// handle. Passing a transaction keeps catalog rows and observations atomic.
type Writer struct {
	userID    int64
	accountID int64
	catalog   upserter
	observer  app.Observer
}

func New(database gen.DBTX, userID, accountID int64) (*Writer, error) {
	return NewWithConfig(database, userID, accountID, observationChunkMax, nil)
}

func NewWithConfig(database gen.DBTX, userID, accountID int64, batchSize int, cache *Cache) (*Writer, error) {
	if database == nil {
		return nil, errors.New("catalog: observation database is required")
	}
	if batchSize < 1 || batchSize > observationChunkMax {
		return nil, errors.New("catalog: observation batch size must be between 1 and 500")
	}
	if userID <= 0 || accountID <= 0 {
		return nil, errors.New("catalog: observation user and account are required")
	}
	repository, err := basepostgres.New(database)
	if err != nil {
		return nil, err
	}
	return newWriter(userID, accountID, repository, observer{db: database, chunkSize: batchSize, cache: cache}), nil
}

func newWriter(userID, accountID int64, repository upserter, observer app.Observer) *Writer {
	return &Writer{userID: userID, accountID: accountID, catalog: repository, observer: observer}
}

func (w *Writer) UpsertPeople(ctx context.Context, people []domain.Person) error {
	if err := w.EnsurePeople(ctx, people); err != nil {
		return err
	}
	return w.RefreshPeople(ctx, people)
}

func (w *Writer) EnsurePeople(ctx context.Context, people []domain.Person) error {
	if err := w.ready(ctx); err != nil {
		return err
	}
	if err := w.catalog.EnsurePeople(ctx, people); err != nil {
		return err
	}
	facts := make([]app.Observation, 0, len(people))
	for _, person := range people {
		facts = append(facts, app.Observation{UserID: w.userID, FlickrAccountID: w.accountID, RecordKind: "person", RecordID: person.NSID})
	}
	if err := w.observer.ObserveMany(ctx, facts); err != nil {
		return fmt.Errorf("catalog: observe person: %w", err)
	}
	return nil
}

func (w *Writer) RefreshPeople(ctx context.Context, people []domain.Person) error {
	if err := w.ready(ctx); err != nil {
		return err
	}
	if err := w.catalog.RefreshChangedPeople(ctx, people); err != nil {
		return fmt.Errorf("catalog: refresh people: %w", err)
	}
	return nil
}

func (w *Writer) UpsertPhotos(ctx context.Context, photos []domain.Photo) error {
	if err := w.ready(ctx); err != nil {
		return err
	}
	if err := w.catalog.UpsertPhotos(ctx, photos); err != nil {
		return err
	}
	facts := make([]app.Observation, 0, len(photos))
	for _, photo := range photos {
		facts = append(facts, app.Observation{UserID: w.userID, FlickrAccountID: w.accountID, RecordKind: "photo", RecordID: strconv.FormatInt(photo.ID, 10)})
	}
	if err := w.observer.ObserveMany(ctx, facts); err != nil {
		return fmt.Errorf("catalog: observe photo: %w", err)
	}
	return nil
}

func (w *Writer) ready(ctx context.Context) error {
	if ctx == nil || w == nil || w.userID <= 0 || w.accountID <= 0 || w.catalog == nil || w.observer == nil {
		return errors.New("catalog: observed writer is incomplete")
	}
	return nil
}
