package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gtcesar/pudim/internal/apiclient"
	"github.com/gtcesar/pudim/internal/apiexchange"
	"github.com/gtcesar/pudim/internal/goroutes"
	"github.com/gtcesar/pudim/internal/process"
	"github.com/gtcesar/pudim/internal/workspace"
)

// runAPI handles "pudim api ...". ok is false when the arguments match
// no command, and the caller prints the usage.
func runAPI(ctx context.Context, args []string) (code int, ok bool) {
	root, err := workspace.FindRoot(".")
	if err != nil {
		root = "."
	}
	store := apiclient.Open(root)
	done := func(err error) (int, bool) {
		if err != nil {
			return fail(err), true
		}
		return 0, true
	}

	switch {
	case len(args) == 1 && args[0] == "list":
		tree, err := store.Tree()
		if err != nil {
			return fail(err), true
		}
		if tree == nil {
			tree = []*apiclient.Node{}
		}
		return printJSON(tree), true

	case len(args) == 2 && args[0] == "show":
		req, err := store.Request(args[1])
		if err != nil {
			return fail(err), true
		}
		return printJSON(req), true

	case len(args) == 3 && args[0] == "new" && args[1] == "collection":
		return done(store.CreateCollection(apiclient.Collection{Name: args[2]}))

	case len(args) == 5 && args[0] == "new" && args[1] == "request":
		return done(store.SaveRequest(args[2], &apiclient.Request{Method: args[3], URL: args[4]}))

	case len(args) >= 2 && args[0] == "delete":
		yes := len(args) == 3 && args[2] == "--yes"
		if len(args) > 2 && !yes {
			return 0, false
		}
		// A request is one file; anything else takes what is inside
		// with it, so it has to be asked for twice.
		if _, err := store.Request(args[1]); err != nil && !yes {
			return fail(fmt.Errorf("%s is not a request; add --yes to delete a folder or a collection with everything in it", args[1])), true
		}
		return done(store.Delete(args[1]))

	case len(args) >= 2 && args[0] == "send":
		return apiSend(ctx, store, args[1:])

	case len(args) >= 2 && args[0] == "run":
		return apiRun(ctx, store, args[1:])

	case len(args) >= 2 && args[0] == "login":
		return apiLogin(ctx, store, args[1:])

	case len(args) == 1 && args[0] == "logout":
		n, err := store.ForgetTokens()
		if err != nil {
			return fail(err), true
		}
		fmt.Fprintf(os.Stderr, "%d remembered OAuth 2.0 token(s) forgotten\n", n)
		return 0, true

	case len(args) >= 1 && args[0] == "routes":
		return apiRoutes(store, root, args[1:])

	case len(args) >= 2 && args[0] == "code":
		return apiCode(store, args[1:])

	case len(args) >= 2 && args[0] == "import":
		return apiImport(store, args[1:])

	case len(args) >= 2 && args[0] == "export":
		return apiExport(store, args[1:])

	case len(args) == 2 && args[0] == "handler":
		// Where the Go function that answers a request is.
		req, err := store.Request(args[1])
		if err != nil {
			return fail(err), true
		}
		found, err := goroutes.Discover(root)
		if err != nil {
			return fail(err), true
		}
		route, ok := goroutes.Find(found.Routes, req.Method, req.URL)
		if !ok {
			return fail(fmt.Errorf("no route in the Go code answers %s %s", strings.ToUpper(req.Method), req.URL)), true
		}
		file, line := route.HandlerFile, route.HandlerLine
		if file == "" {
			// The handler itself was not found; where the route is
			// registered is the next best place.
			file, line = route.File, route.Line
		}
		fmt.Printf("%s:%d\t%s %s\t%s\n", file, line, route.Method, route.Path, route.Handler)
		return 0, true

	case len(args) == 2 && args[0] == "env" && args[1] == "list":
		return apiEnvList(store), true

	case len(args) >= 3 && len(args) <= 4 && args[0] == "env" && args[1] == "new":
		if len(args) == 4 && args[3] != "--protected" {
			return 0, false
		}
		if _, err := store.Environment(args[2]); err == nil {
			return fail(fmt.Errorf("the environment %q already exists", args[2])), true
		}
		return done(store.SaveEnvironment(apiclient.Environment{Name: args[2], Protected: len(args) == 4}))

	case len(args) == 5 && args[0] == "env" && args[1] == "set":
		env, err := store.Environment(args[2])
		if err != nil {
			return fail(err), true
		}
		for _, s := range env.Secrets {
			if s == args[3] {
				return fail(fmt.Errorf("%s is a secret of %s; use \"api env secret\"", args[3], args[2])), true
			}
		}
		if env.Variables == nil {
			env.Variables = map[string]string{}
		}
		env.Variables[args[3]] = args[4]
		return done(store.SaveEnvironment(env))

	case len(args) == 4 && args[0] == "env" && args[1] == "secret":
		// The value comes from standard input, never from an argument:
		// arguments end up in the shell's history and in the process
		// list.
		value, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && err != io.EOF {
			return fail(err), true
		}
		value = strings.TrimRight(value, "\r\n")
		if value == "" {
			return fail(fmt.Errorf("no value on standard input")), true
		}
		return done(store.SetSecret(args[2], args[3], value))

	case len(args) == 4 && args[0] == "env" && args[1] == "unset":
		env, err := store.Environment(args[2])
		if err != nil {
			return fail(err), true
		}
		if _, ok := env.Variables[args[3]]; ok {
			delete(env.Variables, args[3])
			return done(store.SaveEnvironment(env))
		}
		return done(store.RemoveSecret(args[2], args[3]))

	case len(args) == 2 && args[0] == "history" && args[1] == "clear":
		return done(store.ClearHistory())

	case len(args) >= 1 && args[0] == "history":
		n := 30
		if len(args) == 3 && args[1] == "-n" {
			if n, err = strconv.Atoi(args[2]); err != nil || n < 1 {
				return 0, false
			}
		} else if len(args) != 1 {
			return 0, false
		}
		entries, err := store.History(n)
		if err != nil {
			return fail(err), true
		}
		if entries == nil {
			entries = []apiclient.HistoryEntry{}
		}
		return printJSON(entries), true
	}
	return 0, false
}

