package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	catalog "github.com/jooservices/xflickr/internal/catalog/domain"
	"github.com/jooservices/xflickr/internal/crawl/domain"
	settingsdomain "github.com/jooservices/xflickr/internal/settings/domain"
)

var (
	// ErrNoKey means no eligible API key can serve the subject right now.
	ErrNoKey = errors.New("crawl: no eligible key")
	// ErrItemNotFound means the work item does not exist (it was deleted).
	ErrItemNotFound = errors.New("crawl: work item not found")
	// ErrEngineIncomplete means a required dependency is missing.
	ErrEngineIncomplete = errors.New("crawl: engine dependencies are required")
	// ErrCredentialDecryption means a persisted credential could not be opened.
	ErrCredentialDecryption = errors.New("crawl: stored credential cannot be decrypted")
)

// KeyChooser picks the API key that pays for a call about a person.
// Implementations return ErrNoKey when none is eligible.
type KeyChooser interface {
	Choose(ctx context.Context, personNSID string, lane domain.Lane) (int64, error)
}

// Permit is a granted quota permit. Done reports the call outcome, nil on success.
type Permit interface {
	Done(callErr error) error
}

// Governor hands out quota permits. A nil permit with a positive wait means
// no permit is available before that duration passes.
type Governor interface {
	Acquire(ctx context.Context, keyID int64, lane domain.Lane) (Permit, time.Duration, error)
}

// Request is one Flickr call on behalf of a work item.
type Request struct {
	AccountID   int64
	KeyID       int64
	UserID      int64
	SubjectNSID string
	Lane        domain.Lane
	Facet       string
	Attempt     int
	Method      string
	Params      map[string]string
}

// Flickr performs a call with the credentials of the key and user.
type Flickr interface {
	Call(ctx context.Context, request Request) (json.RawMessage, error)
}

// RequestResolver binds a call to a connected account before quota is acquired.
// The returned key must belong to the work item's user.
type RequestResolver interface {
	Resolve(context.Context, Request) (Request, error)
}

// ScopedCatalogWriter binds transactional catalog writes to actual call provenance.
type ScopedCatalogWriter interface {
	ForObserver(context.Context, int64, int64, settingsdomain.Effective) (CatalogWriter, error)
}

// QuotaWaitRecorder records a denied permit without counting an upstream call.
type QuotaWaitRecorder interface {
	RecordQuotaWait(context.Context, Request)
}

// NodeHealth receives reports that this node's IP is blocked (JOOXF-13).
type NodeHealth interface {
	ReportIPBlocked(ctx context.Context, keyID int64, cause error) error
}

// Deferral holds an item back until NotBefore.
type Deferral struct {
	NotBefore      time.Time
	ConsumeAttempt bool
	Reason         string
}

// StopRequest stops every active item of a user or key whose credential
// failed, and notifies the owner.
type StopRequest struct {
	ItemID int64
	UserID int64
	KeyID  int64
	Reason StopReason
}

// Store changes a work item outside a page commit.
type Store interface {
	Load(ctx context.Context, id int64) (domain.Item, error)
	// Start moves a ready item to running; it reports false when the item is
	// not runnable (finished, or already reclaimed).
	Start(ctx context.Context, id int64) (bool, error)
	// StampScanStart persists a photos/favorites scan-start checkpoint on the
	// stored cursor when it is still missing, before the first Flickr page.
	StampScanStart(ctx context.Context, id int64, at int64, expected domain.Cursor) error
	// BeginContactsScan selects the newest contacts scan for an account NSID.
	BeginContactsScan(ctx context.Context, id int64, accountNSID string, checkpointAt int64) (bool, error)
	// FinishStaleContactsScan marks a superseded contacts work item done without
	// changing a photos or favorites checkpoint.
	FinishStaleContactsScan(ctx context.Context, id int64) error
	Defer(ctx context.Context, id int64, deferral Deferral) error
	Finish(ctx context.Context, id int64) error
	Fail(ctx context.Context, id int64, reason string) error
	Stop(ctx context.Context, request StopRequest) error
}

