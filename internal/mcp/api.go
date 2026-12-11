package mcp

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gtcesar/pudim/internal/apiclient"
	"github.com/gtcesar/pudim/internal/apiexchange"
	"github.com/gtcesar/pudim/internal/goroutes"
	"github.com/gtcesar/pudim/internal/permissions"
)

// The API client over MCP.
//
// What an agent must never get is a secret's value. Three things see to
// that. No tool returns one or takes one: environments list secrets by
// name, and only the user sets their values. What comes back from a
// server is searched for the values in use and they are replaced by
// their names before the agent sees it, since a server may echo what it
// was sent. And a request cannot upload a hidden file or the folder the
// secrets are kept in.
//
// What that does not stop is a secret being sent somewhere it should not
// go: an agent allowed to change requests and to send them can point one
// at a host of its choosing. That is why sending and changing share one
// permission class that starts at "ask", and why the prompt names the
// host and the secrets that would travel. Under "allow" nobody is
// looking; the README says so.

const (
	// apiBodyLimit is how much of a response's body an agent is given.
	// The rest is rarely what it needs and costs it context.
	apiBodyLimit = 64 << 10
	// apiRouteLimit bounds the routes listed in one answer.
	apiRouteLimit = 1000
)

func (s *Server) registerAPITools(readOnly func(string) *sdk.ToolAnnotations) {
	register(s, &sdk.Tool{
		Name: "api_list",
		Description: "List what the project's API client holds: its collections, folders and saved HTTP requests " +
			"(by id, with method and address), and its environments with their variables. Secrets are listed by " +
			"name and whether a value is set; their values are never available.",
		Annotations: readOnly("List API requests and environments"),
	}, permissions.Read, func(struct{}) request {
		return request{Summary: "list the saved API requests and environments"}
	}, s.apiList)

	register(s, &sdk.Tool{
		Name: "api_request_get",
		Description: "Read one saved API request by id (collection/folder/name): method, address, parameters, headers, " +
			"authentication, body, the checks on its response and the values it keeps from it. " +
			"Variables appear as written, {{name}}.",
		Annotations: readOnly("Read an API request"),
	}, permissions.Read, func(in apiIDInput) request {
		return request{Summary: "read the API request " + in.ID, Params: map[string]any{"id": in.ID}}
	}, s.apiRequestGet)

	register(s, &sdk.Tool{
		Name: "api_routes",
		Description: "Find the HTTP routes the project's Go code registers (net/http, chi, gin, echo, fiber, gorilla/mux " +
			"and similar), read from the source without building it: method, path, handler, where the handler is " +
			"declared, the query parameters it reads and a JSON skeleton of the body it decodes. Also the addresses " +
			"the code listens on.",
		Annotations: readOnly("Find HTTP routes in the Go code"),
	}, permissions.Read, func(struct{}) request {
		return request{Summary: "find the HTTP routes in the project's Go code"}
	}, s.apiRoutes)

	register(s, &sdk.Tool{
		Name: "api_history",
		Description: "The requests sent from this machine, newest last: time, request id, environment, method, address, " +
			"status, duration and size. No headers or bodies, and secrets appear as their names.",
		Annotations: readOnly("Read the API request history"),
	}, permissions.Read, func(in apiHistoryInput) request {
		return request{Summary: "read the history of API requests", Params: map[string]any{"limit": in.Limit}}
	}, s.apiHistory)

	register(s, &sdk.Tool{
		Name: "api_code",
		Description: "Write a saved API request as code: 'go' (a program using net/http), 'curl', or 'gotest' (a Go " +
			"integration test; for gotest the id may be a folder or a collection, and its requests run in order with " +
			"their checks as assertions). Secrets are not written into the code: it reads them from the process " +
			"environment. Returns the code; it writes no file.",
		Annotations: readOnly("Write an API request as code"),
	}, permissions.Read, func(in apiCodeInput) request {
		return request{Summary: "write the API request " + in.ID + " as code",
			Params: map[string]any{"id": in.ID, "lang": in.Lang, "environment": in.Environment}}
	}, s.apiCode)

	register(s, &sdk.Tool{
		Name: "api_request_save",
		Description: "Create or replace a saved API request. The id is collection/[folders/]name; the collection is " +
			"created if it does not exist. Use {{name}} for variables, and refer to secrets by name the same way: " +
			"never put a credential's value in a request. Checks ('tests') compare the status, a header, the body, " +
			"the time, or a JSON value by path; 'extract' keeps a value of the response as a variable for later " +
			"requests. Needs the 'network' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Save an API request", IdempotentHint: true},
	}, permissions.Network, func(in apiSaveInput) request {
		return request{Summary: fmt.Sprintf("save the API request %s (%s %s)", in.ID, strings.ToUpper(in.Request.Method), flat(in.Request.URL, 120)),
			Params: map[string]any{"id": in.ID, "method": strings.ToUpper(in.Request.Method)}}
	}, s.apiRequestSave)

	register(s, &sdk.Tool{
		Name: "api_environment_save",
		Description: "Create an API environment or change one: its variables (the whole set, replacing the current one) " +
			"and the names of its secrets (added to the ones it has). A secret's value cannot be set here: the user " +
			"sets it in the IDE or with 'pudim api env secret'. An environment can be marked protected but not " +
			"unmarked, and changing a protected one always needs the user's confirmation. Needs the 'network' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Save an API environment", IdempotentHint: true},
	}, permissions.Network, func(in apiEnvInput) request {
		r := request{Summary: fmt.Sprintf("save the API environment %s with the variables %s", in.Name, variableList(in.Variables)),
			Params: map[string]any{"name": in.Name, "variables": len(in.Variables), "secrets": len(in.Secrets)}}
		if env, err := s.api.Environment(in.Name); err == nil && env.Protected {
			r.Confirm = in.Name + " is a protected environment"
		}
		return r
	}, s.apiEnvironmentSave)

	register(s, &sdk.Tool{
		Name: "api_routes_import",
		Description: "Add to a collection a request for each HTTP route of the Go code it has none for, creating the " +
			"collection if need be. Existing requests are left alone. Returns the ids created. Needs the 'network' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Create API requests from the Go routes", IdempotentHint: true},
	}, permissions.Network, func(in apiImportInput) request {
		return request{Summary: "create API requests in the collection " + in.Collection + " from the routes in the Go code",
			Params: map[string]any{"collection": in.Collection}}
	}, s.apiRoutesImport)

	register(s, &sdk.Tool{
		Name: "api_export",
		Description: "Write a collection of the API client in another tool's format: 'pudim' (one JSON file, the " +
			"default), 'postman', 'openapi', 'insomnia', 'bruno' or 'curl'. Returns the files' names and contents " +
			"and what the format had no place for; it writes nothing. Secrets are exported by name, never by value.",
		Annotations: readOnly("Export an API collection"),
	}, permissions.Read, func(in apiExportInput) request {
		return request{Summary: "write the API collection " + in.Collection + " in another format",
			Params: map[string]any{"collection": in.Collection, "format": in.Format}}
	}, s.apiExport)

	register(s, &sdk.Tool{
		Name: "api_import",
		Description: "Read a collection another tool wrote into the API client: a Postman collection or environment " +
			"(v2), an OpenAPI 3 or Swagger 2 description (JSON or YAML), an Insomnia export (4 or 5), a Bruno folder, a " +
			"collection exported by Pudim, or a curl command. Give 'path' (a file or folder in the project) or " +
			"'text' (the content itself, such as a curl command). A collection that exists is not replaced: use " +
			"'merge' to add to it. Environment values that look like credentials are stored as secrets. Returns " +
			"the ids created and notes on what was not carried over. Needs the 'network' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Import an API collection"},
	}, permissions.Network, func(in apiImportFileInput) request {
		what := "the text it gave"
		if in.Path != "" {
			what = "the file " + flat(in.Path, 120)
		}
		into := "a new collection"
		if in.Collection != "" {
			into = "the collection " + in.Collection
		}
		return request{Summary: fmt.Sprintf("import %s into %s of the API client", what, into),
			Params: map[string]any{"path": in.Path, "format": in.Format, "collection": in.Collection, "merge": in.Merge}}
	}, s.apiImportFile)

	register(s, &sdk.Tool{
		Name: "api_send",
		Description: "Send a saved API request and return the response: status, headers, body (text only, the first " +
			"64 KB), how each check went, and the names of the values it kept for later requests (kept in the IDE's " +
			"process for this session, not returned). Secrets are filled in by the IDE and replaced by their names " +
			"in what comes back. An answer that is a stream of events comes back as 'events', cut by maxEvents and " +
			"listenSeconds. A request whose address is ws:// or wss:// opens a WebSocket: its saved messages are sent, " +
			"then 'messages', and what goes out and comes in is in 'events' (out ones have sent=true); the same two " +
			"limits count the messages that come in. In a protected environment anything but GET, HEAD and OPTIONS, " +
			"and any WebSocket, always needs the user's confirmation. Needs the 'network' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Send an API request", OpenWorldHint: ptr(true)},
	}, permissions.Network, func(in apiSendInput) request {
		return s.describeSend([]string{in.ID}, in.ID, in.Environment, "send")
	}, s.apiSend)

	register(s, &sdk.Tool{
		Name: "api_run",
		Description: "Send every request of a collection, a folder or one request, in tree order (folders first, then " +
			"by name), checking each response; values a request keeps are used by the ones after it. Returns a " +
			"report with what failed and why. Stops at the first failure if asked. In a protected environment a run " +
			"with anything but GET, HEAD and OPTIONS always needs the user's confirmation. Needs the 'network' permission.",
		Annotations: &sdk.ToolAnnotations{Title: "Run API requests", OpenWorldHint: ptr(true)},
	}, permissions.Network, func(in apiRunInput) request {
		ids, err := s.api.Plan(in.Target)
		if err != nil {
			ids = nil
		}
		return s.describeSend(ids, in.Target, in.Environment, "run")
	}, s.apiRun)
}