type envInfo struct {
	Name      string            `json:"name"`
	Protected bool              `json:"protected,omitempty"`
	Variables map[string]string `json:"variables,omitempty"`
	// Secrets says, by name, whether this machine has a value. The
	// values are never printed.
	Secrets map[string]bool `json:"secrets,omitempty"`
}

func apiEnvList(store *apiclient.Store) int {
	envs, err := store.Environments()
	if err != nil {
		return fail(err)
	}
	out := []envInfo{}
	for _, e := range envs {
		set, err := store.SecretsSet(e.Name)
		if err != nil {
			return fail(err)
		}
		out = append(out, envInfo{Name: e.Name, Protected: e.Protected, Variables: e.Variables, Secrets: set})
	}
	return printJSON(out)
}

// sendReport is what "api send --json" prints.
type sendReport struct {
	ID         string                  `json:"id"`
	Method     string                  `json:"method"`
	URL        string                  `json:"url"`
	Status     string                  `json:"status"`
	StatusCode int                     `json:"statusCode"`
	Millis     int64                   `json:"millis"`
	Size       int64                   `json:"size"`
	Truncated  bool                    `json:"truncated,omitempty"`
	Headers    map[string][]string     `json:"headers"`
	Checks     []apiclient.CheckResult `json:"checks"`
	// Body is the text of the response; a body that is not text is
	// left out and BodyOmitted says why.
	Body        string `json:"body,omitempty"`
	BodyOmitted string `json:"bodyOmitted,omitempty"`
	// Events and Ended are there for a stream of events.
	Events []apiclient.Event `json:"events,omitempty"`
	Ended  string            `json:"ended,omitempty"`
	Closed string            `json:"closed,omitempty"`
}

