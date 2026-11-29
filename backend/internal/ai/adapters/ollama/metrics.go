package ollama

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	meterName         = "github.com/jooservices/xflickr/internal/ai/adapters/ollama"
	latencyMetricName = "xflickr.ai.request.duration"
)

// latencyMetric records how long each Ollama HTTP exchange takes. One
// instrument serves every operation of the adapter, so captioning and
// embedding report through the same series split by endpoint and outcome.
type latencyMetric struct {
	duration metric.Float64Histogram
}

func newLatencyMetric() (latencyMetric, error) {
	duration, err := otel.Meter(meterName).Float64Histogram(
		latencyMetricName,
		metric.WithUnit("s"),
		metric.WithDescription("Duration of one Ollama HTTP request, by endpoint and outcome."),
	)
	if err != nil {
		return latencyMetric{}, fmt.Errorf("create Ollama latency metric: %w", err)
	}
	return latencyMetric{duration: duration}, nil
}

func (m latencyMetric) observe(ctx context.Context, endpoint string, elapsed time.Duration, err error) {
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	m.duration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(
		attribute.String("endpoint", endpoint),
		attribute.String("outcome", outcome),
	))
}