// NewWork is a work item created while committing a page.
type NewWork struct {
	Kind    string
	Subject string
	UserID  int64
	Depth   int
	Cursor  domain.Cursor
	Reopen  bool
}

// WorkWriter changes work items inside the commit transaction.
type WorkWriter interface {
	// Lock reads the item and holds it until the transaction ends.
	Lock(ctx context.Context, id int64) (domain.Item, error)
	Enqueue(ctx context.Context, work NewWork) error
	Advance(ctx context.Context, id int64, cursor domain.Cursor) error
	Finish(ctx context.Context, id int64) error
}

// CatalogWriter writes catalog records inside the commit transaction.
type CatalogWriter interface {
	UpsertPeople(ctx context.Context, people []catalog.Person) error
	UpsertPhotos(ctx context.Context, photos []catalog.Photo) error
	UpsertFavorites(ctx context.Context, favorites []catalog.Favorite) error
	UpsertAlbums(ctx context.Context, albums []catalog.Album) error
	UpsertGalleries(ctx context.Context, galleries []catalog.Gallery) error
	UpsertGroups(ctx context.Context, groups []catalog.Group) error
	UpsertPersonGroups(ctx context.Context, groups []catalog.PersonGroup) error
	UpsertContacts(ctx context.Context, contacts []catalog.Contact) error
}

type peoplePageWriter interface {
	EnsurePeople(ctx context.Context, people []catalog.Person) error
	RefreshPeople(ctx context.Context, people []catalog.Person) error
}

// reconcilePhotoWriter confirms photos present in a full owner scan.
type reconcilePhotoWriter interface {
	RefreshReconciledPhotos(ctx context.Context, person string, photoIDs []int64, scannedAt time.Time) error
}

// InterestWriter records interests inside the commit transaction.
type InterestWriter interface {
	// ConnectedUsersForAccount lists active users connected to this Flickr NSID.
	ConnectedUsersForAccount(ctx context.Context, accountNSID string) ([]int64, error)
	Add(ctx context.Context, interest domain.Interest) error
}

// ObservationWriter records the observations of one page. Recording the same
// page twice stores nothing new.
type ObservationWriter interface {
	Record(ctx context.Context, itemID int64, page int, observations []domain.Observation) error
}

// ReconcileWriter applies the diff from a completed photos-and-favorites scan
// atomically with its final page.
type ReconcileWriter interface {
	Complete(ctx context.Context, userID int64, person string, scannedAt, completedAt time.Time) error
}

// ContactsReconcileWriter removes contact relationships absent from a complete
// contacts.getList refresh.
type ContactsReconcileWriter interface {
	// LockCurrentContactsScan checks and holds the current scan marker until the
	// page transaction commits, so a newer scan cannot race the catalog writes.
	LockCurrentContactsScan(ctx context.Context, itemID int64, accountNSID string, checkpointAt int64) (bool, error)
	CompleteContacts(ctx context.Context, userID int64, accountNSID string, scannedAt time.Time) error
}

// Writers is everything the commit transaction writes through.
type Writers struct {
	Work         WorkWriter
	Catalog      CatalogWriter
	Interests    InterestWriter
	Observations ObservationWriter
	Reconcile    ReconcileWriter
	Contacts     ContactsReconcileWriter
}

// UnitOfWork runs fn in one atomic transaction.
type UnitOfWork interface {
	Do(ctx context.Context, fn func(Writers) error) error
}

// ProgressNotifier is told that a user's crawl state changed after a page was
// processed, so live progress can be pushed to that user.
type ProgressNotifier interface {
	CrawlChanged(ctx context.Context, userID int64) error
}

// Engine runs work items for every registered facet: one task is one API page.
type CommittedObservationCache interface {
	Remember(userID, accountID int64, people []catalog.Person, photos []catalog.Photo)
}

