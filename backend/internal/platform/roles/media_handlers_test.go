package roles

import (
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
	if !ok || fetch.Queue != "media" || fetch.MaxAttempts != mediaapp.FetchMaxAttempts {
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
