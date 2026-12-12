// Package process runs external commands with a managed lifecycle: output is
// captured line by line as it is produced, and cancelling the context stops
// the command together with every child it spawned.
package process

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Stream identifies which output a line came from.
type Stream int

const (
	Stdout Stream = iota
	Stderr
)

// Line is one line of output, without its trailing newline.
type Line struct {
	Stream Stream
	Text   string
}

// Spec describes a command to run.
type Spec struct {
	Name string
	Args []string
	Dir  string
	// Env is the full environment. Nil means inherit the current one.
	Env []string
	// Stdin is what the command reads; nil means nothing to read.
	Stdin io.Reader
}

// Result reports how a command ended.
type Result struct {
	ExitCode int
	Duration time.Duration
}

// killGrace is how long a cancelled command gets to exit after the polite
// signal before it is killed outright.
const killGrace = 3 * time.Second

// maxLine bounds a single output line; longer lines arrive in pieces.
const maxLine = 64 * 1024

// Run executes spec and blocks until it exits. onLine, if not nil, receives
// each output line as it arrives; calls are serialised, so it needs no
// locking of its own, but it runs on a goroutine other than the caller's.
//
// A command that runs and exits non-zero is not an error: check
// Result.ExitCode. An error means it could not be started, or ctx was
// cancelled, in which case the whole process tree is stopped and the error
// is ctx.Err().
func Run(ctx context.Context, spec Spec, onLine func(Line)) (Result, error) {
	return run(ctx, spec, onLine, nil)
}

// run is Run; exact, if not nil, also receives standard output byte for
// byte, which lines cannot give back: they have lost whether the last
// one ended, and how each of them did.
func run(ctx context.Context, spec Spec, onLine func(Line), exact io.Writer) (Result, error) {
	cmd := exec.Command(spec.Name, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.Stdin = spec.Stdin
	setProcessGroup(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return Result{}, err
	}

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("process: start %s: %w", spec.Name, err)
	}

	// Stop the tree when ctx is cancelled; stop watching when it exits.
	exited := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			terminateTree(cmd)
			select {
			case <-exited:
			case <-time.After(killGrace):
				killTree(cmd)
			}
		case <-exited:
		}
	}()

	var emit sync.Mutex
	var readers sync.WaitGroup
	pump := func(r io.Reader, s Stream) {
		defer readers.Done()
		br := bufio.NewReaderSize(r, maxLine)
		for {
			// ReadSlice returns ErrBufferFull with a partial line when the
			// line exceeds the buffer; emitting the piece keeps the pipe
			// draining without losing data or growing memory.
			chunk, err := br.ReadSlice('\n')
			if s == Stdout && exact != nil {
				exact.Write(chunk)
			}
			if len(chunk) > 0 && onLine != nil {
				text := strings.TrimRight(string(chunk), "\r\n")
				emit.Lock()
				onLine(Line{Stream: s, Text: text})
				emit.Unlock()
			}
			if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
				return
			}
		}
	}
	readers.Add(2)
	go pump(stdout, Stdout)
	go pump(stderr, Stderr)

	// Pipes must be drained before Wait, which closes them.
	readers.Wait()
	waitErr := cmd.Wait()
	close(exited)

	res := Result{ExitCode: cmd.ProcessState.ExitCode(), Duration: time.Since(start)}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) {
		return res, waitErr
	}
	return res, nil
}

// Output runs spec and returns its standard output, exactly as written:
// a file's contents come back with their own line endings. Unlike Run, a non-zero
// exit is an error, and the error carries what the command wrote to stderr.
func Output(ctx context.Context, spec Spec) ([]byte, error) {
	var out bytes.Buffer
	var errText strings.Builder
	res, err := run(ctx, spec, func(l Line) {
		if l.Stream == Stderr {
			errText.WriteString(l.Text)
			errText.WriteByte('\n')
		}
	}, &out)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("process: %s exited with code %d: %s",
			spec.Name, res.ExitCode, strings.TrimSpace(errText.String()))
	}
	return out.Bytes(), nil
}
