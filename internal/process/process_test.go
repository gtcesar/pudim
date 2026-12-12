//go:build unix

package process

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func sh(script string) Spec { return Spec{Name: "sh", Args: []string{"-c", script}} }

func TestRunCapturesBothStreams(t *testing.T) {
	var out, errs []string
	res, err := Run(context.Background(), sh("echo one; echo two >&2; echo three"), func(l Line) {
		if l.Stream == Stdout {
			out = append(out, l.Text)
		} else {
			errs = append(errs, l.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", res.ExitCode)
	}
	if got := strings.Join(out, ","); got != "one,three" {
		t.Errorf("stdout = %q, want one,three", got)
	}
	if got := strings.Join(errs, ","); got != "two" {
		t.Errorf("stderr = %q, want two", got)
	}
}

func TestRunNonZeroExitIsNotAnError(t *testing.T) {
	res, err := Run(context.Background(), sh("exit 7"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 7 {
		t.Errorf("ExitCode = %d, want 7", res.ExitCode)
	}
}

func TestRunStartFailure(t *testing.T) {
	_, err := Run(context.Background(), Spec{Name: "pudim-no-such-binary"}, nil)
	if err == nil {
		t.Fatal("want an error for a missing executable")
	}
}

func TestRunUsesDirAndEnv(t *testing.T) {
	dir := t.TempDir()
	out, err := Output(context.Background(), Spec{
		Name: "sh", Args: []string{"-c", "pwd -P; echo $PUDIM_TEST"},
		Dir: dir, Env: []string{"PUDIM_TEST=yes", "PATH=/usr/bin:/bin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], strings.TrimPrefix(dir, "/private")) || lines[1] != "yes" {
		t.Errorf("output = %q", lines)
	}
}

func TestOutputReportsStderrOnFailure(t *testing.T) {
	_, err := Output(context.Background(), sh("echo broken >&2; exit 3"))
	if err == nil || !strings.Contains(err.Error(), "broken") || !strings.Contains(err.Error(), "code 3") {
		t.Fatalf("err = %v, want exit code and stderr text", err)
	}
}

func TestRunSurvivesOverlongLine(t *testing.T) {
	// One line longer than maxLine must not stall the child or lose the
	// lines after it.
	var last string
	res, err := Run(context.Background(), sh("head -c 3000000 /dev/zero | tr '\\0' x; echo; echo end"), func(l Line) {
		last = l.Text
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || last != "end" {
		t.Errorf("ExitCode = %d, last line = %.20q; want 0 and end", res.ExitCode, last)
	}
}

// TestCancelKillsWholeTree is the reason this package exists: cancelling must
// stop grandchildren too, not just the process we started.
func TestCancelKillsWholeTree(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pidc := make(chan int, 1)
	done := make(chan error, 1)
	go func() {
		// The shell starts a background sleep (the grandchild), prints its
		// pid and waits on it.
		_, err := Run(ctx, sh("sleep 300 & echo $!; wait"), func(l Line) {
			if pid, err := strconv.Atoi(l.Text); err == nil {
				pidc <- pid
			}
		})
		done <- err
	}()

	var grandchild int
	select {
	case grandchild = <-pidc:
	case <-time.After(10 * time.Second):
		t.Fatal("child never reported the grandchild pid")
	}

	began := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(killGrace + 5*time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if d := time.Since(began); d > killGrace {
		t.Errorf("cancel took %s; SIGTERM should have been enough", d)
	}

	// Signal 0 probes for existence. Allow a moment for the kernel to reap.
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(grandchild, 0) == nil {
		if time.Now().After(deadline) {
			syscall.Kill(grandchild, syscall.SIGKILL)
			t.Fatalf("grandchild %d survived cancellation", grandchild)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestOutputIsExactlyWhatWasWritten(t *testing.T) {
	long := strings.Repeat("x", maxLine+100)
	for name, want := range map[string]string{
		"no final newline": "one\ntwo",
		"final newline":    "one\ntwo\n",
		"windows endings":  "one\r\ntwo\r\n",
		"blank lines":      "\n\none\n\n",
		"nothing":          "",
		"a very long line": long + "\nafter\n",
	} {
		file := filepath.Join(t.TempDir(), "f")
		if err := os.WriteFile(file, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := Output(context.Background(), Spec{Name: "cat", Args: []string{file}})
		if err != nil || string(got) != want {
			t.Errorf("%s: got %d bytes %.40q, want %d bytes %.40q (%v)", name, len(got), got, len(want), want, err)
		}
	}
}
