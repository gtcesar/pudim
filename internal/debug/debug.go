// Package debug runs a Go program under Delve and drives it: breakpoints,
// stepping, the call stack and variables. It speaks the Debug Adapter
// Protocol to "dlv dap" and knows nothing about any user interface.
//
// dlv is a long-lived protocol server, like gopls, so this package owns
// its process instead of going through internal/process; Stop ends dlv,
// the program and anything they started.
package debug

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/gtcesar/pudim/internal/runner"
	"github.com/gtcesar/pudim/internal/toolchain"
)

// ErrNoDelve means dlv is not installed.
var ErrNoDelve = errors.New("debug: dlv is not installed (pudim tools install dlv)")

// BuildError means the program did not compile; Output is what the
// compiler said.
type BuildError struct{ Output string }

func (e *BuildError) Error() string { return "debug: build failed:\n" + e.Output }

// EventKind says what happened in the debugged program.
type EventKind int

const (
	// Stopped: the program is paused; Reason says why ("breakpoint",
	// "step", "pause", "exception", ...). Stack and variables can be read.
	Stopped EventKind = iota
	// Continued: the program is running again.
	Continued
	// Output: the program (or dlv) printed Text.
	Output
	// Exited: the program ended with ExitCode.
	Exited
	// Terminated: the session is over; no more events follow.
	Terminated
)

// Event is one thing the session reports. Events are delivered in order
// on a goroutine of the session, never concurrently.
type Event struct {
	Kind     EventKind
	Reason   string // Stopped
	Text     string // Output; for Stopped, a description such as a panic's message
	Stderr   bool   // Output
	ExitCode int    // Exited
}

// Breakpoint is the debugger's answer about one requested line.
type Breakpoint struct {
	Line int `json:"line"`
	// Verified is false when no code is at that line; Message says why.
	Verified bool   `json:"verified"`
	Message  string `json:"message,omitempty"`
}

// Spot is a line to stop at. With a Condition, a Go expression in the
// words of the line's own scope ("i == 10", "err != nil"), the program
// stops there only when it is true.
type Spot struct {
	Line      int    `json:"line"`
	Condition string `json:"condition,omitempty"`
}

// Goroutine is one of the program's goroutines while it is stopped.
type Goroutine struct {
	ID int `json:"id"`
	// Name is Delve's line for it: where it is and what it waits for.
	Name string `json:"name"`
	// Current is the one whose stack Stack answers with.
	Current bool `json:"current,omitempty"`
}

// Frame is one level of the call stack, innermost first.
type Frame struct {
	ID       int    `json:"id"`
	Function string `json:"function"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// Variable is a value in a frame. Ref is not zero when it has parts
// (fields, elements) that Children can list.
type Variable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Type  string `json:"type,omitempty"`
	Ref   int    `json:"ref,omitempty"`
}

// Session is one program running under the debugger.
type Session struct {
	cmd     *exec.Cmd
	conn    net.Conn
	onEvent func(Event)
	tmp     string

	writeMu sync.Mutex
	mu      sync.Mutex
	seq     int
	pending map[int]chan message
	thread  int
	// loaded is set once the program is built and loaded; building holds
	// what the build printed before that.
	loaded   bool
	building strings.Builder
	done     chan struct{}
	stop     sync.Once

	events chan Event
}

type message struct {
	Seq        int             `json:"seq"`
	Type       string          `json:"type"`
	Command    string          `json:"command,omitempty"`
	Event      string          `json:"event,omitempty"`
	RequestSeq int             `json:"request_seq,omitempty"`
	Success    bool            `json:"success,omitempty"`
	Message    string          `json:"message,omitempty"`
	Arguments  any             `json:"arguments,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
}

// Start builds cfg's package for debugging and loads it, stopped before
// its first instruction. Set breakpoints, then call Run. A build failure
// is returned as an error carrying the compiler's output.
func Start(ctx context.Context, cfg runner.Config, onEvent func(Event)) (*Session, error) {
	return start(ctx, cfg, "debug", onEvent)
}

