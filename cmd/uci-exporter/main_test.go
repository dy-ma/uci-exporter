package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"uci-exporter/internal/proxy"
	"uci-exporter/internal/uci"
)

var engine, executable string

func TestMain(m *testing.M) {
	// Re-execute this test binary as the CLI, including race instrumentation.
	if len(os.Args) > 1 && (os.Args[1] == "proxy" || os.Args[1] == "serve") {
		main()
		return
	}
	if len(os.Args) > 3 && (os.Args[1] == "forward-only" || os.Args[1] == "capture") {
		var observer *uci.Observer
		var summaries []uci.Summary
		if os.Args[1] == "capture" {
			observer = uci.New(time.Now, func(s uci.Summary) { summaries = append(summaries, s) })
		}
		state, err := proxy.Run(os.Args[3:], observer)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if observer != nil {
			// The test sink writes only after the engine and both output
			// streams have drained. Production stdout stays protocol-only.
			json.NewEncoder(os.Stderr).Encode(summaries)
		}
		os.Exit(state.ExitCode())
	}
	dir, err := os.MkdirTemp("", "uci-exporter-test-*")
	if err != nil {
		panic(err)
	}
	engine = filepath.Join(dir, "engine with spaces")
	executable, err = os.Executable()
	if err != nil {
		panic(err)
	}
	build := exec.Command("go", "build", "-o", engine, "../../testdata/engine")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		os.RemoveAll(dir)
		panic(err)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestProcessSummary(t *testing.T) {
	const fixture = "../../testdata/search.uci"
	reply, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		engineArgs []string
		wantOutput string
		want       uci.Summary
	}{
		{"completed", []string{"search", fixture}, string(reply), uci.Summary{
			Depth:  uci.Value{Number: 3, Present: true},
			Nodes:  uci.Value{Number: 8318, Present: true},
			TimeMS: uci.Value{Number: 20, Present: true},
		}},
		{"aborted", []string{"echo"}, "go\n", uci.Summary{Aborted: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := command(t, true, tc.engineArgs...)
			cmd.Args[1] = "capture"
			cmd.Stdin = strings.NewReader("go\n")
			var capture bytes.Buffer
			cmd.Stderr = &capture
			out, err := cmd.Output()
			if err != nil || string(out) != tc.wantOutput {
				t.Fatalf("output %q, stderr %q: %v", out, capture.String(), err)
			}
			var got []uci.Summary
			if err := json.Unmarshal(capture.Bytes(), &got); err != nil || len(got) != 1 {
				t.Fatalf("expected one summary, got %q: %v", capture.String(), err)
			}
			got[0].Elapsed = 0 // Simulated-clock tests verify durations.
			if got[0] != tc.want {
				t.Fatalf("got %+v, want %+v", got[0], tc.want)
			}
		})
	}
}

func command(t testing.TB, proxied bool, args ...string) *exec.Cmd {
	t.Helper()
	timeout := 10 * time.Second
	if _, ok := t.(*testing.B); ok {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	t.Cleanup(func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Errorf("subprocess exceeded %s deadline", timeout)
		}
	})
	t.Cleanup(cancel)
	if !proxied {
		return exec.CommandContext(ctx, engine, args...)
	}
	return exec.CommandContext(ctx, executable, append([]string{"proxy", "--", engine}, args...)...)
}

func TestUsageAndStartupFailure(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"proxy"}, 2},
		{[]string{"proxy", "--"}, 2},
		{[]string{"proxy", "--", filepath.Join(t.TempDir(), "missing")}, 1},
	} {
		cmd := exec.Command(executable, tc.args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err == nil || cmd.ProcessState.ExitCode() != tc.code || stderr.Len() == 0 || len(out) != 0 {
			t.Fatalf("%v: %v, stdout %q, stderr %q", tc.args, err, out, stderr.String())
		}
	}
}

func TestExecutionContext(t *testing.T) {
	dir := t.TempDir()
	args := []string{"", "a b", "--", "$HOME", "*.bin", "option=value"}
	for _, proxied := range []bool{false, true} {
		cmd := command(t, proxied, append([]string{"inspect"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "ENGINE_TEST=one two")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		want, _ := json.Marshal([]any{dir, "one two", args})
		if err != nil || !bytes.Equal(bytes.TrimSpace(out), want) || stderr.String() != "engine diagnostic\n" {
			t.Fatalf("proxied=%v: %v, stdout %q, stderr %q", proxied, err, out, stderr.String())
		}
	}
}

func TestDuplex(t *testing.T) {
	input := append([]byte("unknown\tcommand\r\n\x00\xff"), bytes.Repeat([]byte("z"), 2<<20)...)
	want := append(bytes.Repeat([]byte("!"), 1<<20), input...)
	for _, proxied := range []bool{false, true} {
		cmd := command(t, proxied, "duplex")
		cmd.Stdin = bytes.NewReader(input)
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil || !bytes.Equal(out, want) {
			t.Fatalf("proxied=%v: received %d of %d bytes: %v", proxied, len(out), len(want), err)
		}
	}
}

type session struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out io.ReadCloser
}

func start(t testing.TB, proxied bool, args ...string) *session {
	t.Helper()
	return startCommand(t, command(t, proxied, args...))
}

func startCommand(t testing.TB, cmd *exec.Cmd) *session {
	t.Helper()
	s := &session{cmd: cmd}
	var err error
	s.in, err = s.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	s.out, err = s.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	s.cmd.Stderr = os.Stderr
	if err = s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s.cmd.ProcessState == nil {
			s.in.Close()
			s.out.Close()
			s.cmd.Process.Kill()
			s.cmd.Wait()
		}
	})
	return s
}

