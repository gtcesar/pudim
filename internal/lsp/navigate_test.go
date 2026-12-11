package lsp

import (
	"context"
	"reflect"
	"testing"
	"time"
)

const navSrc = `package main

import "time"

type shape interface {
	area() int
}

type square struct{ side int }

func (s square) area() int { return s.side * s.side }

type circle struct{ r int }

func (c circle) area() int { return 3 * c.r * c.r }

const limit = 2 * 5

func wait(d time.Duration, label string) {}

func main() {
	é, n := square{side: 2}, 7
	for i, s := range []shape{é, circle{1}} {
		_, _ = i, s
	}
	wait(time.Second, "x")
	_ = n
}
`

func TestImplementationsOfAnInterface(t *testing.T) {
	c, path, _ := startWith(t, navSrc)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// The interface: its two implementing types.
	pos, _ := PositionAt(navSrc, 5, 6)
	locs, err := c.Implementation(ctx, path, pos)
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, r := range Refs(locs, nil) {
		lines = append(lines, r.Line)
	}
	if !reflect.DeepEqual(lines, []int{9, 13}) {
		t.Fatalf("implementations of shape on lines %v, want 9 and 13", lines)
	}
	// Its method: the two methods.
	pos, _ = PositionAt(navSrc, 6, 2)
	locs, err = c.Implementation(ctx, path, pos)
	if err != nil || len(locs) != 2 {
		t.Fatalf("implementations of area: %v %v", locs, err)
	}
	// A concrete type: the interface it satisfies.
	pos, _ = PositionAt(navSrc, 9, 6)
	if locs, err = c.Implementation(ctx, path, pos); err != nil || len(locs) != 1 || locs[0].Range.Start.Line != 4 {
		t.Fatalf("what square implements: %v %v", locs, err)
	}
	// A plain function cannot have any, and the server says so.
	pos, _ = PositionAt(navSrc, 19, 6)
	if locs, err = c.Implementation(ctx, path, pos); err == nil || len(locs) != 0 {
		t.Fatalf("implementations of a function: %v %v", locs, err)
	}
}

func TestInlayHints(t *testing.T) {
	c, path, _ := startWith(t, navSrc)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	hints, err := c.InlayHints(ctx, path, navSrc, 0, 40)
	if err != nil {
		t.Fatal(err)
	}
	by := LineHints(hints)
	want := map[int]string{
		17: "= 10",
		// é is two bytes: the name is still read whole.
		22: "é square, n int",
		// The field of the literal counts as a name an argument goes to.
		23: "i int, s shape  ‹r›",
		26: "‹d, label›",
	}
	for line, text := range want {
		if by[line] != text {
			t.Errorf("line %d: got %q, want %q (all: %v)", line, by[line], text, by)
		}
	}
	// A range of lines gives only those lines' hints.
	some, err := c.InlayHints(ctx, path, navSrc, 22, 22)
	if err != nil || len(some) != 3 || some[0].Line != 23 || some[0].Of != "i" || some[0].Label != "int" || some[0].Kind != "type" {
		t.Fatalf("one line: %+v %v", some, err)
	}
}

func TestLineHintsOrder(t *testing.T) {
	got := LineHints([]Hint{
		{Line: 3, Label: "name:", Kind: "parameter"},
		{Line: 3, Label: "int", Kind: "type", Of: "n"},
		{Line: 3, Label: "age:", Kind: "parameter"},
		{Line: 4, Label: "= 3"},
	})
	if got[3] != "n int  ‹name, age›" || got[4] != "= 3" {
		t.Fatalf("%v", got)
	}
}

func TestPlainSnippet(t *testing.T) {
	for in, want := range map[string]string{
		"Println(${1:})":                        "Println()",
		"Printf(${1:format string}, ${2:a})$0":  "Printf(format string, a)",
		"plain":                                 "plain",
		"cost \\$5 {a}":                         "cost $5 {a}",
		"for ${1:i} := range ${2:n} {\n\t$0\n}": "for i := range n {\n\t\n}",
		"${1:outer ${2:inner}} $3 ${4}":         "outer inner  ",
		"a $ b ${x} }":                          "a $ b ${x} }",
	} {
		if got := PlainSnippet(in); got != want {
			t.Errorf("PlainSnippet(%q) = %q, want %q", in, got, want)
		}
	}
	item := CompletionItem{Label: "Println", InsertText: "Println(${1:})", InsertTextFormat: 2}
	if !item.IsSnippet() || item.Plain() != "Println()" || item.Text() != "Println(${1:})" {
		t.Errorf("snippet item: %q %q", item.Plain(), item.Text())
	}
	if plain := (CompletionItem{Label: "x", InsertText: "a$1"}); plain.IsSnippet() || plain.Plain() != "a$1" {
		t.Error("an item that is not a snippet was read as one")
	}
}