// apiLogin handles "api login <id> [-e env]": it gets the OAuth 2.0
// token a request needs, opening the browser when the user has to sign
// in, and remembers it. Sending never opens a browser, so that a script
// does not stop waiting for somebody.
func apiLogin(ctx context.Context, store *apiclient.Store, args []string) (int, bool) {
	id, env := args[0], ""
	switch {
	case len(args) == 3 && args[1] == "-e":
		env = args[2]
	case len(args) != 1:
		return 0, false
	}
	req, err := store.Request(id)
	if err != nil {
		return fail(err), true
	}
	scope, err := store.Scope(id, env, nil)
	if err != nil {
		return fail(err), true
	}
	sender, err := store.NewSender()
	if err != nil {
		return fail(err), true
	}
	info, err := store.Authorize(ctx, sender, id, req, scope, apiclient.AuthorizeOptions{Fresh: true, Open: func(address string) error {
		if u, err := url.Parse(address); err == nil {
			fmt.Fprintf(os.Stderr, "opening the browser at %s to sign in...\n", u.Host)
		}
		return process.Browse(ctx, address)
	}})
	if err != nil {
		return fail(err), true
	}
	if info == nil {
		return fail(fmt.Errorf("%s does not use OAuth 2.0", id)), true
	}
	line := "token from " + info.Host + " remembered on this machine"
	if !info.Expires.IsZero() {
		line += ", good until " + info.Expires.Local().Format("15:04 on 2 Jan")
	}
	fmt.Fprintln(os.Stderr, line)
	return 0, true
}