func ptr[T any](v T) *T { return &v }

// flat makes text fit to show in a prompt: one line, bounded.
func flat(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > limit {
		text = string(r[:limit]) + "…"
	}
	return text
}

func variableList(vars map[string]string) string {
	if len(vars) == 0 {
		return "(none)"
	}
	var parts []string
	for name, value := range vars {
		parts = append(parts, name+"="+flat(value, 60))
	}
	sort.Strings(parts)
	return flat(strings.Join(parts, ", "), 400)
}

// describeSend words the prompt for sending requests: the user is told
// where they go and which secrets go with them, since that is what an
// approval is about.
func (s *Server) describeSend(ids []string, target, env, verb string) request {
	hosts, secrets, methods := map[string]bool{}, map[string]bool{}, map[string]bool{}
	unknown, writes, protected := false, false, false
	if env != "" {
		// Read on its own, and taken as protected when it cannot be
		// read: what cannot be told must not pass for harmless.
		e, err := s.api.Environment(env)
		protected = err != nil || e.Protected
	}
	if len(ids) == 0 {
		writes = true
	}
	for _, id := range ids {
		use, err := s.api.Use(id, env)
		if err != nil {
			unknown, writes = true, true
			continue
		}
		methods[use.Method] = true
		if use.Host == "" {
			unknown = true
		} else {
			hosts[use.Host] = true
		}
		if use.TokenHost != "" {
			// Where an OAuth 2.0 token is asked for, with the client's
			// credentials, before the request goes.
			hosts[use.TokenHost] = true
		}
		for _, name := range use.Secrets {
			secrets[name] = true
		}
		writes = writes || !use.ReadOnly
	}
	list := func(set map[string]bool) string {
		var out []string
		for k := range set {
			out = append(out, k)
		}
		sort.Strings(out)
		return flat(strings.Join(out, ", "), 300)
	}
	where := list(hosts)
	switch {
	case where == "":
		where = "an address not known until it is sent"
	case unknown:
		where += " and addresses not known until they are sent"
	}
	summary := fmt.Sprintf("%s the API request %s (%s) to %s", verb, target, list(methods), where)
	if len(ids) > 1 {
		summary = fmt.Sprintf("%s the %d API requests of %s (%s) to %s", verb, len(ids), target, list(methods), where)
	}
	if env != "" {
		summary += ", in the environment " + env
	}
	if len(secrets) > 0 {
		summary += ", carrying the secrets " + list(secrets)
	}
	r := request{Summary: summary, Params: map[string]any{"target": target, "environment": env,
		"hosts": list(hosts), "methods": list(methods), "secrets": list(secrets), "requests": len(ids)}}
	if protected && writes {
		r.Confirm = env + " is a protected environment and this changes things there"
	}
	return r
}

