package observations

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jooservices/xflickr/internal/catalog/app"
	"github.com/jooservices/xflickr/internal/catalog/domain"
)

type execStub struct {
	err   error
	calls int
}

type (
	dbtxStub struct{}
	rowStub  struct{}
)

func (rowStub) Scan(...any) error { return nil }
func (dbtxStub) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}
func (dbtxStub) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }
func (dbtxStub) QueryRow(context.Context, string, ...any) pgx.Row        { return rowStub{} }
func (dbtxStub) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults  { return nil }

func (s *execStub) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	s.calls++
	return pgconn.NewCommandTag("INSERT 0 1"), s.err
}

type catalogStub struct {
	people     []domain.Person
	photos     []domain.Photo
	err        error
	refreshErr error
}

func (s *catalogStub) EnsurePeople(_ context.Context, values []domain.Person) error {
	s.people = values
	return s.err
}

func (s *catalogStub) RefreshChangedPeople(context.Context, []domain.Person) error {
	return s.refreshErr
}

func (s *catalogStub) UpsertPhotos(_ context.Context, values []domain.Photo) error {
	s.photos = values
	return s.err
}

type observerStub struct {
	facts []app.Observation
	err   error
}

func (s *observerStub) Observe(_ context.Context, fact app.Observation) error {
	s.facts = append(s.facts, fact)
	return s.err
}

func (s *observerStub) ObserveMany(_ context.Context, facts []app.Observation) error {
	s.facts = append(s.facts, facts...)
	return s.err
}

func TestWriterObservedUpserts(t *testing.T) {
	ctx := context.Background()
	catalog := &catalogStub{}
	observer := &observerStub{}
	writer := newWriter(3, 4, catalog, observer)
	people := []domain.Person{{NSID: "person@flickr", Username: "person"}}
	if err := writer.UpsertPeople(ctx, people); err != nil {
		t.Fatal(err)
	}
	photos := []domain.Photo{{ID: 52}}
	if err := writer.UpsertPhotos(ctx, photos); err != nil {
		t.Fatal(err)
	}
	if len(catalog.people) != 1 || len(catalog.photos) != 1 || len(observer.facts) != 2 {
		t.Fatalf("writes = people:%d photos:%d observations:%d", len(catalog.people), len(catalog.photos), len(observer.facts))
	}
	if observer.facts[0].RecordKind != "person" || observer.facts[0].RecordID != "person@flickr" || observer.facts[1].RecordKind != "photo" || observer.facts[1].RecordID != "52" {
		t.Fatalf("observations = %+v", observer.facts)
	}
}

func TestWriterErrors(t *testing.T) {
	ctx := context.Background()
	if err := (*Writer)(nil).UpsertPeople(ctx, nil); err == nil {
		t.Fatal("expected incomplete writer error")
	}
	writer := newWriter(0, 0, &catalogStub{}, &observerStub{})
	if err := writer.UpsertPhotos(ctx, nil); err == nil {
		t.Fatal("expected invalid scope error")
	}
	wantErr := errors.New("catalog failed")
	if err := newWriter(1, 2, &catalogStub{err: wantErr}, &observerStub{}).UpsertPeople(ctx, []domain.Person{{NSID: "p"}}); !errors.Is(err, wantErr) {
		t.Fatalf("catalog error = %v", err)
	}
	wantErr = errors.New("refresh failed")
	if err := newWriter(1, 2, &catalogStub{refreshErr: wantErr}, &observerStub{}).RefreshPeople(ctx, []domain.Person{{NSID: "p"}}); !errors.Is(err, wantErr) {
		t.Fatalf("refresh error = %v", err)
	}
	wantErr = errors.New("observer failed")
	if err := newWriter(1, 2, &catalogStub{}, &observerStub{err: wantErr}).UpsertPhotos(ctx, []domain.Photo{{ID: 4}}); !errors.Is(err, wantErr) {
		t.Fatalf("observer error = %v", err)
	}
	if err := newWriter(1, 2, &catalogStub{}, &observerStub{}).UpsertPhotos(nil, nil); err == nil {
		t.Fatal("expected missing context error")
	}
}

func TestObserver(t *testing.T) {
	if _, err := New(nil, 1, 2); err == nil {
		t.Fatal("expected missing database error")
	}
	if _, err := New(nil, 0, 0); err == nil {
		t.Fatal("expected invalid scope error")
	}
	if _, err := New(dbtxStub{}, 1, 2); err != nil {
		t.Fatalf("New() error = %v", err)
	}
	stub := &execStub{}
	observer := observer{db: stub}
	if err := observer.Observe(context.Background(), app.Observation{UserID: 1, FlickrAccountID: 2, RecordKind: "photo", RecordID: "8"}); err != nil || stub.calls != 1 {
		t.Fatalf("Observe() = %v, calls %d", err, stub.calls)
	}
	for _, fact := range []app.Observation{{}, {UserID: 1, FlickrAccountID: 2, RecordKind: "invalid", RecordID: "1"}} {
		if err := observer.Observe(context.Background(), fact); err == nil {
			t.Fatal("expected invalid observation")
		}
	}
	wantErr := errors.New("insert failed")
	stub.err = wantErr
	if err := observer.Observe(context.Background(), app.Observation{UserID: 1, FlickrAccountID: 2, RecordKind: "person", RecordID: "p"}); !errors.Is(err, wantErr) {
		t.Fatalf("Observe() error = %v", err)
	}
}

