package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestWaitSignals(t *testing.T) {
	const socketEnv = "RUNQ_TEST_WAIT_SIGNAL_SOCKET"
	if sock := os.Getenv(socketEnv); sock != "" {
		rootCmd.SetArgs([]string{"--socket", sock, "wait", "tk-a", "--until", "step>=2", "--json"})
		if err := rootCmd.Execute(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			// A short directory name fits Darwin's Unix socket path limit.
			dir, err := os.MkdirTemp("", "rqwait")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			sock := filepath.Join(dir, "s")
			ln, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatal(err)
			}
			baseline := make(chan struct{})
			var reads atomic.Int32
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if reads.Add(1) == 1 {
					fmt.Fprint(w, `{"id":"tk-a","status":"running","current_step":1}`)
					w.(http.Flusher).Flush()
					close(baseline)
					return
				}
				fmt.Fprint(w, `{"id":"tk-a","status":"running","current_step":2}`)
			})}
			go srv.Serve(ln)
			defer srv.Close()

			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWaitSignals$")
			cmd.Env = append(os.Environ(), socketEnv+"="+sock)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-baseline:
			case err := <-done:
				t.Fatalf("wait exited before its first snapshot: %v, %s", err, stderr.String())
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			err = <-done
			if sig == syscall.SIGHUP {
				if err != nil {
					t.Fatalf("wait after hangup: %v, stderr %s", err, &stderr)
				}
				var res waitResult
				if err := json.NewDecoder(&stdout).Decode(&res); err != nil {
					t.Fatal(err)
				}
				if res.Outcome != "until" || len(res.Matched) != 1 || res.Matched[0] != "step>=2" {
					t.Fatalf("wait after hangup returned %+v", res)
				}
			} else if cmd.ProcessState.ExitCode() != 1 || !strings.Contains(stderr.String(), "wait interrupted") {
				t.Fatalf("wait after %s: %v, stdout %s, stderr %s", sig, err, &stdout, &stderr)
			}
		})
	}
}
