package collector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"uci-exporter/internal/ipc"
)

// Serve owns both listeners and an isolated registry until cancellation
// or a listener failure. Only announce readiness after both binds succeed.
func Serve(ctx context.Context, path, address string, diagnostics io.Writer) error {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	receiver, err := ipc.Listen(path)
	if err != nil {
		listener.Close()
		return err
	}
	m := newMetrics()
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{}))
	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	fmt.Fprintf(diagnostics, "uci-exporter: listening on %s\n", listener.Addr())
	done := make(chan error, 2)
	go func() { done <- server.Serve(listener) }()
	go func() {
		warned := false
		done <- receiver.Receive(func(e ipc.Event) {
			if !m.record(e) && !warned {
				fmt.Fprintf(diagnostics, "uci-exporter: ignoring new engine/version pairs after %d identities\n", maxIdentities)
				warned = true
			}
		})
	}()

	var cause error
	remaining := 2
	select {
	case <-ctx.Done():
	case cause = <-done:
		remaining--
	}
	err = errors.Join(cause, receiver.Close(), server.Close())
	for range remaining {
		if end := <-done; !errors.Is(end, net.ErrClosed) && !errors.Is(end, http.ErrServerClosed) {
			err = errors.Join(err, end)
		}
	}
	return err
}
