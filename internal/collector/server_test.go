package collector

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServeLifecycle(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "uci-serve-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "events")
	httpListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer httpListener.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var log strings.Builder
	if err := Serve(ctx, path, httpListener.Addr().String(), &log); err == nil || log.Len() != 0 {
		t.Fatal("announced unavailable HTTP listener")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left socket on failed HTTP bind")
	}
	if err := os.WriteFile(path, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Serve(ctx, path, "127.0.0.1:0", &log); err == nil || log.Len() != 0 {
		t.Fatal("announced occupied socket")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// Cancellation may beat both goroutines to their first blocking call.
	for range 3 {
		if err := Serve(ctx, path, "127.0.0.1:0", io.Discard); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("left socket on cancellation")
		}
	}
}
