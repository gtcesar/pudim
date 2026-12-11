package lsp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const actionSrc = "package main\n\nimport \"os\"\n\ntype P struct{ A, B int }\n\nfunc f() int {\n\ty = 2\n\t_ = P{}\n\treturn 0\n}\n\nfunc main() { f() }\n"

func titles(actions []CodeAction) string {
	var out []string
	for _, a := range actions {
		out = append(out, a.Kind+": "+a.Title)
	}
	return strings.Join(out, " | ")
}

func TestCodeActions(t *testing.T) {
	c, path, published := startWith(t, actionSrc)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	diags := awaitDiagnostics(t, published, "undefined y", func(d []Diagnostic) bool {
		for _, x := range d {
			if strings.Contains(x.Message, "undefined: y") {
				return true
			}
		}
		return false
	})

	// On the undefined name: the quick fix comes first, and only actions
	// that change code are listed.
	at := Range{Start: Position{7, 1}, End: Position{7, 1}}
	here := Overlapping(diags, at)
	if len(here) != 1 || len(here[0].Raw) == 0 {
		t.Fatalf("Overlapping = %+v", here)
	}
	actions, err := c.CodeActions(ctx, path, at, here)
	if err != nil || len(actions) == 0 || actions[0].Title != "Create variable y" || actions[0].Kind != "quickfix" {
		t.Fatalf("CodeActions = %s, %v", titles(actions), err)
	}
	for _, a := range actions {
		if strings.HasPrefix(a.Title, "Browse") || strings.Contains(a.Title, "assembly") {
			t.Errorf("an action that changes no code is listed: %s", a.Title)
		}
	}
	// This one arrives without its edit and has to be resolved.
	edits, err := c.Edits(ctx, actions[0])
	if err != nil || len(edits) != 1 || edits[0].Path != path {
		t.Fatalf("Edits = %+v, %v", edits, err)
	}
	plan, err := PlanRewrites(filepath.Dir(path), edits, func(string) (string, bool) { return actionSrc, true })
	if err != nil || len(plan) != 1 || !strings.Contains(plan[0].Text, "y := ") {
		t.Errorf("plan = %+v, %v", plan, err)
	}

	// With no diagnostic, on a struct literal: a rewrite is offered, and
	// organizing imports comes with its edit already attached.
	lit := Range{Start: Position{8, 5}, End: Position{8, 8}}
	actions, err = c.CodeActions(ctx, path, lit, nil)
	if err != nil {
		t.Fatal(err)
	}
	var fill, organize *CodeAction
	for i := range actions {
		switch {
		case actions[i].Title == "Fill P":
			fill = &actions[i]
		case actions[i].Kind == "source.organizeImports":
			organize = &actions[i]
		}
	}
	if fill == nil || organize == nil {
		t.Fatalf("actions on the literal: %s", titles(actions))
	}
	edits, err = c.Edits(ctx, *fill)
	if err != nil {
		t.Fatal(err)
	}
	plan, _ = PlanRewrites(filepath.Dir(path), edits, func(string) (string, bool) { return actionSrc, true })
	if len(plan) != 1 || !strings.Contains(plan[0].Text, "A: 0,") || !strings.Contains(plan[0].Text, "B: 0,") {
		t.Errorf("Fill P gave %+v", plan)
	}
	edits, err = c.Edits(ctx, *organize)
	if err != nil || len(edits) != 1 {
		t.Errorf("organize imports edits = %+v, %v", edits, err)
	}
}

func TestPlanActionsOneShot(t *testing.T) {
	c, path, _ := startWith(t, actionSrc)
	c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	root := filepath.Dir(path)
	actions, plan, err := PlanActions(ctx, root, path, 8, 2, "")
	if err != nil || len(actions) == 0 || actions[0].Title != "Create variable y" || plan != nil {
		t.Fatalf("listing: %s, %v, %v", titles(actions), plan, err)
	}
	_, plan, err = PlanActions(ctx, root, path, 8, 2, "Create variable y")
	if err != nil || len(plan) != 1 || !strings.Contains(plan[0].Text, "y := ") {
		t.Errorf("applying: %+v, %v", plan, err)
	}
	if _, _, err := PlanActions(ctx, root, path, 8, 2, "No such action"); err == nil {
		t.Error("an unknown title was accepted")
	}
}

func TestOverlapping(t *testing.T) {
	d := []Diagnostic{{Range: Range{Position{3, 4}, Position{3, 9}}, Message: "a"}, {Range: Range{Position{5, 0}, Position{6, 2}}, Message: "b"}}
	cases := []struct {
		r    Range
		want string
	}{
		{Range{Position{3, 4}, Position{3, 4}}, "a"},  // cursor at its start
		{Range{Position{3, 9}, Position{3, 9}}, "a"},  // and at its end
		{Range{Position{3, 10}, Position{3, 10}}, ""}, // just past it
		{Range{Position{3, 0}, Position{5, 1}}, "ab"}, // a selection across both
		{Range{Position{5, 5}, Position{5, 5}}, "b"},  // inside a multi-line one
		{Range{Position{4, 0}, Position{4, 3}}, ""},
	}
	for _, c := range cases {
		got := ""
		for _, x := range Overlapping(d, c.r) {
			got += x.Message
		}
		if got != c.want {
			t.Errorf("Overlapping(%+v) = %q, want %q", c.r, got, c.want)
		}
	}
}