// ---- reading

type apiItem struct {
	ID     string `json:"id"`
	Kind   string `json:"kind" jsonschema:"collection, folder or request"`
	Method string `json:"method,omitempty"`
	URL    string `json:"url,omitempty"`
}

type apiSecret struct {
	Name string `json:"name"`
	Set  bool   `json:"set" jsonschema:"whether a value is stored on this machine"`
}

type apiEnvironment struct {
	Name      string            `json:"name"`
	Protected bool              `json:"protected"`
	Variables map[string]string `json:"variables"`
	Secrets   []apiSecret       `json:"secrets"`
}

type apiListOutput struct {
	Items        []apiItem        `json:"items"`
	Environments []apiEnvironment `json:"environments"`
}

func (s *Server) apiList(context.Context, struct{}) (outcome[*apiListOutput], error) {
	out := &apiListOutput{Items: []apiItem{}, Environments: []apiEnvironment{}}
	tree, err := s.api.Tree()
	if err != nil {
		return outcome[*apiListOutput]{}, err
	}
	var walk func(nodes []*apiclient.Node)
	walk = func(nodes []*apiclient.Node) {
		for _, n := range nodes {
			out.Items = append(out.Items, apiItem{ID: n.ID, Kind: n.Kind, Method: n.Method, URL: n.URL})
			walk(n.Children)
		}
	}
	walk(tree)
	envs, err := s.api.Environments()
	if err != nil {
		return outcome[*apiListOutput]{}, err
	}
	for _, env := range envs {
		e := apiEnvironment{Name: env.Name, Protected: env.Protected, Variables: env.Variables, Secrets: []apiSecret{}}
		if e.Variables == nil {
			e.Variables = map[string]string{}
		}
		set, _ := s.api.SecretsSet(env.Name)
		for _, name := range env.Secrets {
			e.Secrets = append(e.Secrets, apiSecret{Name: name, Set: set[name]})
		}
		out.Environments = append(out.Environments, e)
	}
	return outcome[*apiListOutput]{Result: out}, nil
}

