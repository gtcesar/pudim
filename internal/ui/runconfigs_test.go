package ui

import (
	"reflect"
	"testing"
)

func TestParseAndFormatEnv(t *testing.T) {
	text := "# database\nDATABASE_URL=postgres://u:p@h/db?sslmode=disable\n\n  PORT =8080\nEMPTY=\nQUOTED=\"kept as typed\"\r\n"
	env, err := parseEnv(text)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"DATABASE_URL": "postgres://u:p@h/db?sslmode=disable", // "=" inside the value survives
		"PORT":         "8080",
		"EMPTY":        "",
		"QUOTED":       `"kept as typed"`,
	}
	if !reflect.DeepEqual(env, want) {
		t.Errorf("parseEnv = %q", env)
	}
	back, err := parseEnv(formatEnv(env))
	if err != nil || !reflect.DeepEqual(back, want) {
		t.Errorf("round trip = %q, %v", back, err)
	}
	if _, err := parseEnv("JUST_A_NAME\n"); err == nil {
		t.Error("a line without = was accepted")
	}
}
