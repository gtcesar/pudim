package apiclient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// What a check or an extraction looks at.
const (
	SourceStatus = "status" // the status code
	SourceTime   = "time"   // milliseconds until the response was read
	SourceSize   = "size"   // bytes of the body
	SourceHeader = "header" // a response header, named by Target
	SourceBody   = "body"   // the body as text
	SourceJSON   = "json"   // a value in a JSON body, found by Target
)

// How a check compares.
const (
	OpEquals      = "equals"
	OpNotEquals   = "notEquals"
	OpContains    = "contains"
	OpNotContains = "notContains"
	OpMatches     = "matches" // a regular expression
	OpLess        = "lessThan"
	OpGreater     = "greaterThan"
	OpExists      = "exists"
	OpNotExists   = "notExists"
	OpSchema      = "schema" // the JSON validates against the schema in the file Value names
)

// Sources and Ops list the above in the order a front end offers them.
var (
	Sources = []string{SourceStatus, SourceJSON, SourceHeader, SourceBody, SourceTime, SourceSize}
	Ops     = []string{OpEquals, OpNotEquals, OpContains, OpNotContains, OpMatches, OpLess, OpGreater, OpExists, OpNotExists, OpSchema}
)

// Check is one thing a response has to satisfy. Checks are data, not
// code: there is no script to run, so a request file from somebody else
// can be read at a glance and cannot do anything but compare.
type Check struct {
	Source string `json:"source"`
	// Target is the header's name, or the path of the JSON value:
	// "data.items[0].name". Empty for the whole JSON document.
	Target string `json:"target,omitempty"`
	Op     string `json:"op"`
	// Value is what to compare with; variables are replaced. For
	// OpSchema it is the schema's file, relative to the project.
	Value    string `json:"value,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// Extract copies a value of the response into a variable, for the
// requests that come after: a login's token, a created record's id.
type Extract struct {
	Variable string `json:"variable"`
	Source   string `json:"source"`
	Target   string `json:"target,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// CheckResult is how one check went.
type CheckResult struct {
	// Name says what was checked, in words: "status equals 200".
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	// Message says why it failed.
	Message string `json:"message,omitempty"`
	// Implied marks the check a request gets when it has none on the
	// status: that the answer is below 400.
	Implied bool `json:"implied,omitempty"`
}

func (c Check) name() string {
	what := c.Source
	if c.Target != "" {
		what += " " + c.Target
	}
	switch c.Op {
	case OpExists:
		return what + " exists"
	case OpNotExists:
		return what + " does not exist"
	case OpSchema:
		return what + " matches the schema " + c.Value
	}
	words := map[string]string{OpEquals: "equals", OpNotEquals: "is not", OpContains: "contains",
		OpNotContains: "does not contain", OpMatches: "matches", OpLess: "is less than", OpGreater: "is greater than"}
	return what + " " + words[c.Op] + " " + c.Value
}

func (c Check) validate() error {
	if !contains(Sources, c.Source) {
		return fmt.Errorf("apiclient: a check looks at %q, which is not one of %s", c.Source, strings.Join(Sources, ", "))
	}
	if !contains(Ops, c.Op) {
		return fmt.Errorf("apiclient: a check compares with %q, which is not one of %s", c.Op, strings.Join(Ops, ", "))
	}
	if c.Source == SourceHeader && c.Target == "" {
		return fmt.Errorf("apiclient: a check on a header needs the header's name")
	}
	if c.Op == OpSchema && c.Source != SourceJSON && c.Source != SourceBody {
		return fmt.Errorf("apiclient: only the body can be checked against a schema")
	}
	return nil
}

func (e Extract) validate() error {
	if err := checkVarName(e.Variable); err != nil {
		return err
	}
	if !contains(Sources, e.Source) {
		return fmt.Errorf("apiclient: an extraction reads %q, which is not one of %s", e.Source, strings.Join(Sources, ", "))
	}
	if e.Source == SourceHeader && e.Target == "" {
		return fmt.Errorf("apiclient: an extraction from a header needs the header's name")
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// read finds what a check or an extraction looks at. found is false for
// a header or a JSON value that is not there.
func read(res *Response, source, target string) (value string, found bool, err error) {
	switch source {
	case SourceStatus:
		return strconv.Itoa(res.StatusCode), true, nil
	case SourceTime:
		return strconv.FormatInt(res.Duration.Milliseconds(), 10), true, nil
	case SourceSize:
		return strconv.FormatInt(res.Size, 10), true, nil
	case SourceHeader:
		values := res.Header.Values(target)
		return strings.Join(values, ", "), len(values) > 0, nil
	case SourceBody:
		return string(res.Body), true, nil
	case SourceJSON:
		var doc any
		dec := json.NewDecoder(bytes.NewReader(res.jsonBody()))
		dec.UseNumber() // 1.50 stays 1.50, and a long id keeps its digits
		if err := dec.Decode(&doc); err != nil {
			return "", false, fmt.Errorf("the body is not JSON")
		}
		v, ok, err := jsonAt(doc, target)
		if err != nil || !ok {
			return "", false, err
		}
		return jsonText(v), true, nil
	}
	return "", false, fmt.Errorf("unknown source %q", source)
}

// jsonText is a JSON value as a check compares it: a string without its
// quotes, anything else as JSON writes it.
func jsonText(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case nil:
		return "null"
	}
	out, _ := json.Marshal(v)
	return string(out)
}

// splitPath reads a path such as data.items[0].name or ["odd.key"][2]
// into its steps: a string for a key, an int for a position. A leading
// "$" or "$." is accepted and means nothing.
func splitPath(path string) ([]any, error) {
	path = strings.TrimPrefix(strings.TrimSpace(path), "$")
	var steps []any
	for path != "" {
		switch {
		case path[0] == '.':
			path = path[1:]
			if path == "" {
				return nil, fmt.Errorf("the path ends in a dot")
			}
		case path[0] == '[':
			end := strings.IndexByte(path, ']')
			if end < 0 {
				return nil, fmt.Errorf("a [ in the path is not closed")
			}
			inside := path[1:end]
			path = path[end+1:]
			if len(inside) >= 2 && (inside[0] == '"' || inside[0] == '\'') && inside[len(inside)-1] == inside[0] {
				steps = append(steps, inside[1:len(inside)-1])
				continue
			}
			i, err := strconv.Atoi(inside)
			if err != nil {
				return nil, fmt.Errorf("[%s] in the path is not a position", inside)
			}
			steps = append(steps, i)
		default:
			end := strings.IndexAny(path, ".[")
			if end < 0 {
				end = len(path)
			}
			steps = append(steps, path[:end])
			path = path[end:]
		}
	}
	return steps, nil
}

// jsonAt finds the value at a path. A negative position counts from the
// end, and length after an array is its number of elements.
func jsonAt(doc any, path string) (any, bool, error) {
	steps, err := splitPath(path)
	if err != nil {
		return nil, false, err
	}
	cur := doc
	for _, step := range steps {
		switch v := cur.(type) {
		case map[string]any:
			key, isKey := step.(string)
			next, ok := v[key]
			if !isKey || !ok {
				return nil, false, nil
			}
			cur = next
		case []any:
			i, isPos := step.(int)
			if !isPos {
				if step != "length" {
					return nil, false, nil
				}
				cur = json.Number(strconv.Itoa(len(v)))
				continue
			}
			if i < 0 {
				i += len(v) // [-1] is the last
			}
			if i < 0 || i >= len(v) {
				return nil, false, nil
			}
			cur = v[i]
		default:
			return nil, false, nil
		}
	}
	return cur, true, nil
}

// short keeps a value quoted in a message to a line.
func short(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}

// Check evaluates a request's checks against a response. A request with
// no check on the status gets one: that the answer is below 400, so that
// a request nobody wrote checks for still fails on an error.
//
// sc fills in the variables in the values compared with and hides
// secrets in the messages; it may be nil.
func (s *Store) Check(r *Request, res *Response, sc *Scope) []CheckResult {
	if sc == nil {
		sc = &Scope{values: map[string]string{}, secret: map[string]bool{}}
	}
	var out []CheckResult
	onStatus := false
	for _, c := range r.Tests {
		if c.Disabled {
			continue
		}
		onStatus = onStatus || c.Source == SourceStatus
		want := sc.expand(c.Value, map[string]bool{})
		result := CheckResult{Name: sc.Redact(Check{Source: c.Source, Target: c.Target, Op: c.Op, Value: want}.name())}
		if err := s.evaluate(c, want, res); err != nil {
			result.Message = sc.Redact(err.Error())
		} else {
			result.Passed = true
		}
		out = append(out, result)
	}
	if !onStatus {
		implied := CheckResult{Name: "status is below 400", Passed: res.StatusCode < 400, Implied: true}
		if !implied.Passed {
			implied.Message = "got " + res.Status
		}
		out = append([]CheckResult{implied}, out...)
	}
	// GraphQL answers 200 to a query that failed and says so in the
	// body, so a status check alone would pass it.
	if r.Body != nil && r.Body.Type == BodyGraphQL && !onErrors(r.Tests) {
		if message, failed := graphQLErrors(res.Body); failed {
			out = append(out, CheckResult{Name: "no GraphQL errors", Message: sc.Redact("got " + short(message)), Implied: true})
		} else {
			out = append(out, CheckResult{Name: "no GraphQL errors", Passed: true, Implied: true})
		}
	}
	return out
}

// Passed reports whether every check did.
func Passed(results []CheckResult) bool {
	for _, r := range results {
		if !r.Passed {
			return false
		}
	}
	return true
}

func (s *Store) evaluate(c Check, want string, res *Response) error {
	if err := c.validate(); err != nil {
		return err
	}
	if c.Op == OpSchema {
		return s.matchSchema(c, want, res)
	}
	got, found, err := read(res, c.Source, c.Target)
	if err != nil {
		return err
	}
	switch c.Op {
	case OpExists:
		if !found {
			return fmt.Errorf("it is not there")
		}
		return nil
	case OpNotExists:
		if found {
			return fmt.Errorf("it is there: %s", short(got))
		}
		return nil
	}
	if !found {
		return fmt.Errorf("it is not there")
	}
	switch c.Op {
	case OpEquals:
		if got != want {
			return fmt.Errorf("got %s", short(got))
		}
	case OpNotEquals:
		if got == want {
			return fmt.Errorf("it is exactly that")
		}
	case OpContains:
		if !strings.Contains(got, want) {
			return fmt.Errorf("got %s", short(got))
		}
	case OpNotContains:
		if strings.Contains(got, want) {
			return fmt.Errorf("got %s", short(got))
		}
	case OpMatches:
		re, err := regexp.Compile(want)
		if err != nil {
			return fmt.Errorf("the expression is not valid: %v", err)
		}
		if !re.MatchString(got) {
			return fmt.Errorf("got %s", short(got))
		}
	case OpLess, OpGreater:
		g, err1 := strconv.ParseFloat(got, 64)
		w, err2 := strconv.ParseFloat(want, 64)
		if err1 != nil || err2 != nil {
			return fmt.Errorf("%s and %s are not both numbers", short(got), short(want))
		}
		if c.Op == OpLess && !(g < w) || c.Op == OpGreater && !(g > w) {
			return fmt.Errorf("got %s", short(got))
		}
	}
	return nil
}

// matchSchema validates the body, or the part of it Target names,
// against a JSON Schema kept in the project (draft-07 or 2020-12).
func (s *Store) matchSchema(c Check, file string, res *Response) error {
	data, _, err := s.readProjectFile(file)
	if err != nil {
		return err
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(data, &schema); err != nil {
		return fmt.Errorf("%s is not a JSON Schema: %v", file, err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return fmt.Errorf("%s is not a usable JSON Schema: %v", file, err)
	}
	var doc any
	if err := json.Unmarshal(res.Body, &doc); err != nil {
		return fmt.Errorf("the body is not JSON")
	}
	if c.Source == SourceJSON && c.Target != "" {
		// The validator wants plain decoded values, not json.Number.
		part, found, err := jsonAt(doc, c.Target)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("it is not there")
		}
		doc = part
	}
	if err := resolved.Validate(doc); err != nil {
		return fmt.Errorf("%s", short(err.Error()))
	}
	return nil
}

// Extracted reads the values a request copies out of its response.
// problems names the extractions that found nothing.
func Extracted(r *Request, res *Response) (values map[string]string, problems []string) {
	values = map[string]string{}
	for _, e := range r.Extract {
		if e.Disabled {
			continue
		}
		if err := e.validate(); err != nil {
			problems = append(problems, err.Error())
			continue
		}
		got, found, err := read(res, e.Source, e.Target)
		what := strings.TrimSpace(e.Source + " " + e.Target)
		switch {
		case err != nil:
			problems = append(problems, fmt.Sprintf("%s was not set: %v", e.Variable, err))
		case !found:
			problems = append(problems, fmt.Sprintf("%s was not set: %s is not in the response", e.Variable, what))
		default:
			values[e.Variable] = got
		}
	}
	return values, problems
}
