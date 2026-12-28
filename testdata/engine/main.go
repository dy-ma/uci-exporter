// A scripted engine for pipe tests. Each mode selects one behavior so tests
// can synchronize on observed bytes instead of sleeping.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	switch os.Args[1] {
	case "echo":
		io.Copy(os.Stdout, os.Stdin)
	case "duplex":
		// Fill the return pipe before reading any requests.
		os.Stdout.Write(bytes.Repeat([]byte("!"), 1<<20))
		io.Copy(os.Stdout, os.Stdin)
	case "inspect":
		dir, _ := os.Getwd()
		json.NewEncoder(os.Stdout).Encode([]any{dir, os.Getenv("ENGINE_TEST"), os.Args[2:]})
		fmt.Fprintln(os.Stderr, "engine diagnostic")
	case "exit":
		code, _ := strconv.Atoi(os.Args[2])
		os.Stdout.Write(bytes.Repeat([]byte("x"), 256<<10))
		os.Exit(code)
	case "half-close":
		io.Copy(io.Discard, os.Stdin)
		time.Sleep(1500 * time.Millisecond) // Outlast the proxy's disconnect check.
		fmt.Println("bestmove e2e4")
	case "tail":
		fmt.Println("bestmove e2e4")
		fmt.Fprintln(os.Stderr, "sent")
		os.Exit(42)
	case "die-pipe":
		// Use a process with the native SIGPIPE disposition.
		if err := syscall.Exec("/bin/sh", []string{"sh", "-c", "kill -PIPE $$"}, os.Environ()); err != nil {
			panic(err)
		}
	case "signal":
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGINT, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGQUIT)
		fmt.Println("ready")
		fmt.Println((<-ch).(syscall.Signal).String())
	case "die":
		syscall.Kill(os.Getpid(), syscall.SIGTERM)
		time.Sleep(time.Minute)
	case "stubborn":
		signal.Ignore(syscall.SIGTERM)
		fmt.Println(os.Getpid())
		io.Copy(io.Discard, os.Stdin)
		time.Sleep(time.Minute)
	case "disconnect":
		fmt.Println(os.Getpid())
		bufio.NewReader(os.Stdin).ReadByte()
		fmt.Println("bestmove e2e4")
		time.Sleep(time.Minute)
	case "search":
		reply := []byte("bestmove e2e4\n")
		if len(os.Args) > 2 {
			var err error
			reply, err = os.ReadFile(os.Args[2])
			if err != nil {
				panic(err)
			}
		}
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			cmd, _, _ := strings.Cut(scanner.Text(), " ")
			switch cmd {
			case "position":
				continue
			case "go":
				os.Stdout.Write(reply)
			case "quit":
				return
			default:
				os.Exit(3)
			}
		}
	default:
		os.Exit(2)
	}
}
