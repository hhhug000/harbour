// Package health runs HTTP servers and the probes Docker health checks use.
package health

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Addr is loopback only: the router's public port belongs to hosted apps, so
// health cannot share it.
const Addr = "127.0.0.1:8081"

// Handler answers 200 when check passes and 503 when it does not.
func Handler(check func(context.Context) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err := check(ctx); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
}

// Probe is the body of each binary's healthcheck command.
func Probe(url string) error {
	client := http.Client{Timeout: 4 * time.Second}
	res, err := client.Get(url)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: %s", res.Status)
	}
	return nil
}

// Serve runs the servers until ctx ends or one fails, then drains them all.
func Serve(ctx context.Context, servers ...*http.Server) error {
	failed := make(chan error, len(servers))
	for _, s := range servers {
		s.ReadHeaderTimeout = 10 * time.Second
		s.IdleTimeout = 2 * time.Minute
		go func() { failed <- s.ListenAndServe() }()
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-failed:
	}
	drain, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for _, s := range servers {
		if s.Shutdown(drain) != nil {
			s.Close() // long-lived streams are still open
		}
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
