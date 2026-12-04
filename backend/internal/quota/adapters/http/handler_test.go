package http

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jooservices/xflickr/internal/platform/api/gen"
	"github.com/jooservices/xflickr/internal/quota/app"
	"github.com/jooservices/xflickr/internal/quota/domain"
)

type fakeStates struct {
	state    app.KeyState
	all      []app.KeyState
	err      error
	gotUser  int64
	gotKeyID int64
}

type fakeAdminStore struct {
	usable int64
	limits app.KeyLimits
	keyID  int64
	err    error
}

func (f *fakeAdminStore) UsableHourly(context.Context) (int64, error) { return f.usable, f.err }

func (f *fakeAdminStore) SetUsableHourly(_ context.Context, _ int64, value int64) error {
	f.usable = value
	return f.err
}

func (f *fakeAdminStore) SetKeyLimits(_ context.Context, _ int64, keyID int64, limits app.KeyLimits) error {
	f.keyID, f.limits = keyID, limits
	return f.err
}

func (f *fakeStates) ForOwner(_ context.Context, userID, keyID int64) (app.KeyState, error) {
	f.gotUser, f.gotKeyID = userID, keyID
	return f.state, f.err
}

func (f *fakeStates) All(context.Context) ([]app.KeyState, error) { return f.all, f.err }

func actor(id int64, ok bool) func(context.Context) (int64, bool) {
	return func(context.Context) (int64, bool) { return id, ok }
}

type fakeCallStats struct {
	stats  app.CallStats
	err    error
	window string
}

func (f *fakeCallStats) Stats(_ context.Context, window string) (app.CallStats, error) {
	f.window = window
	return f.stats, f.err
}

var reset = time.Date(2026, 10, 25, 13, 0, 0, 0, time.UTC)

func TestGetKeyQuotaMapsState(t *testing.T) {
	states := &fakeStates{state: app.KeyState{
		Key: app.KeyInfo{ID: 5}, Used: 7, Limit: 100, Reserve: 10, ResetAt: reset, State: domain.StateCooling,
		Lanes: app.LaneUsage{Interactive: 1, Person: 2, Photo: 4},
	}}
	response, err := QuotaHandler{States: states, ActorID: actor(9, true)}.GetKeyQuota(t.Context(), gen.GetKeyQuotaRequestObject{ID: 5})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := response.(gen.GetKeyQuota200JSONResponse)
	if !ok {
		t.Fatalf("response = %T", response)
	}
	if states.gotUser != 9 || states.gotKeyID != 5 {
		t.Fatalf("service called with user=%d key=%d", states.gotUser, states.gotKeyID)
	}
	if got.KeyID != 5 || got.Used != 7 || got.Limit != 100 || got.Reserve != 10 || got.State != gen.KeyQuotaStateCooling ||
		got.ResetAt == nil || !got.ResetAt.Equal(reset) || got.Lanes != (gen.LaneUsage{Interactive: 1, Person: 2, Photo: 4}) {
		t.Fatalf("body = %+v", got)
	}
}

func TestGetKeyQuotaOmitsResetWithoutWindow(t *testing.T) {
	response, err := QuotaHandler{States: &fakeStates{state: app.KeyState{State: domain.StateOK}}, ActorID: actor(1, true)}.GetKeyQuota(t.Context(), gen.GetKeyQuotaRequestObject{ID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := response.(gen.GetKeyQuota200JSONResponse); got.ResetAt != nil {
		t.Fatalf("reset_at = %v", got.ResetAt)
	}
}

func TestGetKeyQuotaErrors(t *testing.T) {
	request := gen.GetKeyQuotaRequestObject{ID: 1}
	if response, err := (QuotaHandler{States: &fakeStates{}}).GetKeyQuota(t.Context(), request); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.GetKeyQuota401JSONResponse); !ok {
		t.Fatalf("unauthenticated = %T", response)
	}
	if response, err := (QuotaHandler{States: &fakeStates{}, ActorID: actor(0, false)}).GetKeyQuota(t.Context(), request); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.GetKeyQuota401JSONResponse); !ok {
		t.Fatalf("no actor = %T", response)
	}
	notFound := QuotaHandler{States: &fakeStates{err: app.ErrKeyNotFound}, ActorID: actor(1, true)}
	if response, err := notFound.GetKeyQuota(t.Context(), request); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.GetKeyQuota404JSONResponse); !ok {
		t.Fatalf("not found = %T", response)
	}
	boom := errors.New("boom")
	if _, err := (QuotaHandler{States: &fakeStates{err: boom}, ActorID: actor(1, true)}).GetKeyQuota(t.Context(), request); !errors.Is(err, boom) {
		t.Fatalf("service error = %v", err)
	}
	if _, err := (QuotaHandler{ActorID: actor(1, true)}).GetKeyQuota(t.Context(), request); err == nil {
		t.Fatal("missing service accepted")
	}
}