// StartTest does the same for the tests of cfg's package: the test
// binary is what runs, and cfg.Args are its flags ("-test.run",
// "^TestName$"), which is how one test is chosen.
func StartTest(ctx context.Context, cfg runner.Config, onEvent func(Event)) (*Session, error) {
	return start(ctx, cfg, "test", onEvent)
}

func start(ctx context.Context, cfg runner.Config, mode string, onEvent func(Event)) (*Session, error) {
	dlv, err := toolchain.Find(ctx, "dlv")
	if err != nil {
		return nil, ErrNoDelve
	}
	dir, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return nil, err
	}
	// The debug binary goes in a private temporary folder: dlv would
	// otherwise write it in the project.
	tmp, err := os.MkdirTemp("", product.Command+"-debug-")
	if err != nil {
		return nil, err
	}
	s := &Session{onEvent: onEvent, tmp: tmp, pending: map[int]chan message{},
		done: make(chan struct{}), events: make(chan Event, 256)}

	s.cmd = exec.Command(dlv, "dap", "--listen=127.0.0.1:0")
	s.cmd.Dir = dir
	ownGroup(s.cmd)
	out, err := s.cmd.StdoutPipe()
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	s.cmd.Stderr = s.cmd.Stdout
	if err := s.cmd.Start(); err != nil {
		os.RemoveAll(tmp)
		return nil, fmt.Errorf("debug: starting dlv: %w", err)
	}
	fail := func(err error) (*Session, error) {
		s.Stop()
		return nil, err
	}

	// dlv either says where it listens or ends, with the reason as the
	// last thing it wrote: a port it could not open, a version of Go it
	// does not know.
	addr, died := make(chan string, 1), make(chan string, 1)
	go func() {
		var said []string
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			if _, a, ok := strings.Cut(sc.Text(), "listening at: "); ok {
				addr <- strings.TrimSpace(a)
				io.Copy(io.Discard, out) // keep dlv from blocking on a full pipe
				return
			}
			if said = append(said, sc.Text()); len(said) > 20 {
				said = said[1:]
			}
		}
		died <- strings.TrimSpace(strings.Join(said, "\n"))
	}()
	select {
	case a := <-addr:
		if s.conn, err = net.DialTimeout("tcp", a, 5*time.Second); err != nil {
			return fail(fmt.Errorf("debug: connecting to dlv: %w", err))
		}
	case said := <-died:
		if said == "" {
			said = "it wrote nothing"
		}
		return fail(fmt.Errorf("debug: dlv ended before it was ready: %s", said))
	case <-time.After(15 * time.Second):
		return fail(errors.New("debug: dlv did not start listening"))
	case <-ctx.Done():
		return fail(ctx.Err())
	}
	go s.read()
	go s.deliver()

	if err := s.call(ctx, "initialize", map[string]any{
		"adapterID": product.Command, "linesStartAt1": true, "columnsStartAt1": true, "pathFormat": "path",
		"supportsVariableType": true,
	}, nil); err != nil {
		return fail(err)
	}
	pkg := cfg.Package
	if pkg == "" {
		pkg = "."
	}
	cwd := cfg.WorkDir
	if cwd == "" {
		cwd = dir
	}
	env := map[string]string{}
	for _, kv := range cfg.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	// dlv answers the launch request only after configurationDone, so
	// the request is sent without waiting and its failure, a build error,
	// is watched for alongside the "initialized" event.
	// The receiver of "initialized" is in place before the request that
	// brings it is sent.
	ready := s.initialized()
	launched := s.send("launch", map[string]any{
		"mode": mode, "program": pkg, "args": cfg.Args, "env": env, "cwd": cwd,
		"output": filepath.Join(tmp, "debug.bin"), "stopOnEntry": false,
		// Have dlv send what the program prints as events; left alone,
		// the program would write to dlv's own output.
		"outputMode": "remote",
	})
	select {
	case m := <-launched:
		if !m.Success {
			// The compiler's messages came as output before the failure.
			s.mu.Lock()
			detail := strings.TrimSpace(s.building.String())
			s.mu.Unlock()
			if detail != "" {
				return fail(&BuildError{Output: detail})
			}
			return fail(fmt.Errorf("debug: %s", failure(m)))
		}
		// Succeeded before "initialized": unusual, but then it is ready.
	case <-ready:
	case <-s.done:
		return fail(errors.New("debug: dlv ended before the program was loaded"))
	case <-ctx.Done():
		return fail(ctx.Err())
	}
	s.mu.Lock()
	s.loaded = true
	s.mu.Unlock()
	return s, nil
}

