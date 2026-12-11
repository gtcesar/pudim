package database

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newStore is a store on a project of its own, whose "user's own"
// connections are in a temporary place too and whose secrets are in
// memory: a test never reaches the real credential store.
func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	root := t.TempDir()
	s := Open(root, &MemorySecrets{})
	s.global = filepath.Join(t.TempDir(), "connections.json")
	return s, root
}

func TestConnectionsAreSavedWithoutSecrets(t *testing.T) {
	s, root := newStore(t)
	shop := Connection{ID: "shop", Name: "Shop", Driver: Postgres, Host: "db.test", User: "app", Database: "shop",
		Environment: Production, ReadOnly: true, Scope: ScopeProject,
		TLS: &TLS{Mode: TLSVerifyFull}, SSH: &SSH{Host: "bastion.test", User: "ops"}}
	mine := Connection{ID: "scratch", Driver: SQLite, File: "scratch.db", Scope: ScopeGlobal}
	for _, c := range []Connection{shop, mine} {
		if err := s.Save(c); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Get("shop")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetSecret(got, SecretPassword, "s3cr3t-pw"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSecret(got, SecretSSH, "s3cr3t-ssh"); err != nil {
		t.Fatal(err)
	}
	// Neither file knows a secret, and each connection is in its place.
	project, _ := os.ReadFile(filepath.Join(root, ".pudim", "db", "connections.json"))
	global, _ := os.ReadFile(s.global)
	if strings.Contains(string(project)+string(global), "s3cr3t") {
		t.Errorf("a secret is in a file:\n%s\n%s", project, global)
	}
	if !strings.Contains(string(project), `"shop"`) || strings.Contains(string(project), "scratch") || !strings.Contains(string(global), "scratch") {
		t.Errorf("project:\n%s\nglobal:\n%s", project, global)
	}
	list, err := s.List()
	if err != nil || len(list) != 2 || list[0].ID != "shop" || list[0].Scope != ScopeProject || list[1].Scope != ScopeGlobal {
		t.Fatalf("%v %+v", err, list)
	}
	if got.Label() != "Shop" || got.Address() != "db.test:5432" || got.TLS.Mode != TLSVerifyFull || got.SSH.User != "ops" {
		t.Errorf("%+v", got)
	}

	// Changing it keeps its secrets; an id belongs to one place.
	got.Name = "Shop (prod)"
	if err := s.Save(*got); err != nil {
		t.Fatal(err)
	}
	if pw, _ := s.Secret(got, SecretPassword); pw != "s3cr3t-pw" {
		t.Errorf("password %q", pw)
	}
	clash := shop
	clash.Scope = ScopeGlobal
	if err := s.Save(clash); err == nil {
		t.Error("the same id was saved in two places")
	}

	// A copy has the secrets; another project of the same path would
	// not, and neither does the other place.
	if err := s.Duplicate("shop", "shop-2"); err != nil {
		t.Fatal(err)
	}
	dup, _ := s.Get("shop-2")
	if pw, _ := s.Secret(dup, SecretSSH); pw != "s3cr3t-ssh" || dup.Name != "Shop (prod) (copy)" {
		t.Errorf("%q %+v", pw, dup)
	}
	if err := s.Duplicate("shop", "scratch"); err == nil {
		t.Error("a copy took an id in use")
	}

	if err := s.Delete("shop"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("shop"); !errors.Is(err, ErrNotFound) {
		t.Errorf("%v", err)
	}
	if pw, _ := s.Secret(got, SecretPassword); pw != "" {
		t.Errorf("the password outlived its connection: %q", pw)
	}
	if pw, _ := s.Secret(dup, SecretPassword); pw != "s3cr3t-pw" {
		t.Errorf("deleting one took the copy's password: %q", pw)
	}
}

func TestValidate(t *testing.T) {
	for name, c := range map[string]Connection{
		"id":          {ID: "My DB", Driver: MySQL, Host: "h"},
		"driver":      {ID: "a", Driver: "oracle", Host: "h"},
		"host":        {ID: "a", Driver: MySQL},
		"sqlite file": {ID: "a", Driver: SQLite},
		"sqlite host": {ID: "a", Driver: SQLite, File: "x.db", Host: "h"},
		"file":        {ID: "a", Driver: Postgres, Host: "h", File: "x.db"},
		"environment": {ID: "a", Driver: MySQL, Host: "h", Environment: "prod"},
		"tls mode":    {ID: "a", Driver: MySQL, Host: "h", TLS: &TLS{Mode: "yes"}},
		"half a cert": {ID: "a", Driver: MySQL, Host: "h", TLS: &TLS{Mode: TLSRequire, CertFile: "c.pem"}},
		"ssh":         {ID: "a", Driver: MySQL, Host: "h", SSH: &SSH{Host: "b"}},
		"port":        {ID: "a", Driver: MySQL, Host: "h", Port: 70000},
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted %+v", name, c)
		}
	}
	ok := Connection{ID: "a.b-c_1", Driver: MariaDB, Host: "h", Environment: Staging, TLS: &TLS{Mode: TLSVerifyCA}, SSH: &SSH{Host: "b", User: "u"}}
	if err := ok.Validate(); err != nil {
		t.Error(err)
	}
	if ok.Address() != "h:3306" || ok.Timeout() != DefaultTimeout {
		t.Errorf("%s %s", ok.Address(), ok.Timeout())
	}
}
