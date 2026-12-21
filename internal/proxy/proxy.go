// Package proxy runs one engine for the lifetime of the CLI process.
package proxy

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"uci-exporter/internal/uci"
)

const shutdownGrace = time.Second

// Run owns the process's standard streams. Its caller must exit after Run
// returns, since a read from an idle client may still be blocked on stdin.
// A nil observer provides a forwarding-only baseline.
func Run(argv []string, observer *uci.Observer) (*os.ProcessState, error) {
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(signals)
	// An EPIPE writing to fd 1 must reach the supervisor before we exit.
	brokenPipe := make(chan os.Signal, 1)
	signal.Notify(brokenPipe, syscall.SIGPIPE)
	defer signal.Stop(brokenPipe)

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stderr = os.Stderr
	// Own the output pipe so Wait can reap the engine independently of
	// the final reads. Cmd.StdoutPipe would be closed by Wait.
	output, childOut, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer output.Close()
	cmd.Stdout = childOut
	input, err := cmd.StdinPipe()
	if err != nil {
		childOut.Close()
		return nil, err
	}
	err = cmd.Start()
	childOut.Close()
	if err != nil {
		return nil, err
	}

	var client, engine func([]byte)
	if observer != nil {
		client, engine = observer.Client, observer.Engine
	}
	inDone := make(chan error, 1)
	outDone := make(chan error, 1)
	waited := make(chan error, 1)
	go func() {
		err := forward(input, os.Stdin, client)
		input.Close()
		inDone <- err
	}()
	go func() {
		err := forward(os.Stdout, output, engine)
		os.Stdout.Close()
		outDone <- err
	}()
	go func() { waited <- cmd.Wait() }()

	// A client may close stdin and continue reading a long search. Only
	// escalate once it has also closed its reader, or on an explicit signal.
	var checkReader, force <-chan time.Time
	var relayErr error
	terminate := func(sig os.Signal) {
		_ = cmd.Process.Signal(sig)
		checkReader = nil
		if force == nil {
			force = time.After(shutdownGrace)
		}
	}
	for waited != nil || outDone != nil {
		select {
		case err := <-inDone:
			switch {
			case errors.Is(err, syscall.EPIPE), errors.Is(err, os.ErrClosed):
				// The engine closed stdin. It may still have output to send.
			case err != nil:
				relayErr = fmt.Errorf("forward stdin: %w", err)
				terminate(syscall.SIGTERM)
			case force == nil && waited != nil:
				checkReader = time.After(shutdownGrace)
			}
		case err := <-outDone:
			outDone = nil
			if err != nil {
				relayErr = fmt.Errorf("forward stdout: %w", err)
				terminate(syscall.SIGTERM)
			}
		case err := <-waited:
			waited = nil
			checkReader = nil
			var exit *exec.ExitError
			if err != nil && !errors.As(err, &exit) {
				return nil, err
			}
		case sig := <-signals:
			terminate(sig)
		case <-checkReader:
			if outDone == nil || readerGone() {
				terminate(syscall.SIGTERM)
			} else {
				checkReader = time.After(shutdownGrace)
			}
		case <-force:
			if waited == nil {
				return nil, errors.New("timed out draining engine stdout during shutdown")
			}
			_ = cmd.Process.Kill()
			force = time.After(shutdownGrace)
		}
	}
	if observer != nil {
		observer.End()
	}
	return cmd.ProcessState, relayErr
}

// Poll only after EOF. A write probe would corrupt the client's stream.
func readerGone() bool {
	fds := []unix.PollFd{{Fd: 1, Events: unix.POLLOUT}}
	_, err := unix.Poll(fds, 0)
	return err == nil && fds[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0
}

// forward copies bytes immediately, even in the middle of a line.
func forward(dst io.Writer, src io.Reader, observe func([]byte)) error {
	var buf [32 * 1024]byte
	for {
		n, readErr := src.Read(buf[:])
		// Observe once before writing, even if the write needs retries.
		// The peer can reply as soon as the delimiter reaches its pipe.
		if observe != nil && n > 0 {
			observe(buf[:n])
		}
		for pending := buf[:n]; len(pending) > 0; {
			written, err := dst.Write(pending)
			if err != nil {
				return err
			}
			if written == 0 {
				return io.ErrShortWrite
			}
			pending = pending[written:]
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