// failure is the text of a failed response: dlv puts the detail, such as
// the compiler's output, in body.error.format.
func failure(m message) string {
	var body struct {
		Error struct {
			Format string `json:"format"`
		} `json:"error"`
	}
	if json.Unmarshal(m.Body, &body) == nil && body.Error.Format != "" {
		return body.Error.Format
	}
	if m.Message != "" {
		return m.Message
	}
	return m.Command + " failed"
}

// initialized is closed-over state for the one "initialized" event.
func (s *Session) initialized() <-chan message {
	ch := make(chan message, 1)
	s.mu.Lock()
	s.pending[-1] = ch
	s.mu.Unlock()
	return ch
}

// send writes a request and returns where its response will arrive.
func (s *Session) send(command string, args any) <-chan message {
	ch := make(chan message, 1)
	s.mu.Lock()
	s.seq++
	seq := s.seq
	s.pending[seq] = ch
	s.mu.Unlock()
	body, _ := json.Marshal(message{Seq: seq, Type: "request", Command: command, Arguments: args})
	s.writeMu.Lock()
	_, err := fmt.Fprintf(s.conn, "Content-Length: %d\r\n\r\n%s", len(body), body)
	s.writeMu.Unlock()
	if err != nil {
		ch <- message{Command: command, Message: err.Error()}
	}
	return ch
}