type apiIDInput struct {
	ID string `json:"id" jsonschema:"the request's id: collection/folder/name"`
}

func (s *Server) apiRequestGet(_ context.Context, in apiIDInput) (outcome[*apiclient.Request], error) {
	r, err := s.api.Request(in.ID)
	if err != nil {
		return outcome[*apiclient.Request]{}, err
	}
	return outcome[*apiclient.Request]{Result: r}, nil
}

type apiRoutesOutput struct {
	Routes    []goroutes.Route `json:"routes"`
	Listen    []string         `json:"listen" jsonschema:"addresses the code listens on, as written"`
	Files     int              `json:"files" jsonschema:"Go files read"`
	Truncated bool             `json:"truncated,omitempty" jsonschema:"more routes were found than are listed"`
}

func (s *Server) apiRoutes(context.Context, struct{}) (outcome[*apiRoutesOutput], error) {
	found, err := goroutes.Discover(s.root)
	if err != nil {
		return outcome[*apiRoutesOutput]{}, err
	}
	out := &apiRoutesOutput{Routes: found.Routes, Listen: found.Listen, Files: found.Files}
	if out.Routes == nil {
		out.Routes = []goroutes.Route{}
	}
	if out.Listen == nil {
		out.Listen = []string{}
	}
	if len(out.Routes) > apiRouteLimit {
		out.Routes, out.Truncated = out.Routes[:apiRouteLimit], true
	}
	return outcome[*apiRoutesOutput]{Result: out}, nil
}

type apiHistoryInput struct {
	Limit int `json:"limit,omitempty" jsonschema:"how many of the latest entries; 50 if not given, 500 at most"`
}

type apiHistoryOutput struct {
	Entries []apiclient.HistoryEntry `json:"entries"`
}