func TestWriterDeduplicatesWithinPage(t *testing.T) {
	observer := &observerStub{}
	writer := newWriter(1, 2, &catalogStub{}, observer)
	if err := writer.UpsertPeople(context.Background(), []domain.Person{{NSID: "p"}, {NSID: "p"}}); err != nil {
		t.Fatal(err)
	}
	if err := writer.UpsertPhotos(context.Background(), []domain.Photo{{ID: 1}, {ID: 1}}); err != nil {
		t.Fatal(err)
	}
	if len(observer.facts) != 4 {
		t.Fatalf("observations=%d", len(observer.facts))
	}
	if _, err := New(dbtxStub{}, 0, 2); err == nil {
		t.Fatal("invalid user accepted")
	}
	if err := newWriter(1, 2, &catalogStub{err: errors.New("failed")}, observer).UpsertPhotos(context.Background(), []domain.Photo{{ID: 1}}); err == nil {
		t.Fatal("photo failure ignored")
	}
	if err := newWriter(1, 2, &catalogStub{}, &observerStub{err: errors.New("failed")}).UpsertPeople(context.Background(), []domain.Person{{NSID: "p"}}); err == nil {
		t.Fatal("person observation failure ignored")
	}
}

type recordingExec struct {
	args [][]any
	err  error
}

func (r *recordingExec) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	r.args = append(r.args, args)
	return pgconn.NewCommandTag("INSERT 0 1"), r.err
}

func photoFacts(n int) []app.Observation {
	facts := make([]app.Observation, 0, n)
	for i := 1; i <= n; i++ {
		facts = append(facts, app.Observation{UserID: 1, FlickrAccountID: 2, RecordKind: "photo", RecordID: strconv.Itoa(i)})
	}
	return facts
}

func TestObserveManyOneStatementPerKind(t *testing.T) {
	exec := &recordingExec{}
	facts := append(photoFacts(500), app.Observation{UserID: 1, FlickrAccountID: 2, RecordKind: "person", RecordID: "p"})
	if err := (observer{db: exec}).ObserveMany(context.Background(), facts); err != nil || len(exec.args) != 2 {
		t.Fatalf("ObserveMany() = %v, statements %d", err, len(exec.args))
	}
}

func TestObserveManyChunksByFiveHundred(t *testing.T) {
	exec := &recordingExec{}
	if err := (observer{db: exec}).ObserveMany(context.Background(), photoFacts(1200)); err != nil {
		t.Fatal(err)
	}
	sizes := []int{}
	for _, args := range exec.args {
		sizes = append(sizes, len(args[3].([]string)))
	}
	if len(sizes) != 3 || sizes[0] != 500 || sizes[1] != 500 || sizes[2] != 200 {
		t.Fatalf("chunk sizes = %v", sizes)
	}
}

func TestObserveManyRejectsInvalidBeforeSQL(t *testing.T) {
	for _, bad := range []app.Observation{
		{UserID: 1, FlickrAccountID: 2, RecordKind: "photo"},
		{UserID: 1, FlickrAccountID: 2, RecordKind: "album", RecordID: "1"},
	} {
		exec := &recordingExec{}
		facts := append(photoFacts(2), bad)
		if err := (observer{db: exec}).ObserveMany(context.Background(), facts); err == nil || len(exec.args) != 0 {
			t.Fatalf("invalid batch: err %v, statements %d", err, len(exec.args))
		}
	}
	if err := (observer{db: &recordingExec{}}).ObserveMany(nil, photoFacts(1)); err == nil {
		t.Fatal("missing context accepted")
	}
}

func TestObserveManyEmptyAndDuplicates(t *testing.T) {
	exec := &recordingExec{}
	o := observer{db: exec}
	if err := o.ObserveMany(context.Background(), nil); err != nil || len(exec.args) != 0 {
		t.Fatalf("empty: %v %d", err, len(exec.args))
	}
	dup := append(photoFacts(1), photoFacts(1)...)
	if err := o.ObserveMany(context.Background(), dup); err != nil || len(exec.args) != 1 || len(exec.args[0][3].([]string)) != 1 {
		t.Fatalf("duplicates: %v %v", err, exec.args)
	}
}

func TestObserveManyReturnsStatementError(t *testing.T) {
	wantErr := errors.New("insert failed")
	if err := (observer{db: &recordingExec{err: wantErr}}).ObserveMany(context.Background(), photoFacts(3)); !errors.Is(err, wantErr) {
		t.Fatalf("error = %v", err)
	}
}

func TestWriterPageStatementCount(t *testing.T) {
	exec := &recordingExec{}
	writer := newWriter(1, 2, &catalogStub{}, observer{db: exec})
	photos := make([]domain.Photo, 500)
	for i := range photos {
		photos[i] = domain.Photo{ID: int64(i + 1)}
	}
	people := make([]domain.Person, 20)
	for i := range people {
		people[i] = domain.Person{NSID: "p" + strconv.Itoa(i)}
	}
	if err := writer.EnsurePeople(context.Background(), people); err != nil {
		t.Fatal(err)
	}
	if err := writer.UpsertPhotos(context.Background(), photos); err != nil {
		t.Fatal(err)
	}
	if len(exec.args) != 2 {
		t.Fatalf("statements = %d", len(exec.args))
	}
}
