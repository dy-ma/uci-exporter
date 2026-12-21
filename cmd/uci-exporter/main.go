package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"uci-exporter/internal/collector"
	"uci-exporter/internal/ipc"
	"uci-exporter/internal/proxy"
	"uci-exporter/internal/uci"
)

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "serve" {
		serve(args[1:])
		return
	}
	if len(args) == 0 || args[0] != "proxy" {
		fmt.Fprintln(os.Stderr, "usage: uci-exporter {proxy|serve} [flags]")
		os.Exit(2)
	}
	proxyCommand(args[1:])
}

func serve(args []string) {
	flags := flag.NewFlagSet("serve", flag.ExitOnError)
	socket := flags.String("socket", "", "Unix datagram socket path (required)")
	listen := flags.String("listen", "127.0.0.1:9090", "HTTP listen address")
	flags.Parse(args)
	if *socket == "" || *listen == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: uci-exporter serve --socket=<path> [--listen=<host:port>]")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if err := collector.Serve(ctx, *socket, *listen, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "uci-exporter:", err)
		os.Exit(1)
	}
}

func proxyCommand(args []string) {
	flags := flag.NewFlagSet("proxy", flag.ContinueOnError)
	socket := flags.String("socket", "", "Unix datagram destination (omit to disable delivery)")
	engine := flags.String("engine", "unknown", "engine label")
	version := flags.String("version", "unknown", "engine version label")
	flags.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: uci-exporter proxy [flags] -- <engine> [args...]")
		flags.PrintDefaults()
	}
	sep := slices.Index(args, "--")
	if sep < 0 || sep+1 == len(args) {
		flags.Usage()
		os.Exit(2)
	}
	if err := flags.Parse(args[:sep]); err != nil {
		os.Exit(2)
	}
	if flags.NArg() != 0 {
		flags.Usage()
		os.Exit(2)
	}

	emit := func(uci.Summary) {}
	if flags.NFlag() > 0 {
		// The process owns the sender. Exit never waits for a final flush.
		sender, err := ipc.Start(context.Background(), *socket, *engine, *version)
		if err != nil {
			fmt.Fprintln(os.Stderr, "uci-exporter:", err)
			os.Exit(2)
		}
		emit = sender.Offer
	}
	state, err := proxy.Run(args[sep+1:], uci.New(time.Now, emit))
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