func TestGetAdminQuotaMapsKeys(t *testing.T) {
	states := &fakeStates{all: []app.KeyState{
		{Key: app.KeyInfo{ID: 1, UserID: 4, Label: "main", ConfiguredHourlyLimit: 3600, PerSecondLimit: 4, Burst: 5}, Used: 3, Limit: 10, ResetAt: reset, State: domain.StateExhausted, Trend: domain.TrendFalling},
		{Key: app.KeyInfo{ID: 2, UserID: 5, Label: "idle"}, Limit: 10, State: domain.StateOK, Trend: domain.TrendSteady},
	}}
	response, err := QuotaHandler{States: states, Admin: app.AdminQuota{Store: &fakeAdminStore{usable: 3400}}, Node: "node-a", ActorID: actor(1, true)}.GetAdminQuota(t.Context(), gen.GetAdminQuotaRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	got := response.(gen.GetAdminQuota200JSONResponse)
	if len(got.Keys) != 2 || got.UsableHourlyQuota != 3400 {
		t.Fatalf("keys = %+v", got.Keys)
	}
	first := got.Keys[0]
	if first.KeyID != 1 || first.Label != "main" || first.Node != "node-a" || first.Used != 3 || first.Limit != 10 ||
		first.State != gen.AdminKeyQuotaStateExhausted || first.Trend != gen.Falling || first.UserID == nil || *first.UserID != 4 ||
		first.ResetAt == nil || !first.ResetAt.Equal(reset) || first.ConfiguredHourlyLimit != 3600 || first.PerSecondLimit != 4 || first.Burst != 5 {
		t.Fatalf("first = %+v", first)
	}
	if got.Keys[1].ResetAt != nil {
		t.Fatalf("idle key has reset_at %v", got.Keys[1].ResetAt)
	}
}

func TestGetAdminQuotaEmptyAndErrors(t *testing.T) {
	response, err := QuotaHandler{States: &fakeStates{}, Admin: app.AdminQuota{Store: &fakeAdminStore{usable: 3400}}, ActorID: actor(1, true)}.GetAdminQuota(t.Context(), gen.GetAdminQuotaRequestObject{})
	if err != nil || response.(gen.GetAdminQuota200JSONResponse).Keys == nil {
		t.Fatalf("empty = %+v %v", response, err)
	}
	if response, err := (QuotaHandler{States: &fakeStates{}}).GetAdminQuota(t.Context(), gen.GetAdminQuotaRequestObject{}); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.GetAdminQuota401JSONResponse); !ok {
		t.Fatalf("unauthenticated = %T", response)
	}
	boom := errors.New("boom")
	if _, err := (QuotaHandler{States: &fakeStates{err: boom}, ActorID: actor(1, true)}).GetAdminQuota(t.Context(), gen.GetAdminQuotaRequestObject{}); !errors.Is(err, boom) {
		t.Fatalf("service error = %v", err)
	}
	if _, err := (QuotaHandler{ActorID: actor(1, true)}).GetAdminQuota(t.Context(), gen.GetAdminQuotaRequestObject{}); err == nil {
		t.Fatal("missing service accepted")
	}
}