// apiSend handles "api send <id> [-e env] [-v name=value]... [-i]
// [-o file] [--json] [--yes] [--events N] [--listen seconds]
// [-m message]...". The body
// goes to standard output and the status line and the checks to
// standard error, so the output can be piped. The events of a stream
// are printed as they arrive. The exit status is 0 when the request's
// checks pass and 1 otherwise.
func apiSend(ctx context.Context, store *apiclient.Store, args []string) (int, bool) {
	id, env, outFile := args[0], "", ""
	vars := map[string]string{}
	var showHeaders, asJSON, yes bool
	maxEvents, listen := -1, -1
	var messages []string
	for i := 1; i < len(args); i++ {
		switch {
		case (args[i] == "--events" || args[i] == "--listen") && i+1 < len(args):
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 0 {
				return 0, false
			}
			if args[i] == "--events" {
				maxEvents = n
			} else {
				listen = n
			}
			i++
		case args[i] == "-e" && i+1 < len(args):
			i++
			env = args[i]
		case args[i] == "-o" && i+1 < len(args):
			i++
			outFile = args[i]
		case args[i] == "-v" && i+1 < len(args):
			i++
			name, value, found := strings.Cut(args[i], "=")
			if !found || name == "" {
				return 0, false
			}
			vars[name] = value
		case args[i] == "-m" && i+1 < len(args):
			i++
			messages = append(messages, args[i])
		case args[i] == "-i":
			showHeaders = true
		case args[i] == "--json":
			asJSON = true
		case args[i] == "--yes":
			yes = true
		default:
			return 0, false
		}
	}

	req, err := store.Request(id)
	if err != nil {
		return fail(err), true
	}
	scope, err := store.Scope(id, env, vars)
	if err != nil {
		return fail(err), true
	}
	method := strings.ToUpper(req.Method)
	if scope.Protected && !(&apiclient.Prepared{Method: method}).ReadOnly() && !yes {
		return fail(fmt.Errorf("%s is a protected environment and %s changes things there; add --yes to send it",
			env, method)), true
	}
	sender, err := store.NewSender()
	if err != nil {
		return fail(err), true
	}
	if _, err := store.Authorize(ctx, sender, id, req, scope, apiclient.AuthorizeOptions{}); err != nil {
		return fail(err), true
	}
	prepared, err := store.Prepare(id, req, scope)
	if err != nil {
		return fail(err), true
	}
	// Whether the address opens a WebSocket is only known once the
	// variables are in, and a message may change things like a POST.
	if scope.Protected && !prepared.ReadOnly() && !yes {
		return fail(fmt.Errorf("%s is a protected environment and a WebSocket can change things there; add --yes to open it", env)), true
	}
	if len(messages) > 0 && !prepared.WebSocket {
		return fail(fmt.Errorf("-m sends a message on a WebSocket, and %s is not one (its address is not ws:// or wss://)", id)), true
	}
	prepared.Messages = append(prepared.Messages, messages...)
	stream := prepared.Stream
	if maxEvents >= 0 {
		stream.MaxEvents = maxEvents
	}
	if listen >= 0 {
		stream.Listen = time.Duration(listen) * time.Second
	}
	streamed := false
	if !asJSON && outFile == "" {
		stream.OnEvent = func(e apiclient.Event) {
			streamed = true
			label := e.Type
			if prepared.WebSocket {
				// Which way it went matters more than what kind it is.
				label = "<"
				if e.Sent {
					label = ">"
				}
				if e.Type == "binary" {
					label += " binary"
				}
			}
			fmt.Printf("%s\t%s\n", label, scope.Redact(strings.ReplaceAll(e.Data, "\n", "\n\t")))
		}
	}
	res, sendErr := sender.SendStream(ctx, prepared, stream)
	if len(prepared.Missing) == 0 {
		// Only what actually left is history.
		if err := store.Record(id, scope, prepared, res, sendErr); err != nil {
			fmt.Fprintln(os.Stderr, "warning: the history was not written:", err)
		}
	}
	if sendErr != nil {
		return fail(fmt.Errorf("%s", prepared.Redact(scope, sendErr))), true
	}

	// The request's checks decide; one with none on the status is
	// expected to answer below 400.
	checks := store.Check(req, res, scope)
	code := 0
	if !apiclient.Passed(checks) {
		code = 1
	}
	if asJSON {
		report := sendReport{ID: id, Method: prepared.Method, URL: prepared.DisplayURL, Status: res.Status,
			StatusCode: res.StatusCode, Millis: res.Duration.Milliseconds(), Size: res.Size,
			Truncated: res.Truncated, Headers: res.Header, Checks: checks, Events: res.Events, Ended: res.Ended, Closed: res.Closed}
		if len(res.Events) > 0 {
			// The events are the body, already cut into its parts.
		} else if utf8.Valid(res.Body) {
			report.Body = string(res.Body)
		} else {
			report.BodyOmitted = "not text; use -o to save it"
		}
		if rc := printJSON(report); rc != 0 {
			return rc, true
		}
		return code, true
	}

	fmt.Fprintf(os.Stderr, "%s %s\n%s %s  %d ms  %d bytes\n", prepared.Method, prepared.DisplayURL,
		res.Proto, res.Status, res.Duration.Milliseconds(), res.Size)
	if showHeaders {
		for _, name := range sortedKeys(res.Header) {
			for _, v := range res.Header[name] {
				fmt.Fprintf(os.Stderr, "%s: %s\n", name, v)
			}
		}
	}
	printChecks(checks)
	if res.Ended != "" {
		what := "event(s)"
		if prepared.WebSocket {
			what = "message(s)"
		}
		fmt.Fprintf(os.Stderr, "%d %s; stopped listening: %s %s\n", len(res.Events), what, res.Ended, res.Closed)
	}
	if streamed {
		return code, true
	}
	if res.Truncated {
		fmt.Fprintf(os.Stderr, "warning: the body was cut at %d bytes\n", apiclient.MaxResponseBytes)
	}
	if outFile != "" {
		if err := os.WriteFile(outFile, res.Body, 0o644); err != nil {
			return fail(err), true
		}
		return code, true
	}
	body := res.Body
	if res.ContentType() == "application/json" || strings.HasSuffix(res.ContentType(), "+json") {
		// Indented for reading; the bytes are the server's otherwise.
		var buf strings.Builder
		var raw json.RawMessage
		if json.Unmarshal(body, &raw) == nil {
			enc := json.NewEncoder(&buf)
			enc.SetIndent("", "  ")
			enc.SetEscapeHTML(false)
			if enc.Encode(raw) == nil {
				body = []byte(buf.String())
			}
		}
	}
	os.Stdout.Write(body)
	if len(body) > 0 && body[len(body)-1] != '\n' {
		fmt.Println()
	}
	return code, true
}

