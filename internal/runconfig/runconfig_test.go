package runconfig

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gtcesar/pudim/internal/product"
)

func TestSaveKeepsSecretsOutOfTheSharedFile(t *testing.T) {
	root := t.TempDir()
	configs := []Config{
		{Name: "api", Package: "./cmd/api", Args: []string{"--port", "8080", "two words"}, WorkDir: "cmd/api",
			Env: map[string]string{"DATABASE_URL": "postgres://u:hunter2@db/x", "DEBUG": "1", "LATER": ""}},
		{Name: "plain", Package: "."},
	}
	if err := Save(root, configs); err != nil {
		t.Fatal(err)
	}

	shared, _ := os.ReadFile(sharedPath(root))
	for _, secret := range []string{"hunter2", "postgres://"} {
		if strings.Contains(string(shared), secret) {
			t.Fatalf("the shared file contains a value: %s", shared)
		}
	}
	for _, name := range []string{"DATABASE_URL", "DEBUG", "LATER", "two words", "cmd/api"} {
		if !strings.Contains(string(shared), name) {
			t.Errorf("the shared file lacks %q: %s", name, shared)
		}
	}
	if info, _ := os.Stat(localPath(root)); info.Mode().Perm() != 0o600 {
		t.Errorf("local file mode = %v, want 0600", info.Mode().Perm())
	}
	if ignore, _ := os.ReadFile(product.ProjectPath(root, "local", ".gitignore")); string(ignore) != "*\n" {
		t.Errorf("local .gitignore = %q", ignore)
	}

	got, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !reflect.DeepEqual(got[0], configs[0]) {
		t.Errorf("Load = %+v", got)
	}
	if u := got[0].Unset(); len(u) != 1 || u[0] != "LATER" {
		t.Errorf("Unset = %v", u)
	}

	// A clone of the repository has the shared file only.
	os.RemoveAll(product.ProjectPath(root, "local"))
	clone, err := Load(root)
	if err != nil || len(clone) != 2 {
		t.Fatalf("Load without local values = %+v, %v", clone, err)
	}
	if u := clone[0].Unset(); !reflect.DeepEqual(u, []string{"DATABASE_URL", "DEBUG", "LATER"}) {
		t.Errorf("Unset in a clone = %v", u)
	}
	rc, err := clone[0].Runner(root)
	if err == nil {
		t.Errorf("Runner with a missing working directory succeeded: %+v", rc)
	}

	sharedOnly, _ := LoadShared(root)
	Save(root, configs)
	sharedOnly, _ = LoadShared(root)
	if sharedOnly[0].Env["DATABASE_URL"] != "" {
		t.Error("LoadShared returned a value")
	}
}

func TestRunnerConfig(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	os.MkdirAll(filepath.Join(root, "data"), 0o755)
	outside, _ := filepath.EvalSymlinks(t.TempDir())
	os.Symlink(outside, filepath.Join(root, "escape"))

	c := Config{Name: "x", Package: "./cmd/x", Args: []string{"a"}, WorkDir: "data", Env: map[string]string{"B": "2", "A": "1", "EMPTY": ""}}
	rc, err := c.Runner(root)
	if err != nil {
		t.Fatal(err)
	}
	if rc.Dir != root || rc.WorkDir != filepath.Join(root, "data") || rc.Package != "./cmd/x" || !reflect.DeepEqual(rc.Env, []string{"A=1", "B=2"}) {
		t.Errorf("Runner = %+v", rc)
	}
	c.WorkDir = "escape"
	if _, err := c.Runner(root); !errors.Is(err, ErrInvalid) {
		t.Errorf("working directory through a link leading outside: %v", err)
	}
}

func TestValidation(t *testing.T) {
	ok := Config{Name: "ok", Package: "."}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []Config{
		{Name: "", Package: "."},
		{Name: " lead", Package: "."},
		{Name: "a\nb", Package: "."},
		{Name: strings.Repeat("x", 65), Package: "."},
		{Name: "p", Package: "../other"},
		{Name: "p", Package: "-exec=sh"},
		{Name: "p", Package: "./..."},
		{Name: "w", Package: ".", WorkDir: "/tmp"},
		{Name: "w", Package: ".", WorkDir: "../up"},
		{Name: "w", Package: ".", WorkDir: "a/../../up"},
		{Name: "e", Package: ".", Env: map[string]string{"1BAD": "x"}},
		{Name: "e", Package: ".", Env: map[string]string{"A=B": "x"}},
		{Name: "e", Package: ".", Env: map[string]string{"": "x"}},
		{Name: "e", Package: ".", Env: map[string]string{"A": "x\x00y"}},
		{Name: "a", Package: ".", Args: []string{"x\x00"}},
	}
	for _, c := range bad {
		if err := c.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("Validate(%+v) = %v, want ErrInvalid", c, err)
		}
	}
	root := t.TempDir()
	if err := Save(root, []Config{ok, ok}); !errors.Is(err, ErrInvalid) {
		t.Errorf("duplicate names: %v", err)
	}
	if err := Save(root, []Config{ok, bad[4]}); !errors.Is(err, ErrInvalid) {
		t.Errorf("saving an invalid configuration: %v", err)
	}
	if _, err := os.Stat(sharedPath(root)); err == nil {
		t.Error("a refused Save still wrote the file")
	}
}

// The shared file arrives with the repository: what it says must not be
// trusted further than a configuration typed by the user.
func TestHostileSharedFileIsFiltered(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(product.ProjectPath(root), 0o755)
	body := `{"configurations":[
		{"name":"good","package":"./cmd/x","env":["TOKEN"]},
		{"name":"flag","package":"-exec=/bin/sh"},
		{"name":"up","package":"../../victim"},
		{"name":"dir","package":".","workDir":"/"},
		{"name":"env","package":".","env":["LD_PRELOAD=/tmp/x"]}
	]}`
	os.WriteFile(sharedPath(root), []byte(body), 0o644)
	got, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "good" {
		t.Errorf("Load kept %+v, want only the valid one", got)
	}
	os.WriteFile(sharedPath(root), []byte("{broken"), 0o644)
	if _, err := Load(root); err == nil {
		t.Error("a damaged file loaded without error")
	}
}

func TestSplitAndJoinArgs(t *testing.T) {
	cases := map[string][]string{
		``:                           nil,
		`   `:                        nil,
		`a b  c`:                     {"a", "b", "c"},
		`--name "two words" x`:       {"--name", "two words", "x"},
		`'single $HOME' "dq \"in\""`: {"single $HOME", `dq "in"`},
		`a\ b c\\d`:                  {"a b", `c\d`},
		`"" x`:                       {"", "x"},
		`--msg='it''s'`:              {"--msg=its"},
		"tab\tsep\nline":             {"tab", "sep", "line"},
		`'back\slash'`:               {`back\slash`},
	}
	for line, want := range cases {
		got, err := SplitArgs(line)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("SplitArgs(%q) = %q, %v; want %q", line, got, err, want)
		}
	}
	for _, line := range []string{`"open`, `'open`, `end\`} {
		if _, err := SplitArgs(line); !errors.Is(err, ErrInvalid) {
			t.Errorf("SplitArgs(%q) = %v, want ErrInvalid", line, err)
		}
	}
	for _, args := range [][]string{{"a", "b c", ""}, {`q"uote`, `back\slash`, "it's"}, {"$HOME", "*", "a\tb"}} {
		back, err := SplitArgs(JoinArgs(args))
		if err != nil || !reflect.DeepEqual(back, args) {
			t.Errorf("round trip of %q gave %q, %v (line %q)", args, back, err, JoinArgs(args))
		}
	}
}