func TestPartialLineAndEOF(t *testing.T) {
	for _, proxied := range []bool{false, true} {
		s := start(t, proxied, "echo")
		for _, part := range []string{"po", "sition\r", "\ngo", "\nquit\n", "tail"} {
			if _, err := io.WriteString(s.in, part); err != nil {
				t.Fatal(err)
			}
			got := make([]byte, len(part))
			if _, err := io.ReadFull(s.out, got); err != nil || string(got) != part {
				t.Fatalf("proxied=%v: got %q, want %q: %v", proxied, got, part, err)
			}
		}
		s.in.Close()
		if extra, err := io.ReadAll(s.out); err != nil || len(extra) != 0 {
			t.Fatalf("after EOF: %q, %v", extra, err)
		}
		if err := s.cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExitWhileClientInputOpen(t *testing.T) {
	for _, proxied := range []bool{false, true} {
		s := start(t, proxied, "exit", "42")
		out, err := io.ReadAll(s.out)
		if err != nil || !bytes.Equal(out, bytes.Repeat([]byte("x"), 256<<10)) {
			t.Fatalf("received %d bytes: %v", len(out), err)
		}
		if err := s.cmd.Wait(); err == nil || s.cmd.ProcessState.ExitCode() != 42 {
			t.Fatalf("unexpected status %v", err)
		}
	}
}

func TestSearchContinuesAfterInputEOF(t *testing.T) {
	cmd := command(t, true, "half-close")
	cmd.Stdin = strings.NewReader("go\n")
	out, err := cmd.Output()
	if err != nil || string(out) != "bestmove e2e4\n" {
		t.Fatalf("final reply %q: %v", out, err)
	}
}

func TestSlowReaderAfterEngineExit(t *testing.T) {
	// Fill the client pipe before starting the proxy so the last write
	// must block even though the engine has finished.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	fd := int(w.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	padding := make([]byte, 4096)
	var filled int
	for {
		n, err := unix.Write(fd, padding)
		if errors.Is(err, unix.EAGAIN) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		filled += n
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		t.Fatal(err)
	}
	cmd := command(t, true, "tail")
	cmd.Stdout = w
	ack, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if line, err := bufio.NewReader(ack).ReadString('\n'); err != nil || line != "sent\n" {
		t.Errorf("waiting for final write: %q, %v", line, err)
	}
	time.Sleep(1500 * time.Millisecond)
	out, err := io.ReadAll(r)
	if err != nil || len(out) < filled || string(out[filled:]) != "bestmove e2e4\n" {
		t.Errorf("final reply lost, %d bytes after padding: %v", len(out)-filled, err)
	}
	if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != 42 {
		t.Fatalf("unexpected status %v", err)
	}
}

func TestForwardSignals(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			s := start(t, true, "signal")
			r := bufio.NewReader(s.out)
			if line, err := r.ReadString('\n'); err != nil || line != "ready\n" {
				t.Fatalf("startup %q: %v", line, err)
			}
			if err := s.cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if line, err := r.ReadString('\n'); err != nil || line != sig.String()+"\n" {
				t.Fatalf("signal %q: %v", line, err)
			}
			if err := s.cmd.Wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSignalExit(t *testing.T) {
	s := start(t, true, "die")
	if err := s.cmd.Wait(); err == nil || s.cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Fatalf("wanted SIGTERM, got %v", err)
	}
	s = start(t, true, "die-pipe")
	if err := s.cmd.Wait(); err == nil || s.cmd.ProcessState.ExitCode() != 128+int(syscall.SIGPIPE) {
		t.Fatalf("wanted SIGPIPE fallback exit, got %v", err)
	}
}

func TestDisconnect(t *testing.T) {
	for _, mode := range []string{"stubborn", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			s := start(t, true, mode)
			line, err := bufio.NewReader(s.out).ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(line))
			if err != nil || pid <= 1 {
				t.Fatalf("invalid pid %q", line)
			}
			if mode == "stubborn" {
				s.out.Close()
				s.in.Close()
			} else {
				s.out.Close()
				if _, err := fmt.Fprintln(s.in, "go"); err != nil {
					t.Fatal(err)
				}
			}
			err = s.cmd.Wait()
			if !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
				t.Fatal("engine survived disconnect")
			}
			if err == nil {
				t.Fatal("expected failure after disconnect")
			}
			if mode == "stubborn" && s.cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Fatalf("expected escalation to SIGKILL, got %v", err)
			}
		})
	}
}
