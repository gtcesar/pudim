package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// CodeAction is something the server offers to do at a place in a file:
// fix a diagnostic, fill in a struct literal, extract a variable.
type CodeAction struct {
	Title string `json:"title"`
	// Kind is the protocol's category: "quickfix", "refactor.extract...",
	// "source.organizeImports" and so on.
	Kind string `json:"kind"`

	raw     json.RawMessage
	edit    json.RawMessage
	hasData bool
}

// rank orders actions the way a person wants them: fixes for what is
// wrong first, then rewrites of what is there, then file-wide chores.
func (a CodeAction) rank() int {
	switch {
	case strings.HasPrefix(a.Kind, "quickfix"):
		return 0
	case strings.HasPrefix(a.Kind, "refactor"):
		return 1
	}
	return 2
}

// CodeActions returns what can be done in rng, given the diagnostics the
// server published there (pass those that overlap rng; none is fine).
//
// Only actions that change code are returned. The server also offers ones
// that open a browser or a new view ("Browse documentation", "Show
// assembly"), which this editor has nowhere to show, and ones that create
// files, which Edits refuses.
func (c *Client) CodeActions(ctx context.Context, path string, rng Range, diags []Diagnostic) ([]CodeAction, error) {
	context := make([]json.RawMessage, 0, len(diags))
	for _, d := range diags {
		if len(d.Raw) > 0 {
			context = append(context, d.Raw)
		}
	}
	var raws []json.RawMessage
	err := c.Call(ctx, "textDocument/codeAction", map[string]any{
		"textDocument": map[string]any{"uri": FileURI(path)},
		"range":        rng,
		"context":      map[string]any{"diagnostics": context},
	}, &raws)
	if err != nil {
		return nil, err
	}
	var out []CodeAction
	for _, raw := range raws {
		var a struct {
			Title    string          `json:"title"`
			Kind     string          `json:"kind"`
			Edit     json.RawMessage `json:"edit"`
			Data     json.RawMessage `json:"data"`
			Disabled json.RawMessage `json:"disabled"`
		}
		if json.Unmarshal(raw, &a) != nil || a.Title == "" || len(a.Disabled) > 0 {
			continue
		}
		hasEdit := len(a.Edit) > 0 && string(a.Edit) != "null"
		hasData := len(a.Data) > 0 && string(a.Data) != "null"
		if !hasEdit && !hasData {
			continue // a command with nothing to apply here
		}
		out = append(out, CodeAction{Title: a.Title, Kind: a.Kind, raw: raw, edit: a.Edit, hasData: hasData && !hasEdit})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].rank() < out[j].rank() })
	return out, nil
}

// Edits returns the changes an action makes, asking the server for them
// if the action came without. Nothing is applied.
func (c *Client) Edits(ctx context.Context, a CodeAction) ([]FileEdit, error) {
	edit := a.edit
	if a.hasData {
		var resolved struct {
			Edit json.RawMessage `json:"edit"`
		}
		if err := c.Call(ctx, "codeAction/resolve", a.raw, &resolved); err != nil {
			return nil, err
		}
		edit = resolved.Edit
	}
	edits, err := parseWorkspaceEdit(edit)
	if err != nil {
		return nil, err
	}
	if len(edits) == 0 {
		return nil, errors.New("lsp: the server offered this action but gave no change for it")
	}
	return edits, nil
}

// Overlapping returns the diagnostics that touch rng. A diagnostic and a
// cursor (an empty range) on the same spot count as touching.
func Overlapping(diags []Diagnostic, rng Range) []Diagnostic {
	before := func(a, b Position) bool {
		return a.Line < b.Line || a.Line == b.Line && a.Character < b.Character
	}
	var out []Diagnostic
	for _, d := range diags {
		if !before(rng.End, d.Range.Start) && !before(d.Range.End, rng.Start) {
			out = append(out, d)
		}
	}
	return out
}

// PlanActions is the one-shot form for the command line: it starts a
// server, waits for its diagnostics of the file, lists the actions at a
// 1-based line and byte column, and, when apply is not empty, plans the
// one with that title. The plan is not written.
func PlanActions(ctx context.Context, root, file string, line, column int, apply string) ([]CodeAction, []Rewrite, error) {
	file, err := filepath.Abs(file)
	if err != nil {
		return nil, nil, err
	}
	if real, err := filepath.EvalSymlinks(file); err == nil {
		file = real
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, nil, err
	}
	pos, err := PositionAt(string(data), line, column)
	if err != nil {
		return nil, nil, err
	}
	published := make(chan []Diagnostic, 8)
	c, err := Start(ctx, root, Options{OnDiagnostics: func(p string, d []Diagnostic) {
		if p == file {
			select {
			case published <- d:
			default:
			}
		}
	}})
	if err != nil {
		return nil, nil, err
	}
	defer c.Close()
	if err := c.DidOpen(file, string(data)); err != nil {
		return nil, nil, err
	}
	// Fixes hang off diagnostics, which arrive on their own schedule.
	// Wait for a set that mentions this spot, or for things to go quiet.
	rng := Range{Start: pos, End: pos}
	var diags []Diagnostic
	quiet := time.NewTimer(4 * time.Second)
	defer quiet.Stop()
wait:
	for {
		select {
		case d := <-published:
			if diags = Overlapping(d, rng); len(diags) > 0 {
				break wait
			}
		case <-quiet.C:
			break wait
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	actions, err := c.CodeActions(ctx, file, rng, diags)
	if err != nil || apply == "" {
		return actions, nil, err
	}
	for _, a := range actions {
		if a.Title == apply {
			edits, err := c.Edits(ctx, a)
			if err != nil {
				return actions, nil, err
			}
			plan, err := PlanRewrites(root, edits, nil)
			return actions, plan, err
		}
	}
	return actions, nil, errors.New("lsp: no action with that title here; list them first")
}
