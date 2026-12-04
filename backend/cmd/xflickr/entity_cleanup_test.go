package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jooservices/xflickr/internal/platform/roles"
)

func TestRunEntityCleanupReportsCountsAndValidatesBatchSize(t *testing.T) {
	var stdout, stderr bytes.Buffer
	called := 0
	run := func(_ context.Context, size int) (roles.EntityCleanupReport, error) {
		called++
		if size != 3 {
			t.Fatalf("batch size = %d", size)
		}
		return roles.EntityCleanupReport{WorkItems: 2, RiverJobs: 3, PhotoJobs: 1, Batches: 2}, nil
	}
	if code := runEntityCleanup(t.Context(), []string{"--batch-size", "3"}, &stdout, &stderr, run); code != 0 || called != 1 || !strings.Contains(stdout.String(), `"work_items_cancelled":2`) {
		t.Fatalf("run = %d, calls=%d, stdout=%q, stderr=%q", code, called, stdout.String(), stderr.String())
	}
	for _, args := range [][]string{{"--batch-size", "0"}, {"--batch-size", "501"}, {"extra"}} {
		stdout.Reset()
		stderr.Reset()
		if code := runEntityCleanup(t.Context(), args, &stdout, &stderr, run); code != 2 || called != 1 {
			t.Fatalf("invalid %v = %d, calls=%d", args, code, called)
		}
	}
	if code := runEntityCleanup(t.Context(), []string{"--unknown"}, &stdout, &stderr, run); code != 2 || called != 1 {
		t.Fatalf("unknown flag = %d, calls=%d", code, called)
	}
}

func TestRunEntityCleanupReportsPartialCountsOnError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	want := errors.New("database unavailable")
	run := func(context.Context, int) (roles.EntityCleanupReport, error) {
		return roles.EntityCleanupReport{WorkItems: 2}, want
	}
	if code := runEntityCleanup(t.Context(), nil, &stdout, &stderr, run); code != 1 || !strings.Contains(stdout.String(), `"work_items_cancelled":2`) || !strings.Contains(stderr.String(), want.Error()) {
		t.Fatalf("partial result = %d, stdout=%q, stderr=%q", code, stdout.String(), stderr.String())
	}
}

type cleanupFailWriter struct{}

func (cleanupFailWriter) Write([]byte) (int, error) { return 0, errors.New("output unavailable") }

func TestRunEntityCleanupReportsOutputFailure(t *testing.T) {
	var stderr bytes.Buffer
	run := func(context.Context, int) (roles.EntityCleanupReport, error) {
		return roles.EntityCleanupReport{}, nil
	}
	if code := runEntityCleanup(t.Context(), nil, cleanupFailWriter{}, &stderr, run); code != 1 || !strings.Contains(stderr.String(), "output unavailable") {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
}

func TestRunEntityCleanupReportsRunnerAndOutputFailures(t *testing.T) {
	var stderr bytes.Buffer
	run := func(context.Context, int) (roles.EntityCleanupReport, error) {
		return roles.EntityCleanupReport{WorkItems: 2}, errors.New("cleanup unavailable")
	}
	if code := runEntityCleanup(t.Context(), nil, cleanupFailWriter{}, &stderr, run); code != 1 || !strings.Contains(stderr.String(), "output unavailable") || !strings.Contains(stderr.String(), "cleanup unavailable") {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
}
