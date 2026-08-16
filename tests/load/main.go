// Command load runs one of two timeboxed scenarios against a live stack —
// not part of `go test`, since these measure real wall-clock behavior under
// concurrency rather than asserting pass/fail in isolation. Usage:
//
//	go run ./tests/load ingest-ratelimit
//	go run ./tests/load dispatch-concurrency
//
// Both need a running api (and, for dispatch-concurrency, worker) — see the
// README's "Load testing" section for the exact setup each expects.
package main

import (
	"context"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: load [ingest-ratelimit|dispatch-concurrency]")
		os.Exit(2)
	}

	ctx := context.Background()
	var err error
	switch os.Args[1] {
	case "ingest-ratelimit":
		err = runIngestRateLimitScenario(ctx)
	case "dispatch-concurrency":
		err = runDispatchConcurrencyScenario(ctx)
	default:
		fmt.Fprintf(os.Stderr, "unknown scenario %q\n", os.Args[1])
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
