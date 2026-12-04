package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/jooservices/xflickr/internal/platform/roles"
)

type entityCleanupRunner func(context.Context, int) (roles.EntityCleanupReport, error)

func runEntityCleanup(ctx context.Context, args []string, stdout, stderr io.Writer, run entityCleanupRunner) int {
	flags := flag.NewFlagSet("xflickr cleanup-entity-work", flag.ContinueOnError)
	flags.SetOutput(stderr)
	batchSize := flags.Int("batch-size", 500, "rows per transaction (1..500)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 || *batchSize < 1 || *batchSize > 500 {
		fmt.Fprintln(stderr, "cleanup-entity-work requires --batch-size 1..500; no positional arguments")
		return 2
	}
	report, err := run(ctx, *batchSize)
	if encodeErr := json.NewEncoder(stdout).Encode(report); encodeErr != nil {
		fmt.Fprintln(stderr, encodeErr)
		return 1
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
