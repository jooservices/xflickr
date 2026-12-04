package roles

import (
	"context"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	catalogapp "github.com/jooservices/xflickr/internal/catalog/app"
	crawlpostgres "github.com/jooservices/xflickr/internal/crawl/adapters/postgres"
	"github.com/jooservices/xflickr/internal/platform/config"
	"github.com/jooservices/xflickr/internal/platform/outbox"
)

// EntityCleanupReport is the maintenance command's count of cancelled work.
type EntityCleanupReport = crawlpostgres.EntityCleanupReport

var cleanupEntityWorkPool = func(ctx context.Context, pool *pgxpool.Pool, batchSize int) (EntityCleanupReport, error) {
	return crawlpostgres.CleanupEntityWorkPool(ctx, pool, batchSize, publishUnavailableSizes)
}

func publishUnavailableSizes(ctx context.Context, tx pgx.Tx, photoID int64) error {
	return outbox.PublishContext(ctx, tx, catalogapp.SizesResolvedTopic, strconv.FormatInt(photoID, 10),
		catalogapp.SizesResolved{PhotoID: photoID, Status: "unavailable"})
}

// CleanupEntityWork runs the bounded, one-time queue cleanup without starting
// application workers or making Flickr requests.
func CleanupEntityWork(ctx context.Context, batchSize int) (EntityCleanupReport, error) {
	cfg, err := config.LoadDatabase()
	if err != nil {
		return EntityCleanupReport{}, err
	}
	pool, err := openRoleDatabase(ctx, cfg)
	if err != nil {
		return EntityCleanupReport{}, err
	}
	defer pool.Close()
	return cleanupEntityWorkPool(ctx, pool, batchSize)
}
