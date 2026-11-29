package domain

import (
	"errors"
	"testing"
	"time"
)

func TestCanReplaceSizes(t *testing.T) {
	for _, test := range []struct {
		current, incoming SizesStatus
		want              bool
	}{
		{SizesNone, SizesProvisional, true},
		{SizesProvisional, SizesConfirmed, true},
		{SizesConfirmed, SizesProvisional, false},
		{SizesConfirmed, SizesConfirmed, true},
	} {
		if got := CanReplaceSizes(test.current, test.incoming); got != test.want {
			t.Errorf("CanReplaceSizes(%q, %q) = %v, want %v", test.current, test.incoming, got, test.want)
		}
	}
}

func TestPhotoHasRestrictedPlaceholder(t *testing.T) {
	if !(Photo{Server: RestrictedPlaceholderServer}).HasRestrictedPlaceholder() {
		t.Error("restricted placeholder server not detected")
	}
	for _, server := range []string{"", "1", "65534", "65536"} {
		if (Photo{Server: server}).HasRestrictedPlaceholder() {
			t.Errorf("server %q reported as restricted placeholder", server)
		}
	}
}

func TestPhotoValidate(t *testing.T) {
	valid := Photo{ID: 1, OwnerNSID: "person@example", LastUpdate: time.Now(), Visibility: VisibilityPublic, Raw: []byte(`{}`)}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid photo rejected: %v", err)
	}
	invalid := []Photo{
		{},
		{ID: 1, OwnerNSID: "person", LastUpdate: time.Now(), Visibility: "unknown", Raw: []byte(`{}`)},
		{ID: 1, OwnerNSID: "person", LastUpdate: time.Now(), Visibility: VisibilityPublic, SizesStatus: "unknown", Raw: []byte(`{}`)},
	}
	for _, photo := range invalid {
		if err := photo.Validate(); !errors.Is(err, ErrInvalidPhoto) {
			t.Errorf("Validate() error = %v, want ErrInvalidPhoto", err)
		}
	}
}

func TestPhotoFacetProgressValid(t *testing.T) {
	at := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	valid := PhotoFacetProgress{PhotoID: 42, Facet: "comments", PhotoUpdatedAt: at, PageSize: 50, NextPage: 2, Data: []byte(`[]`), SavedAt: at}
	if !valid.Valid() {
		t.Fatal("complete progress was rejected")
	}
	for name, change := range map[string]func(*PhotoFacetProgress){
		"photo":   func(p *PhotoFacetProgress) { p.PhotoID = 0 },
		"facet":   func(p *PhotoFacetProgress) { p.Facet = "" },
		"version": func(p *PhotoFacetProgress) { p.PhotoUpdatedAt = time.Time{} },
		"size":    func(p *PhotoFacetProgress) { p.PageSize = 0 },
		"page":    func(p *PhotoFacetProgress) { p.NextPage = 1 },
		"saved":   func(p *PhotoFacetProgress) { p.SavedAt = time.Time{} },
		"data":    func(p *PhotoFacetProgress) { p.Data = []byte(`{`) },
	} {
		invalid := valid
		change(&invalid)
		if invalid.Valid() {
			t.Errorf("progress with an invalid %s was accepted", name)
		}
	}
}