func TestAdminQuotaWritesValidateAndMapResponses(t *testing.T) {
	store := &fakeAdminStore{usable: 3400}
	h := QuotaHandler{Admin: app.AdminQuota{Store: store}, ActorID: actor(7, true)}
	if response, err := h.UpdateAdminUsableQuota(t.Context(), gen.UpdateAdminUsableQuotaRequestObject{Body: &gen.UpdateAdminUsableQuotaRequest{UsableHourlyQuota: 3200}}); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.UpdateAdminUsableQuota204Response); !ok || store.usable != 3200 {
		t.Fatalf("usable update = %T, stored %d", response, store.usable)
	}
	if response, err := h.UpdateAdminUsableQuota(t.Context(), gen.UpdateAdminUsableQuotaRequestObject{Body: &gen.UpdateAdminUsableQuotaRequest{UsableHourlyQuota: 3601}}); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.UpdateAdminUsableQuota400JSONResponse); !ok {
		t.Fatalf("invalid usable = %T", response)
	}
	request := gen.UpdateAdminKeyQuotaRequestObject{ID: 42, Body: &gen.UpdateAdminKeyQuotaRequest{PerHourLimit: 3000, PerSecondLimit: 3, Burst: 4}}
	if response, err := h.UpdateAdminKeyQuota(t.Context(), request); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.UpdateAdminKeyQuota204Response); !ok || store.keyID != 42 || store.limits != (app.KeyLimits{Hourly: 3000, PerSecond: 3, Burst: 4}) {
		t.Fatalf("key update = %T, key %d, limits %+v", response, store.keyID, store.limits)
	}
	store.err = app.ErrKeyNotFound
	if response, err := h.UpdateAdminKeyQuota(t.Context(), request); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.UpdateAdminKeyQuota404JSONResponse); !ok {
		t.Fatalf("missing key = %T", response)
	}
	unauthenticated := QuotaHandler{Admin: app.AdminQuota{Store: store}}
	if response, err := unauthenticated.UpdateAdminKeyQuota(t.Context(), request); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.UpdateAdminKeyQuota401JSONResponse); !ok {
		t.Fatalf("unauthenticated = %T", response)
	}
}

func TestAdminQuotaErrorResponses(t *testing.T) {
	boom := errors.New("database failed")
	h := QuotaHandler{Admin: app.AdminQuota{Store: &fakeAdminStore{err: boom}}, ActorID: actor(7, true)}
	if _, err := (QuotaHandler{States: &fakeStates{}, Admin: h.Admin, ActorID: h.ActorID}).GetAdminQuota(t.Context(), gen.GetAdminQuotaRequestObject{}); !errors.Is(err, boom) {
		t.Fatalf("admin quota read error = %v", err)
	}
	global := gen.UpdateAdminUsableQuotaRequestObject{Body: &gen.UpdateAdminUsableQuotaRequest{UsableHourlyQuota: 3200}}
	if _, err := h.UpdateAdminUsableQuota(t.Context(), global); !errors.Is(err, boom) {
		t.Fatalf("global write error = %v", err)
	}
	if response, err := h.UpdateAdminUsableQuota(t.Context(), gen.UpdateAdminUsableQuotaRequestObject{}); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.UpdateAdminUsableQuota400JSONResponse); !ok {
		t.Fatalf("missing global body = %T", response)
	}
	if response, err := (QuotaHandler{}).UpdateAdminUsableQuota(t.Context(), global); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.UpdateAdminUsableQuota401JSONResponse); !ok {
		t.Fatalf("unauthenticated global write = %T", response)
	}
	key := gen.UpdateAdminKeyQuotaRequestObject{ID: 42, Body: &gen.UpdateAdminKeyQuotaRequest{PerHourLimit: 3000, PerSecondLimit: 3, Burst: 4}}
	if _, err := h.UpdateAdminKeyQuota(t.Context(), key); !errors.Is(err, boom) {
		t.Fatalf("key write error = %v", err)
	}
	if response, err := h.UpdateAdminKeyQuota(t.Context(), gen.UpdateAdminKeyQuotaRequestObject{ID: 42}); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.UpdateAdminKeyQuota400JSONResponse); !ok {
		t.Fatalf("missing key body = %T", response)
	}
	if response, err := h.UpdateAdminKeyQuota(t.Context(), gen.UpdateAdminKeyQuotaRequestObject{ID: 42, Body: &gen.UpdateAdminKeyQuotaRequest{PerHourLimit: 3601, PerSecondLimit: 4, Burst: 5}}); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.UpdateAdminKeyQuota400JSONResponse); !ok {
		t.Fatalf("invalid key limits = %T", response)
	}
}

