package roles

import (
	"context"
	"errors"
	"testing"
	"time"

	mediaapp "github.com/jooservices/xflickr/internal/media/app"
	"github.com/jooservices/xflickr/internal/platform/queue"
)

type recordingRegistry struct {
	handlers map[string]queue.Handler
	options  map[string]queue.Options
	failOn   string
}

func (r *recordingRegistry) RegisterWithOptions(kind string, handler queue.Handler, options queue.Options) error {
	if kind == r.failOn {
		return errors.New("register " + kind)
	}
	if r.handlers == nil {
		r.handlers, r.options = map[string]queue.Handler{}, map[string]queue.Options{}
	}
	r.handlers[kind], r.options[kind] = handler, options
	return nil
}

func TestRegisterMediaHandlersCoversFetchAndPack(t *testing.T) {
	registry := &recordingRegistry{}
	if err := registerMediaHandlers(registry, mediaapp.Packer{}, mediaapp.ItemFetcher{}); err != nil {
		t.Fatalf("registerMediaHandlers() error = %v", err)
	}
	fetch, ok := registry.options["media.fetch"]
	if !ok || fetch.Queue != "media" || fetch.MaxAttempts != mediaapp.FetchMaxAttempts || fetch.LeaseTimeout != 30*time.Minute {
		t.Fatalf("media.fetch options = %+v (registered %t)", fetch, ok)
	}
	pack, ok := registry.options["media.pack"]
	if !ok || pack.Queue != "media" || pack.MaxAttempts != 3 || pack.LeaseTimeout != 2*time.Hour {
		t.Fatalf("media.pack options = %+v (registered %t)", pack, ok)
	}
	for _, kind := range []string{"media.fetch", "media.pack"} {
		if err := registry.handlers[kind](t.Context(), queue.Job{Kind: kind, Args: []byte(`{}`)}); err == nil {
			t.Errorf("%s accepted an empty payload", kind)
		}
	}
}

func TestRegisterMediaHandlersReportsRegistrationFailures(t *testing.T) {
	for _, kind := range []string{"media.fetch", "media.pack"} {
		if err := registerMediaHandlers(&recordingRegistry{failOn: kind}, mediaapp.Packer{}, mediaapp.ItemFetcher{}); err == nil {
			t.Errorf("registration failure of %s was swallowed", kind)
		}
	}
}

type failingSource struct{ err error }

func (s failingSource) OriginalURL(context.Context, int64, int64) (string, error) { return "", s.err }

func TestRegisteredMediaHandlersRunTheirJobs(t *testing.T) {
	boom := errors.New("lookup failed")
	registry := &recordingRegistry{}
	if err := registerMediaHandlers(registry, mediaapp.Packer{}, mediaapp.ItemFetcher{Source: failingSource{err: boom}}); err != nil {
		t.Fatal(err)
	}
	if err := registry.handlers["media.fetch"](t.Context(), queue.Job{Kind: "media.fetch", Args: []byte(`{"download_id":7,"photo_id":42}`)}); !errors.Is(err, boom) {
		t.Errorf("media.fetch error = %v, want the fetcher's error so the queue retries", err)
	}
	if err := registry.handlers["media.pack"](t.Context(), queue.Job{Kind: "media.pack", Args: []byte(`{"download_id":7}`)}); err == nil {
		t.Error("media.pack ran with an unconfigured packer")
	}
}