func sortedKeys(h map[string][]string) []string {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	// Few enough that an insertion sort keeps the import list short.
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

// printChecks lists how the checks went on standard error. The implied
// one is only worth a line when it fails.
func printChecks(checks []apiclient.CheckResult) {
	for _, c := range checks {
		switch {
		case !c.Passed:
			fmt.Fprintf(os.Stderr, "  ✗ %s: %s\n", c.Name, c.Message)
		case !c.Implied:
			fmt.Fprintf(os.Stderr, "  ✓ %s\n", c.Name)
		}
	}
}

// apiRun handles "api run <target> [-e env] [-v name=value]... [--stop]
// [--json] [--junit file] [--yes]": it sends every request of a
// collection or folder in order and checks the responses. Progress goes
// to standard error, the JSON report (with --json) to standard output.
// The exit status is 0 only when every request passed.
func apiRun(ctx context.Context, store *apiclient.Store, args []string) (int, bool) {
	target, junit := args[0], ""
	opt := apiclient.RunOptions{Vars: map[string]string{}}
	asJSON := false
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "-e" && i+1 < len(args):
			i++
			opt.Environment = args[i]
		case args[i] == "--junit" && i+1 < len(args):
			i++
			junit = args[i]
		case args[i] == "-v" && i+1 < len(args):
			i++
			name, value, found := strings.Cut(args[i], "=")
			if !found || name == "" {
				return 0, false
			}
			opt.Vars[name] = value
		case args[i] == "--stop":
			opt.StopOnFailure = true
		case args[i] == "--json":
			asJSON = true
		case args[i] == "--yes":
			opt.AllowWrites = true
		default:
			return 0, false
		}
	}
	report, err := store.Run(ctx, target, opt, func(item apiclient.RunItem) {
		mark := "✓"
		if !item.Passed {
			mark = "✗"
		}
		status := strconv.Itoa(item.StatusCode)
		if item.StatusCode == 0 {
			status = "---"
		}
		fmt.Fprintf(os.Stderr, "%s %s  %-7s %s  %d ms  %s\n", mark, status, item.Method, item.ID, item.Millis, item.URL)
		if item.Error != "" {
			fmt.Fprintf(os.Stderr, "  ✗ %s\n", item.Error)
		}
		printChecks(item.Checks)
		for _, p := range item.Problems {
			fmt.Fprintf(os.Stderr, "  ! %s\n", p)
		}
	})
	if errors.Is(err, apiclient.ErrProtected) {
		return fail(fmt.Errorf("%v; add --yes to run it anyway", err)), true
	}
	if err != nil {
		return fail(err), true
	}
	fmt.Fprintf(os.Stderr, "\n%d request(s), %d failed; %d check(s) passed, %d failed; %d ms\n",
		report.Requests, report.Failed, report.ChecksPassed, report.ChecksFailed, report.Millis)
	if report.Stopped {
		fmt.Fprintln(os.Stderr, "The run stopped before the end.")
	}
	if junit != "" {
		data, err := report.JUnit()
		if err == nil {
			err = os.WriteFile(junit, data, 0o644)
		}
		if err != nil {
			return fail(err), true
		}
	}
	if asJSON {
		if rc := printJSON(report); rc != 0 {
			return rc, true
		}
	}
	if !report.Passed {
		return 1, true
	}
	return 0, true
}

// apiRoutes handles "api routes [--json]", which lists the HTTP routes
// the project's Go code registers, and "api routes import <collection>",
// which adds a request for each route the collection has none for.
func apiRoutes(store *apiclient.Store, root string, args []string) (int, bool) {
	asJSON := len(args) == 1 && args[0] == "--json"
	importing := len(args) == 2 && args[0] == "import"
	if len(args) != 0 && !asJSON && !importing {
		return 0, false
	}
	found, err := goroutes.Discover(root)
	if err != nil {
		return fail(err), true
	}
	for _, name := range found.Unparsed {
		fmt.Fprintf(os.Stderr, "warning: %s has syntax errors and was read in part\n", name)
	}
	switch {
	case importing:
		done, err := goroutes.Import(store, args[1], found.Routes, found.Listen)
		if err != nil {
			return fail(err), true
		}
		for _, id := range done.Created {
			fmt.Println(id)
		}
		fmt.Fprintf(os.Stderr, "%d request(s) created in %s; %d route(s) already had one\n", len(done.Created), args[1], done.Existing)
	case asJSON:
		if found.Routes == nil {
			found.Routes = []goroutes.Route{}
		}
		return printJSON(found), true
	default:
		for _, r := range found.Routes {
			at := fmt.Sprintf("%s:%d", r.File, r.Line)
			if r.HandlerFile != "" {
				at = fmt.Sprintf("%s:%d", r.HandlerFile, r.HandlerLine)
			}
			fmt.Printf("%-7s %-40s %-30s %s\n", r.Method, r.Path, r.Handler, at)
		}
		summary := fmt.Sprintf("%d route(s) in %d Go file(s)", len(found.Routes), found.Files)
		if len(found.Listen) > 0 {
			summary += "; the code listens on " + strings.Join(found.Listen, ", ")
		}
		fmt.Fprintln(os.Stderr, summary)
	}
	return 0, true
}