// call sends a request and decodes the body of its response into result.
func (s *Session) call(ctx context.Context, command string, args, result any) error {
	select {
	case m := <-s.send(command, args):
		if !m.Success {
			return fmt.Errorf("debug: %s", failure(m))
		}
		if result != nil && len(m.Body) > 0 {
			return json.Unmarshal(m.Body, result)
		}
		return nil
	case <-s.done:
		return errors.New("debug: the session has ended")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// read takes messages from dlv until the connection closes.
func (s *Session) read() {
	defer close(s.done)
	defer func() { s.events <- Event{Kind: Terminated}; close(s.events) }()
	r := bufio.NewReader(s.conn)
	for {
		length := 0
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSpace(line)
			if line == "" {
				break
			}
			if v, ok := strings.CutPrefix(line, "Content-Length:"); ok {
				length, _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
		if length <= 0 || length > 64<<20 {
			return
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		var m message
		if json.Unmarshal(body, &m) != nil {
			continue
		}
		switch m.Type {
		case "response":
			s.mu.Lock()
			ch := s.pending[m.RequestSeq]
			delete(s.pending, m.RequestSeq)
			s.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		case "event":
			if s.event(m) {
				return
			}
		}
	}
}

// event turns a DAP event into an Event; it reports the end of the session.
func (s *Session) event(m message) (ended bool) {
	switch m.Event {
	case "initialized":
		s.mu.Lock()
		ch := s.pending[-1]
		delete(s.pending, -1)
		s.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	case "stopped":
		var b struct {
			Reason      string `json:"reason"`
			Description string `json:"description"`
			Text        string `json:"text"`
			ThreadID    int    `json:"threadId"`
		}
		json.Unmarshal(m.Body, &b)
		s.mu.Lock()
		s.thread = b.ThreadID
		s.mu.Unlock()
		text := b.Text
		if text == "" {
			text = b.Description
		}
		s.events <- Event{Kind: Stopped, Reason: b.Reason, Text: text}
	case "continued":
		s.events <- Event{Kind: Continued}
	case "output":
		var b struct {
			Category string `json:"category"`
			Output   string `json:"output"`
		}
		json.Unmarshal(m.Body, &b)
		s.mu.Lock()
		loaded := s.loaded
		if !loaded {
			// Until the program is loaded this is the build talking.
			if !strings.HasPrefix(b.Output, "Building ") {
				s.building.WriteString(b.Output)
			}
		}
		s.mu.Unlock()
		if loaded && (b.Category == "stdout" || b.Category == "stderr") {
			s.events <- Event{Kind: Output, Text: b.Output, Stderr: b.Category == "stderr"}
		}
	case "exited":
		var b struct {
			ExitCode int `json:"exitCode"`
		}
		json.Unmarshal(m.Body, &b)
		s.events <- Event{Kind: Exited, ExitCode: b.ExitCode}
	case "terminated":
		return true
	}
	return false
}

// deliver hands events to the caller one at a time, off the reader, so a
// slow handler cannot hold up responses.
func (s *Session) deliver() {
	for e := range s.events {
		if s.onEvent != nil {
			s.onEvent(e)
		}
	}
}

// SetBreakpoints makes lines the complete set of breakpoints in file,
// replacing any set before; an empty list clears the file.
func (s *Session) SetBreakpoints(ctx context.Context, file string, lines []int) ([]Breakpoint, error) {
	spots := make([]Spot, len(lines))
	for i, l := range lines {
		spots[i] = Spot{Line: l}
	}
	return s.SetSpots(ctx, file, spots)
}

// SetSpots is SetBreakpoints for lines that may carry a condition. A
// condition Delve cannot read comes back as a breakpoint that is not
// verified, with Delve's reason.
func (s *Session) SetSpots(ctx context.Context, file string, spots []Spot) ([]Breakpoint, error) {
	file, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	lines := make([]int, len(spots))
	bps := make([]map[string]any, len(spots))
	for i, sp := range spots {
		lines[i] = sp.Line
		bps[i] = map[string]any{"line": sp.Line}
		if sp.Condition != "" {
			bps[i]["condition"] = sp.Condition
		}
	}
	var res struct {
		Breakpoints []Breakpoint `json:"breakpoints"`
	}
	err = s.call(ctx, "setBreakpoints", map[string]any{
		"source": map[string]string{"path": file}, "breakpoints": bps,
	}, &res)
	// dlv reports the line it could not use as 0: keep what was asked.
	for i := range res.Breakpoints {
		if i < len(lines) && res.Breakpoints[i].Line == 0 {
			res.Breakpoints[i].Line = lines[i]
		}
	}
	return res.Breakpoints, err
}

// Run starts the loaded program. Call it once, after the breakpoints.
func (s *Session) Run(ctx context.Context) error {
	return s.call(ctx, "configurationDone", nil, nil)
}

func (s *Session) threadArg() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.thread
	if t == 0 {
		t = 1
	}
	return map[string]any{"threadId": t}
}

// Goroutines lists the program's goroutines. It answers while the
// program is stopped.
func (s *Session) Goroutines(ctx context.Context) ([]Goroutine, error) {
	var res struct {
		Threads []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"threads"`
	}
	if err := s.call(ctx, "threads", nil, &res); err != nil {
		return nil, err
	}
	s.mu.Lock()
	current := s.thread
	s.mu.Unlock()
	out := make([]Goroutine, len(res.Threads))
	for i, t := range res.Threads {
		out[i] = Goroutine{ID: t.ID, Name: goroutineName(t.Name), Current: t.ID == current}
	}
	return out, nil
}

// Select makes a goroutine the one Stack, and the steps, are about.
func (s *Session) Select(id int) {
	s.mu.Lock()
	s.thread = id
	s.mu.Unlock()
}

// Continue resumes until the next breakpoint or the end.
func (s *Session) Continue(ctx context.Context) error {
	return s.call(ctx, "continue", s.threadArg(), nil)
}

// Next runs to the next line, stepping over calls.
func (s *Session) Next(ctx context.Context) error { return s.call(ctx, "next", s.threadArg(), nil) }

// StepIn runs to the next line, entering a call if there is one.
func (s *Session) StepIn(ctx context.Context) error {
	return s.call(ctx, "stepIn", s.threadArg(), nil)
}

// StepOut runs until the current function returns.
func (s *Session) StepOut(ctx context.Context) error {
	return s.call(ctx, "stepOut", s.threadArg(), nil)
}

// Pause stops a running program where it is.
func (s *Session) Pause(ctx context.Context) error { return s.call(ctx, "pause", s.threadArg(), nil) }

// MaxFrames bounds the call stack Stack returns.
const MaxFrames = 64

// Stack is the call stack of the goroutine that stopped, innermost first.
func (s *Session) Stack(ctx context.Context) ([]Frame, error) {
	args := s.threadArg()
	args["levels"] = MaxFrames
	var res struct {
		StackFrames []struct {
			ID     int    `json:"id"`
			Name   string `json:"name"`
			Line   int    `json:"line"`
			Source struct {
				Path string `json:"path"`
			} `json:"source"`
		} `json:"stackFrames"`
	}
	if err := s.call(ctx, "stackTrace", args, &res); err != nil {
		return nil, err
	}
	frames := make([]Frame, len(res.StackFrames))
	for i, f := range res.StackFrames {
		frames[i] = Frame{ID: f.ID, Function: f.Name, File: f.Source.Path, Line: f.Line}
	}
	return frames, nil
}

// Locals lists the arguments and local variables of a frame.
func (s *Session) Locals(ctx context.Context, frameID int) ([]Variable, error) {
	var scopes struct {
		Scopes []struct {
			Name string `json:"name"`
			Ref  int    `json:"variablesReference"`
		} `json:"scopes"`
	}
	if err := s.call(ctx, "scopes", map[string]int{"frameId": frameID}, &scopes); err != nil {
		return nil, err
	}
	for _, sc := range scopes.Scopes {
		if sc.Name == "Locals" {
			return s.Children(ctx, sc.Ref)
		}
	}
	return nil, nil
}

type dapVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Type  string `json:"type"`
	Ref   int    `json:"variablesReference"`
}

// Children lists the parts of a variable: fields, elements, map entries.
func (s *Session) Children(ctx context.Context, ref int) ([]Variable, error) {
	var res struct {
		Variables []dapVariable `json:"variables"`
	}
	if err := s.call(ctx, "variables", map[string]int{"variablesReference": ref}, &res); err != nil {
		return nil, err
	}
	vars := make([]Variable, 0, len(res.Variables))
	for _, v := range res.Variables {
		// ~r0 and friends are unnamed results, noise before a return.
		if strings.HasPrefix(v.Name, "~") {
			continue
		}
		vars = append(vars, Variable(v))
	}
	return vars, nil
}

// Evaluate computes a Go expression in a frame.
//
// Delve lets an expression call functions of the program, so this runs
// code: it is for the person at the keyboard, never for an MCP client.
func (s *Session) Evaluate(ctx context.Context, frameID int, expr string) (Variable, error) {
	var res struct {
		Result string `json:"result"`
		Type   string `json:"type"`
		Ref    int    `json:"variablesReference"`
	}
	err := s.call(ctx, "evaluate", map[string]any{"expression": expr, "frameId": frameID, "context": "watch"}, &res)
	return Variable{Name: expr, Value: res.Result, Type: res.Type, Ref: res.Ref}, err
}

// Stop ends the program and dlv. It is safe to call more than once and
// returns when both are gone.
func (s *Session) Stop() {
	s.stop.Do(func() {
		if s.conn != nil {
			ch := s.send("disconnect", map[string]bool{"terminateDebuggee": true})
			select {
			case <-ch:
			case <-s.done:
			case <-time.After(3 * time.Second):
			}
			s.conn.Close()
		}
		exited := make(chan struct{})
		go func() { s.cmd.Wait(); close(exited) }()
		select {
		case <-exited:
		case <-time.After(2 * time.Second):
		}
		// Whatever is left of dlv's process group, the program included.
		killGroup(s.cmd)
		<-exited
		os.RemoveAll(s.tmp)
	})
}

// Done is closed when the session has ended, by Stop or by itself.
func (s *Session) Done() <-chan struct{} { return s.done }

// goroutineName takes out of the name Delve gives a goroutine what the
// list says already: "* [Go 1] main.main (Thread 5)" becomes
// "main.main (Thread 5)". The star marks the current one, which
// Goroutine.Current says, and the number is Goroutine.ID.
func goroutineName(name string) string {
	name = strings.TrimPrefix(name, "* ")
	if strings.HasPrefix(name, "[Go ") {
		if end := strings.Index(name, "] "); end > 0 {
			name = name[end+2:]
		}
	}
	return name
}
