package apiclient

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// RunOptions say how a collection is run.
type RunOptions struct {
	Environment string
	// Vars are variables given for this run; they win over the
	// environment's.
	Vars map[string]string
	// StopOnFailure ends the run at the first request that fails.
	StopOnFailure bool
	// AllowWrites lets requests that change things go to a protected
	// environment. Without it such a run is refused before anything is
	// sent.
	AllowWrites bool
}

// RunItem is how one request of a run went.
type RunItem struct {
	ID     string `json:"id"`
	Method string `json:"method"`
	// URL has the secrets' names in place of their values.
	URL        string `json:"url"`
	StatusCode int    `json:"statusCode,omitempty"`
	Millis     int64  `json:"millis"`
	Size       int64  `json:"size,omitempty"`
	Passed     bool   `json:"passed"`
	// Error is set when the request got no response or could not be
	// built.
	Error  string        `json:"error,omitempty"`
	Checks []CheckResult `json:"checks,omitempty"`
	// Set names the variables the response filled in; Problems the ones
	// it should have and did not.
	Set      []string `json:"set,omitempty"`
	Problems []string `json:"problems,omitempty"`
}

// RunReport is a whole run.
type RunReport struct {
	Target       string    `json:"target"`
	Environment  string    `json:"environment,omitempty"`
	Started      time.Time `json:"started"`
	Millis       int64     `json:"millis"`
	Requests     int       `json:"requests"`
	Failed       int       `json:"failed"`
	ChecksPassed int       `json:"checksPassed"`
	ChecksFailed int       `json:"checksFailed"`
	// Stopped is set when the run ended early: cancelled, or at the
	// first failure when that was asked for.
	Stopped bool      `json:"stopped,omitempty"`
	Passed  bool      `json:"passed"`
	Items   []RunItem `json:"items"`
}

// ErrProtected is returned for a run that would change things in a
// protected environment without having been allowed to.
var ErrProtected = errors.New("apiclient: the environment is protected")

// Plan lists the requests a run of target would send, in order. target
// is a collection, a folder or a single request.
func (s *Store) Plan(target string) ([]string, error) {
	if _, err := s.dir(target); err != nil {
		return nil, err
	}
	if strings.Contains(target, "/") {
		if _, err := s.Request(target); err == nil {
			return []string{target}, nil
		}
	}
	ids, err := s.RequestIDs(target)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("apiclient: there are no requests in %q: %w", target, ErrNotFound)
	}
	return ids, nil
}

// Run sends the requests of target one after the other, in tree order
// (folders first, then by name), checking each response. Values a
// request extracts are variables for the ones after it; they live for
// the run only. onItem, if not nil, is called as each request finishes.
//
// Every request sent goes to the history, like one sent by hand.
func (s *Store) Run(ctx context.Context, target string, opt RunOptions, onItem func(RunItem)) (*RunReport, error) {
	ids, err := s.Plan(target)
	if err != nil {
		return nil, err
	}
	if opt.Environment != "" {
		env, err := s.Environment(opt.Environment)
		if err != nil {
			return nil, err
		}
		if env.Protected && !opt.AllowWrites {
			// Decided before the first request: half a run is worse
			// than none.
			for _, id := range ids {
				if r, err := s.Request(id); err == nil && !(&Prepared{Method: strings.ToUpper(r.Method)}).ReadOnly() {
					return nil, fmt.Errorf("%w: %s would send %s to %s", ErrProtected, id, strings.ToUpper(r.Method), opt.Environment)
				}
			}
		}
	}
	sender, err := s.NewSender()
	if err != nil {
		return nil, err
	}

	report := &RunReport{Target: target, Environment: opt.Environment, Started: time.Now().UTC().Truncate(time.Second), Passed: true}
	start := time.Now()
	runtime := map[string]string{}
	for _, id := range ids {
		if ctx.Err() != nil {
			report.Stopped = true
			break
		}
		item := s.runOne(ctx, sender, id, opt, runtime)
		report.Items = append(report.Items, item)
		report.Requests++
		for _, c := range item.Checks {
			if c.Passed {
				report.ChecksPassed++
			} else {
				report.ChecksFailed++
			}
		}
		if !item.Passed {
			report.Failed++
			report.Passed = false
		}
		if onItem != nil {
			onItem(item)
		}
		if !item.Passed && opt.StopOnFailure {
			report.Stopped = report.Requests < len(ids)
			break
		}
	}
	if report.Stopped {
		report.Passed = false
	}
	report.Millis = time.Since(start).Milliseconds()
	return report, nil
}

