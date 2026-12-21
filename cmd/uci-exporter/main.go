package main

import (
	"fmt"
	"os"
	"syscall"
	"time"

	"uci-exporter/internal/proxy"
	"uci-exporter/internal/uci"
)

func main() {
	args := os.Args[1:]
	if len(args) < 3 || args[0] != "proxy" || args[1] != "--" {
		fmt.Fprintln(os.Stderr, "usage: uci-exporter proxy -- <engine> [args...]")
		os.Exit(2)
	}
	// Phase 2 observes searches locally. Delivery comes in Phase 3.
	observer := uci.New(time.Now, func(uci.Summary) {})
	state, err := proxy.Run(args[2:], observer)
	if err != nil {
		fmt.Fprintln(os.Stderr, "uci-exporter:", err)
		os.Exit(1)
	}
	if status := state.Sys().(syscall.WaitStatus); status.Signaled() {
		sig := status.Signal()
		// Preserve signal termination for the common shutdown signals. Other
		// signals (e.g. SIGSEGV) can invoke the Go runtime's crash handler.
		switch sig {
		case syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGKILL:
			_ = syscall.Kill(os.Getpid(), sig)
			time.Sleep(100 * time.Millisecond) // Allow delivery before the fallback exit.
		}
		os.Exit(128 + int(sig))
	}
	os.Exit(state.ExitCode())
}