func (s *Server) apiHistory(_ context.Context, in apiHistoryInput) (outcome[*apiHistoryOutput], error) {
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	entries, err := s.api.History(min(limit, 500))
	if err != nil {
		return outcome[*apiHistoryOutput]{}, err
	}
	if entries == nil {
		entries = []apiclient.HistoryEntry{}
	}
	return outcome[*apiHistoryOutput]{Result: &apiHistoryOutput{Entries: entries}}, nil
}

type apiCodeInput struct {
	ID          string `json:"id" jsonschema:"a request's id; with lang gotest also a folder or a collection"`
	Lang        string `json:"lang,omitempty" jsonschema:"go (the default), gotest or curl"`
	Environment string `json:"environment,omitempty" jsonschema:"the environment whose variables are written in"`
}

type apiCodeOutput struct {
	Code string `json:"code"`
}

func (s *Server) apiCode(_ context.Context, in apiCodeInput) (outcome[*apiCodeOutput], error) {
	lang := in.Lang
	if lang == "" {
		lang = apiclient.LangGo
	}
	code, err := s.api.Code(lang, in.ID, in.Environment)
	if err != nil {
		return outcome[*apiCodeOutput]{}, err
	}
	return outcome[*apiCodeOutput]{Result: &apiCodeOutput{Code: code}}, nil
}

// ---- changing

type apiSaveInput struct {
	ID      string            `json:"id" jsonschema:"collection/[folders/]name"`
	Request apiclient.Request `json:"request"`
}

type apiSavedOutput struct {
	ID      string `json:"id"`
	Created bool   `json:"created" jsonschema:"false when an existing one was replaced"`
}

func (s *Server) apiRequestSave(_ context.Context, in apiSaveInput) (outcome[*apiSavedOutput], error) {
	collection, _, nested := strings.Cut(in.ID, "/")
	if !nested {
		return outcome[*apiSavedOutput]{}, fmt.Errorf("the id %q names a collection; a request is collection/name", in.ID)
	}
	if err := apiclient.CheckID(in.ID); err != nil {
		return outcome[*apiSavedOutput]{}, err
	}
	if _, err := s.api.Collection(collection); errors.Is(err, apiclient.ErrNotFound) {
		if err := s.api.CreateCollection(apiclient.Collection{Name: collection}); err != nil {
			return outcome[*apiSavedOutput]{}, err
		}
	}
	_, err := s.api.Request(in.ID)
	created := err != nil
	req := in.Request
	req.Name = "" // the file's name is the request's
	if err := s.api.SaveRequest(in.ID, &req); err != nil {
		return outcome[*apiSavedOutput]{}, err
	}
	return outcome[*apiSavedOutput]{Result: &apiSavedOutput{ID: in.ID, Created: created}}, nil
}

type apiEnvInput struct {
	Name      string            `json:"name"`
	Variables map[string]string `json:"variables,omitempty" jsonschema:"the whole set of variables; not for credentials"`
	Secrets   []string          `json:"secrets,omitempty" jsonschema:"names of secrets to declare; values are set by the user"`
	Protected bool              `json:"protected,omitempty" jsonschema:"mark it protected; cannot be unmarked here"`
}

func (s *Server) apiEnvironmentSave(_ context.Context, in apiEnvInput) (outcome[*apiEnvironment], error) {
	env, err := s.api.Environment(in.Name)
	if err != nil && !errors.Is(err, apiclient.ErrNotFound) {
		return outcome[*apiEnvironment]{}, err
	}
	env.Name = in.Name
	// The mark is the user's way of saying "ask me": only they take it off.
	env.Protected = env.Protected || in.Protected
	env.Variables = in.Variables
	have := map[string]bool{}
	for _, name := range env.Secrets {
		have[name] = true
	}
	for _, name := range in.Secrets {
		if !have[name] {
			have[name] = true
			env.Secrets = append(env.Secrets, name)
		}
	}
	for name := range in.Variables {
		if have[name] {
			return outcome[*apiEnvironment]{}, fmt.Errorf("%q is a secret of %s; it cannot also be a variable, whose value would be shared", name, in.Name)
		}
	}
	if err := s.api.SaveEnvironment(env); err != nil {
		return outcome[*apiEnvironment]{}, err
	}
	out := &apiEnvironment{Name: env.Name, Protected: env.Protected, Variables: env.Variables, Secrets: []apiSecret{}}
	if out.Variables == nil {
		out.Variables = map[string]string{}
	}
	set, _ := s.api.SecretsSet(env.Name)
	for _, name := range env.Secrets {
		out.Secrets = append(out.Secrets, apiSecret{Name: name, Set: set[name]})
	}
	return outcome[*apiEnvironment]{Result: out}, nil
}

