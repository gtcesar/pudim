package gotest

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestFuncsAreWhatGoTestRuns(t *testing.T) {
	src := []byte(`package x

import "testing"

func TestMain(m *testing.M) {}

func TestOne(t *testing.T) {
	t.Log("a")
}

func Testing(t *testing.T) {}

func helper() {}

func (s *suite) TestMethod(t *testing.T) {}

func FuzzParse(f *testing.F) {
}

func BenchmarkX(b *testing.B) {}

func ExampleHello() {
}
`)
	var names []string
	for _, f := range Funcs(src) {
		names = append(names, f.Name)
	}
	if want := []string{"TestOne", "FuzzParse", "ExampleHello"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("got %v, want %v", names, want)
	}
	if f, ok := At(src, 8); !ok || f.Name != "TestOne" || f.Line != 7 || f.End != 9 {
		t.Fatalf("line 8: %+v %v", f, ok)
	}
	if f, ok := At(src, 13); ok {
		t.Fatalf("line 13 is in no test, got %+v", f)
	}
	if Only("TestOne") != "^TestOne$" {
		t.Fatal(Only("TestOne"))
	}
	// Half-written source still gives what was read.
	if got := Funcs([]byte("package x\nfunc TestA(t *testing.T) {\n}\nfunc TestB(t *testing.T) {\n\tif {")); len(got) == 0 || got[0].Name != "TestA" {
		t.Fatalf("broken source: %+v", got)
	}
}

func TestCoverageOfARun(t *testing.T) {
	root := project(t)
	write(t, filepath.Join(root, "cov", "cov.go"), `package cov

func Sign(n int) string {
	if n < 0 {
		return "minus"
	}
	if n == 0 {
		return "zero"
	}
	return "plus"
}

func Unused() int {
	return 1
}
`)
	write(t, filepath.Join(root, "cov", "cov_test.go"), `package cov

import "testing"

func TestSign(t *testing.T) {
	if Sign(-1) != "minus" || Sign(3) != "plus" {
		t.Fatal("wrong")
	}
}
`)
	report, err := Run(ctx(t), Config{Dir: root, Packages: []string{"./cov"}, Cover: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := report.Coverage
	if c == nil || len(c.Files) != 1 {
		t.Fatalf("coverage: %+v", c)
	}
	f := c.Files[0]
	if f.File != filepath.Join(root, "cov", "cov.go") {
		t.Fatalf("file %q", f.File)
	}
	// Six statements: the two ifs, three returns of Sign, one of Unused;
	// "zero" and Unused did not run.
	if f.Statements != 6 || f.Covered != 4 || f.Percent != 66.6 || c.Percent != 66.6 {
		t.Fatalf("counts: %+v", f)
	}
	lines := f.Lines()
	want := map[int]LineState{4: Hit, 5: Hit, 7: Hit, 8: Missed, 10: Hit, 14: Missed}
	for l, s := range want {
		if lines[l] != s {
			t.Errorf("line %d: got %v, want %v (all: %v)", l, lines[l], s, lines)
		}
	}
	if lines[1] != Uncounted || lines[12] != Uncounted {
		t.Errorf("lines with no statement are counted: %v", lines)
	}
	if got := f.MissedRanges(); !reflect.DeepEqual(got, [][2]int{{8, 8}, {14, 14}}) {
		t.Errorf("missed ranges %v", got)
	}

	// Without the flag nothing is measured.
	plain, err := Run(ctx(t), Config{Dir: root, Packages: []string{"./cov"}}, nil)
	if err != nil || plain.Coverage != nil {
		t.Fatalf("plain run: %v %+v", err, plain.Coverage)
	}
}

func TestProfileOfTwoRunsKeepsTheLargerCount(t *testing.T) {
	c := parseProfile([]byte("mode: set\nexample.test/p/a.go:3.2,5.3 2 0\nexample.test/p/a.go:3.2,5.3 2 1\nexample.test/p/a.go:7.2,7.10 1 0\nnot a line\n"),
		map[string]string{"example.test/p": "/src/p"})
	if len(c.Files) != 1 || c.Files[0].File != filepath.Join("/src/p", "a.go") || c.Statements != 3 || c.Covered != 2 {
		t.Fatalf("%+v", c)
	}
}