// apiCode handles "api code <id> [--lang go|gotest|curl] [-e env]
// [-o file]": the request written as code. With gotest the id may be a
// folder or a collection.
func apiCode(store *apiclient.Store, args []string) (int, bool) {
	id, lang, env, out := args[0], apiclient.LangGo, "", ""
	for i := 1; i < len(args); i++ {
		if i+1 >= len(args) {
			return 0, false
		}
		switch args[i] {
		case "--lang":
			lang = args[i+1]
		case "-e":
			env = args[i+1]
		case "-o":
			out = args[i+1]
		default:
			return 0, false
		}
		i++
	}
	code, err := store.Code(lang, id, env)
	if err != nil {
		return fail(err), true
	}
	if out != "" {
		if err := os.WriteFile(out, []byte(code), 0o644); err != nil {
			return fail(err), true
		}
		return 0, true
	}
	fmt.Print(code)
	return 0, true
}

// apiImport reads a collection another tool wrote. "-" reads standard
// input, which is how a curl command copied from somewhere gets in.
func apiImport(store *apiclient.Store, args []string) (int, bool) {
	source, format, opt, asJSON := args[0], "", apiexchange.Options{}, false
	for i := 1; i < len(args); i++ {
		if args[i] == "--json" {
			asJSON = true
			continue
		}
		if i+1 >= len(args) {
			return 0, false
		}
		switch args[i] {
		case "--format":
			format = args[i+1]
		case "--as":
			opt.Collection = args[i+1]
		case "--into":
			opt.Collection, opt.Merge = args[i+1], true
		default:
			return 0, false
		}
		i++
	}
	var (
		bundle *apiexchange.Bundle
		err    error
	)
	if source == "-" {
		var data []byte
		if data, err = io.ReadAll(io.LimitReader(os.Stdin, 32<<20)); err == nil {
			bundle, err = apiexchange.Parse(data, format)
		}
	} else {
		bundle, err = apiexchange.Read(source, format)
	}
	if err != nil {
		return fail(err), true
	}
	report, err := apiexchange.Import(store, bundle, opt)
	if err != nil {
		return fail(err), true
	}
	if asJSON {
		return printJSON(report), true
	}
	if report.Collection != "" {
		fmt.Printf("%d request(s) in the collection %s\n", len(report.Requests), report.Collection)
	}
	for _, env := range report.Environments {
		fmt.Printf("environment %s\n", env)
	}
	if report.Secrets > 0 {
		fmt.Printf("%d secret value(s) stored on this machine only\n", report.Secrets)
	}
	for _, note := range report.Notes {
		fmt.Fprintln(os.Stderr, "note:", note)
	}
	return 0, true
}

// apiExport writes a collection in another tool's format: to standard
// output when it is one file and no path was given.
func apiExport(store *apiclient.Store, args []string) (int, bool) {
	collection, format, out := args[0], apiexchange.Pudim, ""
	for i := 1; i < len(args); i++ {
		if i+1 >= len(args) {
			return 0, false
		}
		switch args[i] {
		case "--format":
			format = args[i+1]
		case "-o":
			out = args[i+1]
		default:
			return 0, false
		}
		i++
	}
	files, notes, err := apiexchange.Export(store, collection, format)
	if err != nil {
		return fail(err), true
	}
	switch {
	case out != "":
		if err := apiexchange.Save(files, out); err != nil {
			return fail(err), true
		}
		fmt.Fprintf(os.Stderr, "%d file(s) written to %s\n", len(files), out)
	case len(files) == 1:
		os.Stdout.Write(files[0].Data)
	default:
		return fail(fmt.Errorf("the %s format is %d files: give a folder with -o", format, len(files))), true
	}
	for _, note := range notes {
		fmt.Fprintln(os.Stderr, "note:", note)
	}
	return 0, true
}