type apiImportInput struct {
	Collection string `json:"collection"`
}

func (s *Server) apiRoutesImport(_ context.Context, in apiImportInput) (outcome[*goroutes.Imported], error) {
	found, err := goroutes.Discover(s.root)
	if err != nil {
		return outcome[*goroutes.Imported]{}, err
	}
	done, err := goroutes.Import(s.api, in.Collection, found.Routes, found.Listen)
	if err != nil {
		return outcome[*goroutes.Imported]{}, err
	}
	if done.Created == nil {
		done.Created = []string{}
	}
	return outcome[*goroutes.Imported]{Result: done}, nil
}

// ---- sending

type apiSendInput struct {
	ID            string   `json:"id" jsonschema:"the request's id"`
	Environment   string   `json:"environment,omitempty"`
	MaxEvents     int      `json:"maxEvents,omitempty" jsonschema:"for an answer that is a stream of events: stop after this many (default 20, at most 200)"`
	ListenSeconds int      `json:"listenSeconds,omitempty" jsonschema:"for a stream of events: stop listening after this long (default 10, at most 60)"`
	Messages      []string `json:"messages,omitempty" jsonschema:"for a WebSocket (a request whose address is ws:// or wss://): messages to send after the ones the request has, in order"`
}

// How much of an event stream an agent gets: a stream does not end, and
// a call has to.
const (
	apiEventsDefault, apiEventsMost = 20, 200
	apiListenDefault, apiListenMost = 10, 60
	apiEventLimit                   = 4 << 10
)

type apiSendOutput struct {
	Method     string                  `json:"method"`
	URL        string                  `json:"url" jsonschema:"the address it went to, secrets shown as their names"`
	Status     string                  `json:"status"`
	StatusCode int                     `json:"statusCode"`
	Millis     int64                   `json:"millis"`
	Size       int64                   `json:"size" jsonschema:"bytes of the whole body"`
	Headers    map[string][]string     `json:"headers"`
	Events     []apiclient.Event       `json:"events,omitempty" jsonschema:"the events of a stream, in place of the body; each one's data up to 4 KB"`
	Ended      string                  `json:"ended,omitempty" jsonschema:"why the listening to a stream stopped: closed, time, limit, size"`
	Closed     string                  `json:"closed,omitempty" jsonschema:"the code and reason a WebSocket's other side closed with"`
	Body       string                  `json:"body" jsonschema:"the body when it is text, up to 64 KB"`
	BodyNote   string                  `json:"bodyNote,omitempty" jsonschema:"why the body is missing or incomplete"`
	Passed     bool                    `json:"passed" jsonschema:"whether every check passed"`
	Checks     []apiclient.CheckResult `json:"checks"`
	Kept       []string                `json:"kept" jsonschema:"names of the variables this response filled in"`
	Problems   []string                `json:"problems,omitempty" jsonschema:"values that were to be kept and were not found"`
}

// keptFor returns a copy of what responses kept in an environment.
func (s *Server) keptFor(env string) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.kept[env]))
	for k, v := range s.kept[env] {
		out[k] = v
	}
	return out
}