func TestGetAdminCallStatsMapsAggregates(t *testing.T) {
	hour := reset.Truncate(time.Hour)
	service := &fakeCallStats{stats: app.CallStats{
		Window:           "24h",
		CallsPerHour:     []app.CallOutcomeHour{{Hour: hour, Outcome: "failure", Calls: 4}},
		TopErrorCodes:    []app.CallErrorCode{{Code: 105, Calls: 3}},
		LatencyByMethod:  []app.CallMethodLatency{{Method: "flickr.photos.getSizes", P50MS: 12.5, P95MS: 98.75}},
		RetriesByFacet:   []app.CallFacetRetries{{Facet: "photo_sizes", Retries: 2}},
		FacetHours:       []app.CallFacetHour{{Hour: hour, Facet: "photo_sizes", Calls: 8, Failures: 4, NotFoundCalls: 2}},
		CompletedPerHour: []app.CallCompletedHour{{Hour: hour, Photos: 9, People: 5}},
	}}
	request := gen.GetAdminCallStatsRequestObject{Params: gen.GetAdminCallStatsParams{Window: "24h"}}
	response, err := (QuotaHandler{CallStats: service, ActorID: actor(1, true)}).GetAdminCallStats(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := response.(gen.GetAdminCallStats200JSONResponse)
	if !ok {
		t.Fatalf("response = %T", response)
	}
	if service.window != "24h" || got.Window != "24h" || len(got.CallsPerHour) != 1 || got.CallsPerHour[0].Outcome != "failure" || got.CallsPerHour[0].Calls != 4 ||
		len(got.TopErrorCodes) != 1 || got.TopErrorCodes[0] != (gen.CallErrorCode{Code: 105, Calls: 3}) ||
		len(got.LatencyByMethod) != 1 || got.LatencyByMethod[0].P50Ms != 12.5 || got.LatencyByMethod[0].P95Ms != 98.75 ||
		len(got.RetriesByFacet) != 1 || got.RetriesByFacet[0] != (gen.CallFacetRetries{Facet: "photo_sizes", Retries: 2}) ||
		len(got.FacetHours) != 1 || got.FacetHours[0].Calls != 8 || got.FacetHours[0].NotFoundShare != 0.25 ||
		len(got.CompletedPerHour) != 1 || got.CompletedPerHour[0].Photos != 9 || got.CompletedPerHour[0].People != 5 {
		t.Fatalf("stats = %+v", got)
	}
}

func TestGetAdminCallStatsRequiresAdminAndValidWindow(t *testing.T) {
	request := gen.GetAdminCallStatsRequestObject{Params: gen.GetAdminCallStatsParams{Window: "1h"}}
	if response, err := (QuotaHandler{CallStats: &fakeCallStats{}}).GetAdminCallStats(t.Context(), request); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.GetAdminCallStats401JSONResponse); !ok {
		t.Fatalf("unauthenticated = %T", response)
	}
	request.Params.Window = "7d"
	if response, err := (QuotaHandler{CallStats: &fakeCallStats{}, ActorID: actor(1, true)}).GetAdminCallStats(t.Context(), request); err != nil {
		t.Fatal(err)
	} else if _, ok := response.(gen.GetAdminCallStats400JSONResponse); !ok {
		t.Fatalf("invalid window = %T", response)
	}
	request.Params.Window = "1h"
	if _, err := (QuotaHandler{ActorID: actor(1, true)}).GetAdminCallStats(t.Context(), request); err == nil {
		t.Fatal("missing call stats service accepted")
	}
	boom := errors.New("call stats unavailable")
	if _, err := (QuotaHandler{CallStats: &fakeCallStats{err: boom}, ActorID: actor(1, true)}).GetAdminCallStats(t.Context(), request); !errors.Is(err, boom) {
		t.Fatalf("call stats error = %v", err)
	}
}
