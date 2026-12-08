package facets

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	catalog "github.com/jooservices/xflickr/internal/catalog/domain"
	"github.com/jooservices/xflickr/internal/crawl/domain"
	"github.com/jooservices/xflickr/pkg/flickr"
)

func TestFacetPlansRequest500PhotosAndAllURLSizes(t *testing.T) {
	for _, facet := range []domain.Facet{Photos{}, Favorites{}} {
		specs := facet.Plan(t.Context(), domain.Person{NSID: "owner@N01"})
		if len(specs) != 1 || specs[0].Subject != "owner@N01" || specs[0].Params["per_page"] != "500" {
			t.Fatalf("%s plan = %#v", facet.Name(), specs)
		}
		if specs[0].Method == "" || specs[0].Params["user_id"] != "owner@N01" {
			t.Fatalf("%s request identity = %#v", facet.Name(), specs[0])
		}
		for _, size := range []string{"url_sq", "url_t", "url_s", "url_q", "url_m", "url_n", "url_z", "url_c", "url_l", "url_o"} {
			if !strings.Contains(specs[0].Params["extras"], size) {
				t.Errorf("%s extras missing %s", facet.Name(), size)
			}
		}
	}
	if (Photos{}).Plan(t.Context(), domain.Person{NSID: "p"})[0].Method != "flickr.people.getPhotos" {
		t.Fatal("photos plan uses the wrong Flickr method")
	}
	if (Favorites{}).Plan(t.Context(), domain.Person{NSID: "p"})[0].Method != "flickr.favorites.getList" {
		t.Fatal("favorites plan uses the wrong Flickr method")
	}
}