type Engine struct {
	ObservationCache CommittedObservationCache
	States           EntityStates
	Registry         *Registry
	Store            Store
	Units            UnitOfWork
	Keys             KeyChooser
	Governor         Governor
	Flickr           Flickr
	Health           NodeHealth
	Progress         ProgressNotifier
	Settings         EffectiveSettings
	Timing           Timing
	Logger           *slog.Logger
	Now              func() time.Time
}

// ParseJobArgs reads the work item id from the scheduler's job arguments.
func ParseJobArgs(args []byte) (int64, error) {
	var payload struct {
		WorkItemID int64 `json:"work_item_id"`
	}
	if err := json.Unmarshal(args, &payload); err != nil || payload.WorkItemID <= 0 {
		return 0, errors.New("crawl: job arguments need a work_item_id")
	}
	return payload.WorkItemID, nil
}

// Handle processes the next page of one work item. Failures that belong to
// the item (quota, missing subject, bad credential, blocked IP, transient)
// are recorded on the item and return nil; an error means the page could not
// be committed and the job should run again, which is safe.
func (e *Engine) Handle(ctx context.Context, id int64) error {
	if err := e.ready(ctx); err != nil {
		return err
	}
	item, err := e.Store.Load(ctx, id)
	if errors.Is(err, ErrItemNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if item.State == domain.StateDone || item.State == domain.StateFailed {
		return nil
	}
	facet, ok := e.Registry.Get(item.Kind)
	if !ok {
		return e.Store.Fail(ctx, id, "unknown facet "+strconv.Quote(item.Kind))
	}
	started, err := e.Store.Start(ctx, id)
	if err != nil || !started {
		return err
	}
	if err := e.ensureScanStart(ctx, &item); err != nil {
		return err
	}
	if err := e.run(ctx, item, facet); err != nil {
		return err
	}
	e.notifyProgress(ctx, item.UserID)
	return nil
}

// ensureScanStart captures the scan-start checkpoint before the first page of
// an initial photos/favorites scan. The value is kept on the in-memory cursor
// and persisted so Finish and later page advances share the same bound.
func (e *Engine) ensureScanStart(ctx context.Context, item *domain.Item) error {
	if item == nil || !domain.NeedsScanStartCheckpoint(item.Kind) || item.Cursor.CheckpointAt > 0 {
		return nil
	}
	expected := item.Cursor
	if item.Cursor.Page > 1 {
		item.Cursor.Page = 1
		item.Cursor.Continuation = ""
	}
	at := e.now().Unix()
	item.Cursor.CheckpointAt = at
	if err := e.Store.StampScanStart(ctx, item.ID, at, expected); err != nil {
		return fmt.Errorf("crawl: stamp scan-start checkpoint: %w", err)
	}
	return nil
}

// notifyProgress reports a crawl state change; a failed notification never
// fails the page, which is already committed.
func (e *Engine) notifyProgress(ctx context.Context, userID int64) {
	if e.Progress == nil || userID <= 0 {
		return
	}
	if err := e.Progress.CrawlChanged(ctx, userID); err != nil {
		e.logger().WarnContext(ctx, "crawl progress notification failed", "user_id", userID, "error", err)
	}
}

func (e *Engine) run(ctx context.Context, item domain.Item, facet domain.Facet) error {
	if handled, err := e.suppressGlobal(ctx, item); handled || err != nil {
		return err
	}
	keyID, err := e.Keys.Choose(ctx, item.Subject, facet.Lane())
	if errors.Is(err, ErrNoKey) {
		return e.hold(ctx, item, e.Timing.withDefaults().QuotaWait, "no eligible key")
	}
	if err != nil {
		return err
	}
	request := Request{KeyID: keyID, UserID: item.UserID, SubjectNSID: item.Subject, Lane: facet.Lane(), Facet: item.Kind, Attempt: item.Attempts + 1, Method: item.Cursor.Method, Params: pageParams(item.Cursor)}
	if resolver, ok := e.Flickr.(RequestResolver); ok {
		request, err = resolver.Resolve(ctx, request)
		if err != nil {
			return e.hold(ctx, item, e.Timing.withDefaults().CredentialWait, err.Error())
		}
		keyID = request.KeyID
		item.AccountID = request.AccountID
	}
	if handled, err := e.suppressFacet(ctx, item, keyID, facet); handled || err != nil {
		return err
	}
	if item.Kind == domain.FacetContacts {
		current, err := e.Store.BeginContactsScan(ctx, item.ID, item.Subject, item.Cursor.CheckpointAt)
		if err != nil {
			return err
		}
		if !current {
			return e.Store.FinishStaleContactsScan(ctx, item.ID)
		}
	}
	permit, wait, err := e.Governor.Acquire(ctx, keyID, facet.Lane())
	if err != nil {
		return e.hold(ctx, item, e.Timing.withDefaults().QuotaWait, "quota governor: "+err.Error())
	}
	if permit == nil {
		if recorder, ok := e.Flickr.(QuotaWaitRecorder); ok {
			recorder.RecordQuotaWait(ctx, request)
		}
		return e.hold(ctx, item, wait, "waiting for quota")
	}
	payload, callErr := e.Flickr.Call(ctx, request)
	if doneErr := permit.Done(callErr); doneErr != nil {
		e.logger().WarnContext(ctx, "crawl permit release failed", "work_item_id", item.ID, "error", doneErr)
	}
	if callErr != nil {
		return e.callFailed(ctx, item, keyID, facet, callErr)
	}
	result, err := facet.Handle(ctx, domain.Page{Item: item, Number: item.Cursor.Page, Payload: payload})
	if err != nil {
		return e.fail(ctx, item, keyID, err)
	}
	return e.commit(ctx, item, result)
}

// pageParams adds the page number to the item's request parameters.
func pageParams(cursor domain.Cursor) map[string]string {
	params := make(map[string]string, len(cursor.Params)+1)
	for key, value := range cursor.Params {
		params[key] = value
	}
	if cursor.Continuation != "" {
		delete(params, "page")
		params["continuation"] = cursor.Continuation
	} else {
		params["page"] = strconv.Itoa(cursor.Page)
	}
	return params
}

// hold waits without consuming an attempt.
func (e *Engine) hold(ctx context.Context, item domain.Item, wait time.Duration, reason string) error {
	return e.Store.Defer(ctx, item.ID, Deferral{NotBefore: e.now().Add(wait), Reason: reason})
}

// fail applies the outcome of a failed call or page.
func (e *Engine) fail(ctx context.Context, item domain.Item, keyID int64, cause error) error {
	timing := e.Timing.withDefaults()
	var decryptionFailure interface{ CredentialDecryptionFailure() }
	if errors.Is(cause, ErrCredentialDecryption) || errors.As(cause, &decryptionFailure) {
		return e.hold(ctx, item, timing.CredentialWait, CredentialDecryptionReason)
	}
	switch Classify(cause) {
	case OutcomeWaitQuota:
		return e.hold(ctx, item, timing.QuotaWait, cause.Error())
	case OutcomeDone:
		return e.Store.Finish(ctx, item.ID)
	case OutcomeUnavailable:
		e.logger().WarnContext(ctx, "crawl resource unavailable", "work_item_id", item.ID, "kind", item.Kind, "error", cause)
		return e.Store.Fail(ctx, item.ID, UnavailableReason(cause))
	case OutcomeStop:
		return e.Store.Stop(ctx, StopRequest{ItemID: item.ID, UserID: item.UserID, KeyID: keyID, Reason: stopReason(cause)})
	case OutcomeRequeueBlocked:
		if e.Health != nil {
			if err := e.Health.ReportIPBlocked(ctx, keyID, cause); err != nil {
				e.logger().WarnContext(ctx, "crawl node health report failed", "work_item_id", item.ID, "error", err)
			}
		}
		return e.hold(ctx, item, timing.BlockedWait, cause.Error())
	default:
		if isRecoverableFlickrFailure(cause) {
			if item.Attempts+1 >= timing.RecoverableMaxAttempts {
				return e.Store.Fail(ctx, item.ID, "flickr unavailable after "+strconv.Itoa(timing.RecoverableMaxAttempts)+" attempts: "+cause.Error())
			}
			delay := min(timing.retryDelay(item.Attempts), MaxRetryDelay)
			return e.Store.Defer(ctx, item.ID, Deferral{NotBefore: e.now().Add(delay), ConsumeAttempt: true, Reason: cause.Error()})
		}
		if item.Attempts+1 >= timing.MaxAttempts {
			return e.Store.Fail(ctx, item.ID, cause.Error())
		}
		return e.Store.Defer(ctx, item.ID, Deferral{NotBefore: e.now().Add(timing.retryDelay(item.Attempts)), ConsumeAttempt: true, Reason: cause.Error()})
	}
}

// commit stores everything a page produced and moves the cursor in one unit
// of work. A page whose item moved on (finished, advanced or reclaimed) is
// skipped, so running a page twice changes nothing.
func (e *Engine) commit(ctx context.Context, item domain.Item, result domain.Result) error {
	var effective settingsdomain.Effective
	if item.UserID > 0 {
		var err error
		effective, err = e.Settings.Effective(ctx, item.UserID)
		if err != nil {
			return fmt.Errorf("crawl: load effective settings for user %d: %w", item.UserID, err)
		}
	}
	committed := false
	staleContactsScan := false
	err := e.Units.Do(ctx, func(w Writers) error {
		committed = false
		staleContactsScan = false
		current, err := w.Work.Lock(ctx, item.ID)
		if err != nil {
			return err
		}
		if current.State != domain.StateRunning || !sameCursor(current.Cursor, item.Cursor) {
			return nil
		}
		if item.Kind == domain.FacetContacts {
			if w.Contacts == nil {
				return errors.New("crawl: contacts scan guard is required")
			}
			currentScan, err := w.Contacts.LockCurrentContactsScan(ctx, item.ID, item.Subject, item.Cursor.CheckpointAt)
			if err != nil {
				return err
			}
			if !currentScan {
				staleContactsScan = true
				return nil
			}
		}
		if err := e.write(ctx, w, item, result, effective); err != nil {
			return err
		}
		if err := commitProgress(ctx, w.Work, item, result); err != nil {
			return err
		}
		committed = true
		return nil
	})
	if err != nil {
		return err
	}
	e.rememberCommittedObservations(committed, item, result)
	if staleContactsScan {
		return e.Store.FinishStaleContactsScan(ctx, item.ID)
	}
	if committed && result.CursorWarning != "" {
		e.logger().WarnContext(ctx, "crawl continuation stopped", "work_item_id", item.ID, "facet", item.Kind, "reason", result.CursorWarning)
	}
	return nil
}

func (e *Engine) rememberCommittedObservations(committed bool, item domain.Item, result domain.Result) {
	if !committed || e.ObservationCache == nil {
		return
	}
	people := append([]catalog.Person(nil), result.People...)
	people = append(people, contactSubjectPeople(result.Contacts)...)
	e.ObservationCache.Remember(item.UserID, item.AccountID, people, result.Photos)
}

func commitProgress(ctx context.Context, work WorkWriter, item domain.Item, result domain.Result) error {
	if result.NextWorkCursor != nil {
		return work.Advance(ctx, item.ID, *result.NextWorkCursor)
	}
	if result.HasMore {
		cursor := item.Cursor.Next().WithContinuation(result.NextCursor)
		return work.Advance(ctx, item.ID, cursor)
	}
	return work.Finish(ctx, item.ID)
}

func sameCursor(left, right domain.Cursor) bool {
	if left.Page != right.Page || left.Continuation != right.Continuation || left.Method != right.Method || left.CheckpointAt != right.CheckpointAt || len(left.Params) != len(right.Params) {
		return false
	}
	for key, value := range left.Params {
		if right.Params[key] != value {
			return false
		}
	}
	return true
}

func (e *Engine) write(ctx context.Context, w Writers, item domain.Item, result domain.Result, effective settingsdomain.Effective) error {
	if scoped, ok := w.Catalog.(ScopedCatalogWriter); ok {
		writer, err := scoped.ForObserver(ctx, item.UserID, item.AccountID, effective)
		if err != nil {
			return err
		}
		w.Catalog = writer
	}
	pageWriter, err := peoplePageWriterFor(w.Catalog, result.People, result.Contacts)
	if err != nil {
		return err
	}
	if err := writeCatalog(ctx, w.Catalog, pageWriter, result); err != nil {
		return err
	}
	if err := e.writePageEffects(ctx, w, item, result, effective.MaxDepth); err != nil {
		return err
	}
	if err := refreshReconciledPhotos(ctx, w.Catalog, item, result.Photos); err != nil {
		return err
	}
	if len(result.People) > 0 {
		return pageWriter.RefreshPeople(ctx, result.People)
	}
	return nil
}

// refreshReconciledPhotos runs late in the page transaction, after the normal
// upsert. The hourly no-op gate is safe for ordinary crawls, but a full scan
// must confirm every present owner photo at its scan checkpoint.
func refreshReconciledPhotos(ctx context.Context, catalogWriter CatalogWriter, item domain.Item, photos []catalog.Photo) error {
	if item.Kind != "reconcile" || item.Cursor.Method != "flickr.people.getPhotos" || len(photos) == 0 {
		return nil
	}
	writer, ok := catalogWriter.(reconcilePhotoWriter)
	if !ok || item.Subject == "" || item.Cursor.CheckpointAt <= 0 {
		return errors.New("crawl: reconciled photo writer and scan checkpoint are required")
	}
	ids := make([]int64, len(photos))
	for i, photo := range photos {
		ids[i] = photo.ID
	}
	return writer.RefreshReconciledPhotos(ctx, item.Subject, ids, time.Unix(item.Cursor.CheckpointAt, 0).UTC())
}

func (e *Engine) writePageEffects(ctx context.Context, w Writers, item domain.Item, result domain.Result, maxDepth int) error {
	if err := e.completeContactsReconciliation(ctx, w, item, result); err != nil {
		return err
	}
	if err := e.completeReconciliation(ctx, w, item, result); err != nil {
		return err
	}
	if len(result.Observations) > 0 {
		if err := w.Observations.Record(ctx, item.ID, item.Cursor.Page, result.Observations); err != nil {
			return err
		}
	}
	if item.Kind == domain.FacetContacts {
		if err := e.discoverContacts(ctx, w, item, result.Discoveries); err != nil {
			return err
		}
	} else if err := e.discover(ctx, w, item, result.Discoveries, maxDepth); err != nil {
		return err
	}
	return e.enqueuePageWork(ctx, w, item, result.Work)
}

func (e *Engine) completeReconciliation(ctx context.Context, writers Writers, item domain.Item, result domain.Result) error {
	if !result.CompleteReconcile {
		return nil
	}
	if writers.Reconcile == nil || item.UserID <= 0 || item.Subject == "" || item.Cursor.CheckpointAt <= 0 {
		return errors.New("crawl: reconcile completion requires a valid work item and writer")
	}
	scannedAt := time.Unix(item.Cursor.CheckpointAt, 0).UTC()
	return writers.Reconcile.Complete(ctx, item.UserID, item.Subject, scannedAt, e.now())
}

func (e *Engine) completeContactsReconciliation(ctx context.Context, writers Writers, item domain.Item, result domain.Result) error {
	if item.Kind != "contacts" || result.HasMore {
		return nil
	}
	if writers.Contacts == nil || item.UserID <= 0 || item.Subject == "" || item.Cursor.CheckpointAt <= 0 {
		return errors.New("crawl: contacts reconciliation requires a valid work item and writer")
	}
	scannedAt := time.Unix(item.Cursor.CheckpointAt, 0).UTC()
	return writers.Contacts.CompleteContacts(ctx, item.UserID, item.Subject, scannedAt)
}

func (e *Engine) enqueuePageWork(ctx context.Context, writers Writers, item domain.Item, work []domain.WorkSpec) error {
	for _, spec := range work {
		if err := e.enqueue(ctx, writers, item, spec, item.Depth); err != nil {
			return err
		}
	}
	return nil
}

func peoplePageWriterFor(writer CatalogWriter, people []catalog.Person, contacts []catalog.Contact) (peoplePageWriter, error) {
	if len(people) == 0 && len(contacts) == 0 {
		return nil, nil
	}
	pageWriter, ok := writer.(peoplePageWriter)
	if !ok {
		return nil, errors.New("crawl: catalog writer does not support ordered people writes")
	}
	return pageWriter, nil
}

func writeCatalog(ctx context.Context, writer CatalogWriter, pageWriter peoplePageWriter, result domain.Result) error {
	people := append([]catalog.Person(nil), result.People...)
	people = append(people, contactSubjectPeople(result.Contacts)...)
	if err := writeIfNonEmpty(ctx, people, func(ctx context.Context, people []catalog.Person) error {
		return pageWriter.EnsurePeople(ctx, people)
	}); err != nil {
		return err
	}
	if err := writeIfNonEmpty(ctx, result.Photos, writer.UpsertPhotos); err != nil {
		return err
	}
	if err := writeIfNonEmpty(ctx, result.Favorites, writer.UpsertFavorites); err != nil {
		return err
	}
	if err := writeIfNonEmpty(ctx, result.Albums, writer.UpsertAlbums); err != nil {
		return err
	}
	if err := writeIfNonEmpty(ctx, result.Galleries, writer.UpsertGalleries); err != nil {
		return err
	}
	if err := writeIfNonEmpty(ctx, result.Groups, writer.UpsertGroups); err != nil {
		return err
	}
	if err := writeIfNonEmpty(ctx, result.PersonGroups, writer.UpsertPersonGroups); err != nil {
		return err
	}
	return writeIfNonEmpty(ctx, result.Contacts, writer.UpsertContacts)
}

func writeIfNonEmpty[T any](ctx context.Context, values []T, write func(context.Context, []T) error) error {
	if len(values) == 0 {
		return nil
	}
	return write(ctx, values)
}

func contactSubjectPeople(contacts []catalog.Contact) []catalog.Person {
	seen := make(map[string]struct{}, len(contacts))
	people := make([]catalog.Person, 0, len(contacts))
	for _, contact := range contacts {
		if contact.PersonNSID == "" {
			continue
		}
		if _, ok := seen[contact.PersonNSID]; ok {
			continue
		}
		seen[contact.PersonNSID] = struct{}{}
		people = append(people, catalog.Person{NSID: contact.PersonNSID, Username: contact.PersonNSID})
	}
	return people
}

// discover records an interest one level deeper for each found person, unless
// that exceeds the user's maximum depth, and plans the person's work.
func (e *Engine) discover(ctx context.Context, w Writers, item domain.Item, found []domain.Discovery, maxDepth int) error {
	depth := item.Depth + 1
	if item.UserID <= 0 || depth > maxDepth {
		return nil
	}
	for _, discovery := range found {
		interest := domain.Interest{UserID: item.UserID, PersonNSID: discovery.NSID, Depth: depth, Via: discovery.Via}
		if err := interest.Validate(); err != nil {
			return err
		}
		if err := w.Interests.Add(ctx, interest); err != nil {
			return err
		}
		for _, spec := range e.Registry.Plan(ctx, domain.Person{NSID: discovery.NSID, UserID: item.UserID, Depth: depth}) {
			if err := e.enqueue(ctx, w, item, spec, depth); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) discoverContacts(ctx context.Context, w Writers, item domain.Item, found []domain.Discovery) error {
	users, err := w.Interests.ConnectedUsersForAccount(ctx, item.Subject)
	if err != nil {
		return fmt.Errorf("crawl: list users for contacts account %q: %w", item.Subject, err)
	}
	for _, userID := range users {
		effective, err := e.Settings.Effective(ctx, userID)
		if err != nil {
			return fmt.Errorf("crawl: load max depth for user %d: %w", userID, err)
		}
		userItem := item
		userItem.UserID = userID
		if err := e.discover(ctx, w, userItem, found, effective.MaxDepth); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) enqueue(ctx context.Context, w Writers, item domain.Item, spec domain.WorkSpec, depth int) error {
	if spec.Kind == "" {
		spec.Kind = item.Kind
	}
	if _, ok := e.Registry.Get(spec.Kind); !ok {
		return fmt.Errorf("crawl: work for unknown facet %q", spec.Kind)
	}
	if err := spec.Validate(); err != nil {
		return err
	}
	if domain.NeedsScanStartCheckpoint(spec.Kind) && spec.CheckpointAt <= 0 {
		spec.CheckpointAt = e.now().Unix()
	}
	return w.Work.Enqueue(ctx, NewWork{Kind: spec.Kind, Subject: spec.Subject, UserID: item.UserID, Depth: depth, Cursor: domain.NewCursor(spec), Reopen: spec.Reopen})
}

func (e *Engine) ready(ctx context.Context) error {
	if ctx == nil {
		return ErrContextRequired
	}
	if e.Registry == nil || e.Store == nil || e.Units == nil || e.Keys == nil || e.Governor == nil || e.Flickr == nil || e.Settings == nil {
		return ErrEngineIncomplete
	}
	return ctx.Err()
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) logger() *slog.Logger {
	if e.Logger != nil {
		return e.Logger
	}
	return slog.Default()
}

func engineAccess(item domain.Item, keyID int64) (EntityAccess, bool) {
	ref, ok := AddressedEntity(Request{Method: item.Cursor.Method, Params: item.Cursor.Params})
	return EntityAccess{EntityRef: ref, Facet: item.Cursor.Method, UserID: item.UserID, KeyID: keyID}, ok
}

func (e *Engine) skipFacet(ctx context.Context, item domain.Item, facet domain.Facet) error {
	if skipper, ok := facet.(interface {
		Skipped(context.Context, domain.Page) (domain.Result, error)
	}); ok {
		result, err := skipper.Skipped(ctx, domain.Page{Item: item, Number: item.Cursor.Page})
		if err != nil {
			return err
		}
		return e.commit(ctx, item, result)
	}
	return e.Store.Finish(ctx, item.ID)
}

func (e *Engine) suppressGlobal(ctx context.Context, item domain.Item) (bool, error) {
	access, ok := engineAccess(item, 0)
	access.UserID = 0
	if !ok {
		return false, nil
	}
	blocked, err := entitySuppressed(ctx, e.States, access, e.now())
	if err != nil || !blocked {
		return false, err
	}
	return true, e.Store.Finish(ctx, item.ID)
}

func (e *Engine) suppressFacet(ctx context.Context, item domain.Item, keyID int64, facet domain.Facet) (bool, error) {
	access, ok := engineAccess(item, keyID)
	if !ok {
		return false, nil
	}
	blocked, err := entitySuppressed(ctx, e.States, access, e.now())
	if err != nil || !blocked {
		return false, err
	}
	return true, e.skipFacet(ctx, item, facet)
}

func (e *Engine) callFailed(ctx context.Context, item domain.Item, keyID int64, facet domain.Facet, cause error) error {
	access, ok := engineAccess(item, keyID)
	state := FailureState(access.EntityRef, cause)
	if e.States == nil || !ok || state == "" {
		return e.fail(ctx, item, keyID, cause)
	}
	effective, err := e.Settings.Effective(ctx, item.UserID)
	if err != nil {
		return err
	}
	if err := recordEntityFailure(ctx, e.States, access, cause, e.now(), effective.RestrictedRecheckInterval); err != nil {
		return err
	}
	if state == "restricted" {
		return e.skipFacet(ctx, item, facet)
	}
	return e.Store.Finish(ctx, item.ID)
}
