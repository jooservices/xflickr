package ollama

import (
	"net/http"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRequestLatencyIsRecordedPerEndpointAndOutcome(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(previous) })

	failEmbed := false
	server := testOllama(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/show":
			writeJSON(t, w, map[string]string{"modified_at": "v1"})
		case "/api/embed":
			if failEmbed {
				http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
				return
			}
			writeJSON(t, w, embedResponse{Embeddings: [][]float32{embedding(0.5)}})
		default:
			http.NotFound(w, r)
		}
	})
	client := newClient(t, server, time.Second, 1)

	if _, _, err := client.Embed(t.Context(), []string{"a cat"}); err != nil {
		t.Fatalf("Embed() error = %v", err)
	}
	failEmbed = true
	if _, _, err := client.Embed(t.Context(), []string{"a dog"}); err == nil {
		t.Fatal("Embed() succeeded against a failing provider")
	}

	got := latencyCounts(t, reader)
	want := map[string]uint64{"api/show/ok": 2, "api/embed/ok": 1, "api/embed/error": 1}
	if len(got) != len(want) {
		t.Fatalf("recorded series = %v, want %v", got, want)
	}
	for series, count := range want {
		if got[series] != count {
			t.Errorf("series %s count = %d, want %d (all: %v)", series, got[series], count, got)
		}
	}
}

func latencyCounts(t *testing.T, reader sdkmetric.Reader) map[string]uint64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &collected); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	counts := map[string]uint64{}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "xflickr.ai.request.duration" {
				continue
			}
			histogram, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("metric data type = %T, want a float64 histogram", m.Data)
			}
			if m.Unit != "s" {
				t.Errorf("unit = %q, want s", m.Unit)
			}
			for _, point := range histogram.DataPoints {
				endpoint, _ := point.Attributes.Value("endpoint")
				outcome, _ := point.Attributes.Value("outcome")
				counts[endpoint.AsString()+"/"+outcome.AsString()] += point.Count
			}
		}
	}
	return counts
}
