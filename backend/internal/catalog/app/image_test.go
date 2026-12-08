package app

import "testing"

func TestWithImageBuildsALinkFromTheRecord(t *testing.T) {
	got := WithImage(Photo{ID: 54559449041, Server: "65535", Secret: "c79a139a09", Sizes: []Size{}})
	if len(got.Sizes) != 1 {
		t.Fatalf("sizes = %+v, want one generated size", got.Sizes)
	}
	want := "https://live.staticflickr.com/65535/54559449041_c79a139a09_z.jpg"
	if got.Sizes[0].URL != want || got.Sizes[0].Source != want || got.Sizes[0].Label != "Medium 640" {
		t.Fatalf("generated size = %+v, want link %s", got.Sizes[0], want)
	}
}

func TestWithImageKeepsStoredSizes(t *testing.T) {
	stored := []Size{{Label: "Square", Source: "url_sq", URL: "https://live.staticflickr.com/8503/1_x_s.jpg"}}
	got := WithImage(Photo{ID: 1, Server: "8503", Secret: "x", Sizes: stored})
	if len(got.Sizes) != 1 || got.Sizes[0].URL != stored[0].URL {
		t.Fatalf("stored sizes were changed: %+v", got.Sizes)
	}
}

func TestWithImageCannotBuildALinkWithoutTheRecordFields(t *testing.T) {
	for name, photo := range map[string]Photo{
		"no server": {ID: 1, Secret: "x"},
		"no secret": {ID: 1, Server: "8503"},
		"no id":     {Server: "8503", Secret: "x"},
	} {
		if got := WithImage(photo); len(got.Sizes) != 0 {
			t.Errorf("%s: sizes = %+v, want none", name, got.Sizes)
		}
	}
}

func TestWithImageDoesNotShareTheStoredSliceWhenItAddsALink(t *testing.T) {
	stored := make([]Size, 0, 4)
	_ = WithImage(Photo{ID: 1, Server: "8503", Secret: "x", Sizes: stored})
	if len(stored[:cap(stored)]) > 0 && stored[:1][0].URL != "" {
		t.Fatal("WithImage wrote into the caller's backing array")
	}
}