func (s *Server) apiSend(ctx context.Context, in apiSendInput) (outcome[*apiSendOutput], error) {
	none := outcome[*apiSendOutput]{}
	req, err := s.api.Request(in.ID)
	if err != nil {
		return none, err
	}
	scope, err := s.api.Scope(in.ID, in.Environment, nil)
	if err != nil {
		return none, err
	}
	scope.SetRuntime(s.keptFor(in.Environment))
	sender, err := s.api.NewSender()
	if err != nil {
		return none, err
	}
	// No browser is ever opened for an agent: a token that takes the
	// user signing in has to be there already.
	if _, err := s.api.Authorize(ctx, sender, in.ID, req, scope, apiclient.AuthorizeOptions{}); err != nil {
		return none, err
	}
	prepared, err := s.api.Prepare(in.ID, req, scope)
	if err != nil {
		return none, err
	}
	if len(prepared.Missing) > 0 {
		return none, fmt.Errorf("not sent: nothing defines the variables %s. Define them in an environment, "+
			"or send first the request that keeps them from its response", strings.Join(prepared.Missing, ", "))
	}
	if len(in.Messages) > 0 && !prepared.WebSocket {
		return none, fmt.Errorf("messages go on a WebSocket, and %s is not one: its address is not ws:// or wss://", in.ID)
	}
	prepared.Messages = append(prepared.Messages, in.Messages...)
	stream := prepared.Stream
	if in.MaxEvents > 0 {
		stream.MaxEvents = in.MaxEvents
	}
	if in.ListenSeconds > 0 {
		stream.Listen = time.Duration(in.ListenSeconds) * time.Second
	}
	if stream.MaxEvents <= 0 {
		stream.MaxEvents = apiEventsDefault
	}
	if stream.Listen <= 0 {
		stream.Listen = apiListenDefault * time.Second
	}
	stream.MaxEvents = min(stream.MaxEvents, apiEventsMost)
	stream.Listen = min(stream.Listen, apiListenMost*time.Second)
	res, sendErr := sender.SendStream(ctx, prepared, stream)
	// The history is a convenience; a send does not fail for it.
	_ = s.api.Record(in.ID, scope, prepared, res, sendErr)
	if sendErr != nil {
		return none, fmt.Errorf("%s", prepared.Redact(scope, sendErr))
	}

	values, problems := apiclient.Extracted(req, res)
	kept := make([]string, 0, len(values))
	if len(values) > 0 {
		s.mu.Lock()
		if s.kept[in.Environment] == nil {
			s.kept[in.Environment] = map[string]string{}
		}
		for name, value := range values {
			s.kept[in.Environment][name] = value
			kept = append(kept, name)
		}
		s.mu.Unlock()
		sort.Strings(kept)
		// What was just kept is hidden in this very answer too.
		scope.SetRuntime(values)
	}

	out := &apiSendOutput{Method: prepared.Method, URL: prepared.DisplayURL, Status: res.Status, StatusCode: res.StatusCode,
		Millis: res.Duration.Milliseconds(), Size: res.Size, Headers: map[string][]string{},
		Checks: s.api.Check(req, res, scope), Kept: kept, Problems: problems}
	out.Passed = apiclient.Passed(out.Checks)
	for name, list := range res.Header {
		for _, value := range list {
			out.Headers[name] = append(out.Headers[name], scope.Redact(value))
		}
	}
	out.Ended, out.Closed = res.Ended, scope.Redact(res.Closed)
	for _, e := range res.Events {
		if len(e.Data) > apiEventLimit {
			e.Data = strings.ToValidUTF8(e.Data[:apiEventLimit], "") + "…"
		}
		e.Data, e.ID, e.Type = scope.Redact(e.Data), scope.Redact(e.ID), scope.Redact(e.Type)
		out.Events = append(out.Events, e)
	}
	switch kind := apiclient.Kind(res.ContentType(), res.Body); {
	case len(res.Body) == 0:
	case len(res.Events) > 0:
		// The events are the body, already cut into its parts.
	case kind == "image" || kind == "binary":
		out.BodyNote = "the body is not text (" + res.ContentType() + ") and is not included"
	default:
		body := res.Body
		if len(body) > apiBodyLimit {
			body = body[:apiBodyLimit]
			out.BodyNote = fmt.Sprintf("only the first %d bytes of %d are included", apiBodyLimit, res.Size)
		}
		out.Body = scope.Redact(strings.ToValidUTF8(string(body), "�"))
	}
	return outcome[*apiSendOutput]{Result: out, Failed: !out.Passed}, nil
}

