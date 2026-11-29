package roles

import (
	"context"
	"time"

	mediaapp "github.com/jooservices/xflickr/internal/media/app"
	"github.com/jooservices/xflickr/internal/platform/queue"
)

// fetchLeaseTimeout bounds one media.fetch attempt. River cancels the job after
// this time, so it must cover the slowest original the CDN delivers.
const fetchLeaseTimeout = 30 * time.Minute

// handlerRegistry is the part of the queue adapter that registers job handlers.
type handlerRegistry interface {
	RegisterWithOptions(kind string, handler queue.Handler, options queue.Options) error
}

// registerMediaHandlers connects the two jobs of a download to the media queue:
// media.fetch downloads one photo, media.pack zips the settled download.
func registerMediaHandlers(registry handlerRegistry, packer mediaapp.Packer, fetcher mediaapp.ItemFetcher) error {
	if err := registry.RegisterWithOptions("media.fetch", func(ctx context.Context, job queue.Job) error {
		args, err := mediaapp.ParseFetchJob(job.Args)
		if err != nil {
			return err
		}
		return fetcher.Run(ctx, args, job.Attempt >= mediaapp.FetchMaxAttempts)
	}, queue.Options{Queue: "media", MaxAttempts: mediaapp.FetchMaxAttempts, LeaseTimeout: fetchLeaseTimeout}); err != nil {
		return err
	}
	return registry.RegisterWithOptions("media.pack", func(ctx context.Context, job queue.Job) error {
		args, err := mediaapp.ParsePackJob(job.Args)
		if err != nil {
			return err
		}
		return packer.Pack(ctx, args.DownloadID)
	}, queue.Options{Queue: "media", MaxAttempts: 3, LeaseTimeout: 2 * time.Hour})
}
