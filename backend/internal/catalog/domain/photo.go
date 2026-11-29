package domain

import (
	"encoding/json"
	"errors"
	"time"
)

// SizesStatus describes the confidence of a Flickr sizes response.
type SizesStatus string

const (
	SizesNone        SizesStatus = "none"
	SizesProvisional SizesStatus = "provisional"
	SizesConfirmed   SizesStatus = "confirmed"
	SizesUnavailable SizesStatus = "unavailable"
)

// Visibility is Flickr's photo visibility classification.
type Visibility string

const (
	VisibilityPublic  Visibility = "public"
	VisibilityFriends Visibility = "friends"
	VisibilityFamily  Visibility = "family"
	VisibilityPrivate Visibility = "private"
)

var ErrInvalidPhoto = errors.New("catalog: invalid photo")

// RestrictedPlaceholderServer is the listing server Flickr uses for media the
// authenticated account cannot access.
const RestrictedPlaceholderServer = "65535"

// Photo is the catalog representation. JSON fields contain their encoded JSON
// representation; Raw is uncompressed JSON at the domain boundary.
type Photo struct {
	ID             int64
	OwnerNSID      string
	Secret         string
	Server         string
	Title          string
	Description    string
	Tags           []string
	TakenAt        *time.Time
	UploadedAt     *time.Time
	LastUpdate     time.Time
	Visibility     Visibility
	License        string
	Media          string
	Geo            []byte
	Sizes          []byte
	SizesStatus    SizesStatus
	SizesCheckedAt *time.Time
	Raw            []byte
	ContentHash    []byte
	TombstonedAt   *time.Time
}

// PhotoFacetSource is the minimal photo state required before fetching
// optional metadata. SizesConfirmed applies the catalog's shared eligibility
// rule for current global and account-scoped size results.
type PhotoFacetSource struct {
	Secret         string
	LastUpdate     time.Time
	SizesConfirmed bool
}

// PhotoFacetUpdate is one completed optional facet of a photo: its data, the
// photo version it was fetched for and the fetch time.
type PhotoFacetUpdate struct {
	PhotoID        int64
	Facet          string
	Data           []byte
	PhotoUpdatedAt time.Time
	FetchedAt      time.Time
}

// PhotoFacetProgress is the saved partial result of a paged optional facet:
// the items already fetched and the next page to request, valid only for the
// photo version and page size they were fetched with.
type PhotoFacetProgress struct {
	PhotoID        int64
	Facet          string
	PhotoUpdatedAt time.Time
	PageSize       int
	NextPage       int
	Data           []byte
	SavedAt        time.Time
}

// Valid reports whether the progress can be stored: it names a photo, a facet
// and a photo version, resumes after the first page and carries a JSON document.
func (p PhotoFacetProgress) Valid() bool {
	return p.PhotoID > 0 && p.Facet != "" && !p.PhotoUpdatedAt.IsZero() && p.PageSize > 0 && p.NextPage > 1 &&
		!p.SavedAt.IsZero() && json.Valid(p.Data)
}

// Validate checks fields whose values are constrained by the catalog schema.
func (p Photo) Validate() error {
	if p.ID <= 0 || p.OwnerNSID == "" || p.LastUpdate.IsZero() || len(p.Raw) == 0 {
		return ErrInvalidPhoto
	}
	switch p.Visibility {
	case VisibilityPublic, VisibilityFriends, VisibilityFamily, VisibilityPrivate:
	default:
		return ErrInvalidPhoto
	}
	switch p.SizesStatus {
	case "", SizesNone, SizesProvisional, SizesConfirmed, SizesUnavailable:
	default:
		return ErrInvalidPhoto
	}
	return nil
}

// HasRestrictedPlaceholder reports whether Flickr listed this photo with its
// restricted placeholder server.
func (p Photo) HasRestrictedPlaceholder() bool {
	return p.Server == RestrictedPlaceholderServer
}

// CanReplaceSizes enforces that provisional Flickr size data cannot downgrade
// a confirmed record.
func CanReplaceSizes(current, incoming SizesStatus) bool {
	return current != SizesConfirmed || incoming == SizesConfirmed
}