type apiRunInput struct {
	Target        string `json:"target" jsonschema:"a collection, a folder or a request"`
	Environment   string `json:"environment,omitempty"`
	StopOnFailure bool   `json:"stopOnFailure,omitempty"`
}

func (s *Server) apiRun(ctx context.Context, in apiRunInput) (outcome[*apiclient.RunReport], error) {
	// A run that reaches here was let through the gate, which asks for a
	// protected environment whatever the policy: that was the consent
	// AllowWrites stands for.
	report, err := s.api.Run(ctx, in.Target, apiclient.RunOptions{Environment: in.Environment,
		StopOnFailure: in.StopOnFailure, AllowWrites: true}, nil)
	if err != nil {
		return outcome[*apiclient.RunReport]{}, err
	}
	if report.Items == nil {
		report.Items = []apiclient.RunItem{}
	}
	return outcome[*apiclient.RunReport]{Result: report, Failed: !report.Passed}, nil
}

// ---- other tools' formats

// apiExportLimit bounds what an export returns in one answer.
const apiExportLimit = 1 << 20

type apiExportInput struct {
	Collection string `json:"collection"`
	Format     string `json:"format,omitempty" jsonschema:"pudim (the default), postman, openapi, insomnia, bruno or curl"`
}

type apiExportFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type apiExportOutput struct {
	Files []apiExportFile `json:"files"`
	Notes []string        `json:"notes"`
}

func (s *Server) apiExport(_ context.Context, in apiExportInput) (outcome[*apiExportOutput], error) {
	format := in.Format
	if format == "" {
		format = apiexchange.Pudim
	}
	files, notes, err := apiexchange.Export(s.api, in.Collection, format)
	if err != nil {
		return outcome[*apiExportOutput]{}, err
	}
	out := &apiExportOutput{Files: []apiExportFile{}, Notes: notes}
	if out.Notes == nil {
		out.Notes = []string{}
	}
	total := 0
	for _, f := range files {
		if total += len(f.Data); total > apiExportLimit {
			return outcome[*apiExportOutput]{}, fmt.Errorf("the export is larger than %d KB; the user can write it to a file with: pudim api export", apiExportLimit>>10)
		}
		out.Files = append(out.Files, apiExportFile{Name: f.Name, Content: string(f.Data)})
	}
	return outcome[*apiExportOutput]{Result: out}, nil
}

type apiImportFileInput struct {
	Path       string `json:"path,omitempty" jsonschema:"a file, or a Bruno folder, inside the project"`
	Text       string `json:"text,omitempty" jsonschema:"the content itself instead of a path, such as a curl command"`
	Format     string `json:"format,omitempty" jsonschema:"curl, postman, openapi, insomnia, bruno or pudim; found out when not given"`
	Collection string `json:"collection,omitempty" jsonschema:"the collection's name; the file's own when not given"`
	Merge      bool   `json:"merge,omitempty" jsonschema:"add to the collection if it exists"`
}

func (s *Server) apiImportFile(_ context.Context, in apiImportFileInput) (outcome[*apiexchange.Report], error) {
	none := outcome[*apiexchange.Report]{}
	var (
		bundle *apiexchange.Bundle
		err    error
	)
	switch {
	case (in.Path == "") == (in.Text == ""):
		return none, errors.New("give either path or text")
	case in.Text != "":
		bundle, err = apiexchange.Parse([]byte(in.Text), in.Format)
	default:
		var path string
		if path, err = s.resolve(in.Path); err != nil {
			return none, err
		}
		// The same rule as for what a request may upload: an import
		// puts a file's content where the reading tools show it.
		rel, _ := filepath.Rel(s.root, path)
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			if strings.HasPrefix(part, ".") && part != "." {
				return none, fmt.Errorf("%s is hidden, and hidden files are not imported on an agent's behalf", in.Path)
			}
		}
		bundle, err = apiexchange.Read(path, in.Format)
	}
	if err != nil {
		return none, err
	}
	report, err := apiexchange.Import(s.api, bundle, apiexchange.Options{Collection: in.Collection, Merge: in.Merge})
	if err != nil {
		return none, err
	}
	return outcome[*apiexchange.Report]{Result: report}, nil
}
