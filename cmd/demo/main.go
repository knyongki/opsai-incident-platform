// Command demo runs the MVP acceptance scenario against a running OpsAI API and
// worker: it seeds resolved incidents, submits a docking failure, waits for the
// analysis, reviews and resolves it, and shows that a similar incident retrieves it.
// It writes permanent data, so use it only against a disposable local database.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	baseURL := flag.String("base-url", "http://127.0.0.1:8080", "local API to run the demo against")
	timeout := flag.Duration("timeout", 3*time.Minute, "longest wait for one analysis")
	flag.Parse()
	if err := run(*baseURL, *timeout); err != nil {
		fmt.Fprintln(os.Stderr, "demo:", err)
		os.Exit(1)
	}
}

func run(rawURL string, timeout time.Duration) error {
	base, err := parseBaseURL(rawURL)
	if err != nil {
		return err
	}
	if err := validTimeout(timeout); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	d := Demo{BaseURL: base, Timeout: timeout, PollInterval: 500 * time.Millisecond, Out: os.Stdout,
		Client: &http.Client{Timeout: 15 * time.Second}}
	return d.Run(ctx)
}
