package app

import (
	"context"
	"testing"
	"time"

	catalog "github.com/jooservices/xflickr/internal/catalog/domain"
	"github.com/jooservices/xflickr/internal/crawl/domain"
	settings "github.com/jooservices/xflickr/internal/settings/domain"
)

type reconcilePhotoCatalog struct {
	CatalogWriter
	calls      []string
	person     string
	ids        []int64
	checkpoint time.Time
}

func (c *reconcilePhotoCatalog) UpsertPhotos(_ context.Context, _ []catalog.Photo) error {
	c.calls = append(c.calls, "upsert")
	return nil
}

func (c *reconcilePhotoCatalog) RefreshReconciledPhotos(_ context.Context, person string, ids []int64, at time.Time) error {
	c.calls = append(c.calls, "confirm")
	c.person, c.ids, c.checkpoint = person, ids, at
	return nil
}

func TestReconcilePhotoConfirmationRunsAfterUpsert(t *testing.T) {
	checkpoint := time.Now().UTC().Truncate(time.Second)
	writer := &reconcilePhotoCatalog{}
	item := domain.Item{Kind: "reconcile", Subject: "owner", Cursor: domain.Cursor{Method: "flickr.people.getPhotos", CheckpointAt: checkpoint.Unix()}}
	photos := []catalog.Photo{{ID: 9}, {ID: 3}}
	if err := (&Engine{}).write(t.Context(), Writers{Catalog: writer}, item, domain.Result{Photos: photos}, settings.Effective{}); err != nil {
		t.Fatal(err)
	}
	if len(writer.calls) != 2 || writer.calls[0] != "upsert" || writer.calls[1] != "confirm" {
		t.Fatalf("write order = %v", writer.calls)
	}
	if writer.person != "owner" || len(writer.ids) != 2 || writer.ids[0] != 9 || writer.ids[1] != 3 || !writer.checkpoint.Equal(checkpoint) {
		t.Fatalf("confirmation scope: person=%q ids=%v checkpoint=%s", writer.person, writer.ids, writer.checkpoint)
	}

	writer.calls = nil
	item.Kind = "photos"
	if err := (&Engine{}).write(t.Context(), Writers{Catalog: writer}, item, domain.Result{Photos: photos}, settings.Effective{}); err != nil {
		t.Fatal(err)
	}
	if len(writer.calls) != 1 || writer.calls[0] != "upsert" {
		t.Fatalf("ordinary crawl calls = %v", writer.calls)
	}
}