func TestPhotosFacetStoresPageWithProvisionalSizes(t *testing.T) {
	result, err := (Photos{}).Handle(t.Context(), domain.Page{Number: 1, Payload: []byte(pagePayload(2, 1, 1))})
	if err != nil {
		t.Fatal(err)
	}
	if !result.HasMore || len(result.Photos) != 1 || len(result.People) != 1 || len(result.Discoveries) != 0 {
		t.Fatalf("photos result = %#v", result)
	}
	photo := result.Photos[0]
	if photo.ID != 100 || photo.OwnerNSID != "owner-0@N01" || photo.SizesStatus != catalog.SizesProvisional {
		t.Fatalf("photo metadata = %#v", photo)
	}
	var sizes []struct {
		Source string `json:"source"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal(photo.Sizes, &sizes); err != nil {
		t.Fatal(err)
	}
	if len(sizes) != 10 || sizes[0].Source != "url_sq" || sizes[9].Source != "url_o" {
		t.Fatalf("provisional sizes = %s", photo.Sizes)
	}
}

func TestFavoritesFacetStoresPhotosAndUniqueOwnerDiscoveries(t *testing.T) {
	payload := strings.Replace(pagePayload(2, 2, 3), `"dateupload":"1700000000"`, `"dateupload":"1700000000","date_faved":"1700000200"`, 1)
	result, err := (Favorites{}).Handle(t.Context(), domain.Page{Item: domain.Item{Subject: "person"}, Number: 2, Payload: []byte(payload)})
	if err != nil {
		t.Fatal(err)
	}
	if result.HasMore || len(result.Photos) != 3 || len(result.Favorites) != 1 || len(result.People) != 2 || len(result.Discoveries) != 2 {
		t.Fatalf("favorites result sizes = photos:%d people:%d discoveries:%d more:%v", len(result.Photos), len(result.People), len(result.Discoveries), result.HasMore)
	}
	if result.Discoveries[0].Via != "favorite" || result.Discoveries[1].Via != "favorite" {
		t.Fatalf("discovery provenance = %#v", result.Discoveries)
	}
	if result.Photos[1].Visibility != catalog.VisibilityFriends || result.Photos[2].Visibility != catalog.VisibilityFamily {
		t.Fatalf("visibility mapping = %q, %q", result.Photos[1].Visibility, result.Photos[2].Visibility)
	}
}

func TestCatalogFacetsMapReturnedRecordsAndHandleEmptyPages(t *testing.T) {
	cases := []struct {
		facet        domain.Facet
		payload      string
		emptyPayload string
		check        func(domain.Result) bool
	}{
		{Albums{}, `{"photosets":{"pages":1,"photoset":[{"id":"a1","primary":"12","photos":2,"title":{"_content":"Album"},"description":{"_content":"desc"},"date_create":"1700000000","date_update":"1700000100"}]}}`, "", func(r domain.Result) bool {
			return len(r.Albums) == 1 && r.Albums[0].ID == "a1" && r.Albums[0].OwnerNSID == "person" && r.Albums[0].PrimaryPhotoID != nil
		}},
		{Galleries{}, `{"galleries":{"pages":1,"gallery":[{"id":"g1","owner":"owner","primary_photo_id":"13","count_photos":3,"title":{"_content":"Gallery"}}]}}`, "", func(r domain.Result) bool {
			return len(r.Galleries) == 1 && r.Galleries[0].OwnerNSID == "owner" && r.Galleries[0].PhotosCount == 3
		}},
		{Groups{}, `{"groups":{"pages":1,"group":[{"nsid":"grp","name":"Group","members":4,"pool_count":5,"description":"desc"}]}}`, `{"groups":{}}`, func(r domain.Result) bool {
			return len(r.Groups) == 1 && len(r.PersonGroups) == 1 && r.PersonGroups[0].PersonNSID == "person"
		}},
	}
	for _, tc := range cases {
		got, err := tc.facet.Handle(t.Context(), domain.Page{Item: domain.Item{Subject: "person"}, Number: 1, Payload: []byte(tc.payload)})
		if err != nil || !tc.check(got) {
			t.Errorf("%s mapping result=%+v err=%v", tc.facet.Name(), got, err)
		}
		emptyPayload := tc.emptyPayload
		if emptyPayload == "" {
			emptyPayload = `{}`
		}
		empty, err := tc.facet.Handle(t.Context(), domain.Page{Number: 1, Payload: []byte(emptyPayload)})
		if err != nil || empty.HasMore {
			t.Errorf("%s empty page=%+v err=%v", tc.facet.Name(), empty, err)
		}
		if _, err := tc.facet.Handle(t.Context(), domain.Page{Payload: []byte("{")}); err == nil {
			t.Errorf("%s accepted malformed JSON", tc.facet.Name())
		}
	}
}

func TestFavoritesFacetHandlesMissingOwnerNameWithoutPersonUpsert(t *testing.T) {
	payload := []byte(`{"photos":{"pages":1,"photo":[{"id":"101","owner":"deleted@N01","ownername":"","lastupdate":"1700000100"}]}}`)
	result, err := (Favorites{}).Handle(t.Context(), domain.Page{Number: 1, Payload: payload})
	if err != nil {
		t.Fatalf("handle favorite with missing ownername: %v", err)
	}
	if len(result.Photos) != 1 || len(result.People) != 1 || len(result.Discoveries) != 1 {
		t.Fatalf("missing ownername result = photos:%d people:%d discoveries:%d", len(result.Photos), len(result.People), len(result.Discoveries))
	}
	if result.Discoveries[0].NSID != "deleted@N01" {
		t.Fatalf("discovery NSID = %q, want owner NSID", result.Discoveries[0].NSID)
	}
	if result.People[0].Username != "deleted@N01" {
		t.Fatalf("fallback username = %q, want owner NSID", result.People[0].Username)
	}
}

func TestFacetHandlesMalformedPayloadAndInvalidPhoto(t *testing.T) {
	for _, facet := range []domain.Facet{Photos{}, Favorites{}} {
		if _, err := facet.Handle(t.Context(), domain.Page{Payload: []byte("{")}); err == nil {
			t.Errorf("%s accepted malformed JSON", facet.Name())
		}
		payload := []byte(`{"photos":{"pages":1,"photo":[{"id":"bad","owner":"owner","lastupdate":"1"}]}}`)
		if _, err := facet.Handle(t.Context(), domain.Page{Number: 1, Payload: payload}); err == nil {
			t.Errorf("%s accepted an invalid photo", facet.Name())
		}
	}
	if _, err := toCatalogPhoto(flickr.Photo{ID: "102", Owner: "owner@N01"}, []byte(`{}`)); err == nil {
		t.Fatal("photo without a usable timestamp was accepted")
	}
}

func TestFavoritesFacetProcesses500PhotoPages(t *testing.T) {
	for page := 1; page <= 2; page++ {
		result, err := (Favorites{}).Handle(t.Context(), domain.Page{Number: page, Payload: []byte(pagePayload(2, page, 500))})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Photos) != 500 || len(result.Discoveries) != 2 || result.HasMore != (page == 1) {
			t.Fatalf("favorites page %d = photos:%d discoveries:%d more:%v", page, len(result.Photos), len(result.Discoveries), result.HasMore)
		}
	}
}

func TestPhotosFacetProcesses1000PhotosAcross500ItemPages(t *testing.T) {
	for page := 1; page <= 2; page++ {
		result, err := (Photos{}).Handle(t.Context(), domain.Page{Number: page, Payload: []byte(pagePayload(2, page, 500))})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Photos) != 500 || result.HasMore != (page == 1) {
			t.Fatalf("photos page %d = photos:%d more:%v", page, len(result.Photos), result.HasMore)
		}
	}
}

// pagePayload generates Flickr-shaped pages without coupling tests to the API
// fixtures' deliberately small one-photo samples.
func pagePayload(pages, page, count int) string {
	items := make([]string, count)
	for i := range items {
		owner := fmt.Sprintf("owner-%d@N01", i%2)
		public, friend, family := 1, 0, 0
		switch i % 3 {
		case 1:
			public, friend = 0, 1
		case 2:
			public, family = 0, 1
		}
		items[i] = fmt.Sprintf(`{"id":"%d","owner":%q,"ownername":"%s","secret":"secret","server":"1","title":"title","ispublic":%d,"isfriend":%d,"isfamily":%d,"dateupload":"1700000000","lastupdate":"1700000100","tags":"one two","license":"0","media":"photo","description":{"_content":"desc"},"url_sq":"sq","url_t":"t","url_s":"s","url_q":"q","url_m":"m","url_n":"n","url_z":"z","url_c":"c","url_l":"l","url_o":"o"}`, 100+i, owner, owner, public, friend, family)
	}
	return fmt.Sprintf(`{"photos":{"page":%d,"pages":%d,"perpage":500,"photo":[%s]}}`, page, pages, strings.Join(items, ","))
}

func TestExtractSizesKeepsDimensionsWhenFlickrReturnsThem(t *testing.T) {
	raw := []byte(`{"url_sq":"https://live.staticflickr.com/1/a_s.jpg","width_sq":75,"height_sq":75,` +
		`"url_m":"https://live.staticflickr.com/1/a.jpg","width_m":"500","height_m":"333",` +
		`"url_l":"https://live.staticflickr.com/1/a_b.jpg"}`)
	got := extractSizes(raw)
	if len(got) != 3 {
		t.Fatalf("extractSizes() returned %d sizes, want 3: %#v", len(got), got)
	}
	want := map[string][2]int{"url_sq": {75, 75}, "url_m": {500, 333}, "url_l": {0, 0}}
	for _, size := range got {
		if size.Width != want[size.Source][0] || size.Height != want[size.Source][1] {
			t.Errorf("%s dimensions = %dx%d, want %v", size.Source, size.Width, size.Height, want[size.Source])
		}
	}
	encoded, err := json.Marshal(got[2])
	if err != nil || strings.Contains(string(encoded), "width") {
		t.Fatalf("a size without dimensions must not store width or height: %s %v", encoded, err)
	}
}

func TestExtractSizesIgnoresUnusableDimensions(t *testing.T) {
	raw := []byte(`{"url_m":"https://live.staticflickr.com/1/a.jpg","width_m":"wide","height_m":-4}`)
	got := extractSizes(raw)
	if len(got) != 1 || got[0].Width != 0 || got[0].Height != 0 {
		t.Fatalf("extractSizes() = %#v, want one size with no dimensions", got)
	}
}