func (s *Store) runOne(ctx context.Context, sender *Sender, id string, opt RunOptions, runtime map[string]string) RunItem {
	item := RunItem{ID: id}
	req, err := s.Request(id)
	if err != nil {
		item.Error = err.Error()
		return item
	}
	item.Method, item.URL = strings.ToUpper(req.Method), req.URL
	scope, err := s.Scope(id, opt.Environment, opt.Vars)
	if err != nil {
		item.Error = err.Error()
		return item
	}
	scope.SetRuntime(runtime)
	// A run never opens a browser: a token that needs one has to be
	// there already.
	if _, err := s.Authorize(ctx, sender, id, req, scope, AuthorizeOptions{}); err != nil {
		item.Error = err.Error()
		return item
	}
	prepared, err := s.Prepare(id, req, scope)
	if err != nil {
		item.Error = err.Error()
		return item
	}
	item.URL = prepared.DisplayURL
	if len(prepared.Missing) > 0 {
		item.Error = "undefined variables: " + strings.Join(prepared.Missing, ", ")
		return item
	}
	res, err := sender.Send(ctx, prepared)
	// The history is a convenience; a run does not fail for it.
	_ = s.Record(id, scope, prepared, res, err)
	if err != nil {
		item.Error = prepared.Redact(scope, err)
		return item
	}
	item.StatusCode, item.Millis, item.Size = res.StatusCode, res.Duration.Milliseconds(), res.Size
	item.Checks = s.Check(req, res, scope)
	item.Passed = Passed(item.Checks)
	values, problems := Extracted(req, res)
	for _, name := range sortedKeys(values) {
		runtime[name] = values[name]
		item.Set = append(item.Set, name)
	}
	item.Problems = problems
	return item
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// JUnit writes the report in the XML that CI systems read: one test
// case per request, failed with the checks that did not pass.
func (r *RunReport) JUnit() ([]byte, error) {
	type failure struct {
		Message string `xml:"message,attr"`
		Text    string `xml:",chardata"`
	}
	type testcase struct {
		Name      string   `xml:"name,attr"`
		Classname string   `xml:"classname,attr"`
		Time      string   `xml:"time,attr"`
		Failure   *failure `xml:"failure,omitempty"`
	}
	type testsuite struct {
		XMLName   xml.Name   `xml:"testsuite"`
		Name      string     `xml:"name,attr"`
		Tests     int        `xml:"tests,attr"`
		Failures  int        `xml:"failures,attr"`
		Time      string     `xml:"time,attr"`
		Timestamp string     `xml:"timestamp,attr"`
		Cases     []testcase `xml:"testcase"`
	}
	seconds := func(ms int64) string { return fmt.Sprintf("%.3f", float64(ms)/1000) }
	suite := testsuite{Name: r.Target, Tests: len(r.Items), Failures: r.Failed, Time: seconds(r.Millis),
		Timestamp: r.Started.Format("2006-01-02T15:04:05")}
	for _, item := range r.Items {
		class := item.ID
		if i := strings.LastIndex(class, "/"); i >= 0 {
			class = class[:i]
		}
		tc := testcase{Name: item.ID[strings.LastIndex(item.ID, "/")+1:], Classname: strings.ReplaceAll(class, "/", "."), Time: seconds(item.Millis)}
		if !item.Passed {
			var lines []string
			if item.Error != "" {
				lines = append(lines, item.Error)
			}
			for _, c := range item.Checks {
				if !c.Passed {
					lines = append(lines, c.Name+": "+c.Message)
				}
			}
			tc.Failure = &failure{Message: lines[0], Text: fmt.Sprintf("%s %s\n%s", item.Method, item.URL, strings.Join(lines, "\n"))}
		}
		suite.Cases = append(suite.Cases, tc)
	}
	out, err := xml.MarshalIndent(suite, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), append(out, '\n')...), nil
}
