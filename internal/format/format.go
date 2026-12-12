// Package format lays a source file out the way its language's own tool
// does. Go and JSON are done here; the languages of the web go through
// the project's own Prettier, when it has one. Nothing is reimplemented:
// a language with no tool at hand is refused, not guessed at.
package format

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	goformat "go/format"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gtcesar/pudim/internal/process"
)

// ErrUnsupported is returned for a file no formatter here knows.
var ErrUnsupported = errors.New("format: no formatter for this kind of file")

// ErrNoPrettier is returned for a file Prettier would format, in a
// project that does not have it installed.
var ErrNoPrettier = errors.New("format: this kind of file is formatted by Prettier, which the project does not have (npm install --save-dev prettier)")

// prettierTimeout bounds one run of Prettier, which starts Node.
const prettierTimeout = 20 * time.Second

// withPrettier are the extensions handed to the project's Prettier.
var withPrettier = map[string]bool{
	".html": true, ".htm": true, ".css": true, ".scss": true, ".less": true,
	".js": true, ".mjs": true, ".cjs": true, ".jsx": true, ".ts": true, ".tsx": true,
	".vue": true, ".svelte": true, ".md": true, ".yaml": true, ".yml": true, ".graphql": true,
}

// Kind says who formats a file: "go", "json", "prettier", or "" for
// nobody. It looks at the name only.
func Kind(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case ext == ".go":
		return "go"
	case ext == ".json":
		return "json"
	case withPrettier[ext]:
		return "prettier"
	}
	return ""
}

// Source returns src formatted as the file at path should be. root is
// the project's folder, where Prettier is looked for; path only names
// the kind of file and is not read. Text that does not parse is an
// error and nothing is returned for it.
//
// Known limitations: JSON with comments is refused, as encoding/json
// refuses it; Prettier is the project's (node_modules/.bin), never a
// global one, and Svelte needs the project to have Prettier's plugin
// for it.
func Source(ctx context.Context, root, path string, src []byte) ([]byte, error) {
	switch Kind(path) {
	case "go":
		out, err := goformat.Source(src)
		if err != nil {
			return nil, fmt.Errorf("format: %w", err)
		}
		return out, nil
	case "json":
		return formatJSON(src)
	case "prettier":
		return prettier(ctx, root, path, src)
	}
	return nil, ErrUnsupported
}

// formatJSON indents with two spaces and keeps the order of the keys
// and the way the numbers are written.
func formatJSON(src []byte) ([]byte, error) {
	if len(bytes.TrimSpace(src)) == 0 {
		return src, nil
	}
	var out bytes.Buffer
	if err := json.Indent(&out, bytes.TrimSpace(src), "", "  "); err != nil {
		return nil, fmt.Errorf("format: %w", err)
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// PrettierPath is the project's Prettier, or "" when it has none.
func PrettierPath(root string) string {
	if root == "" {
		return ""
	}
	bin := filepath.Join(root, "node_modules", ".bin", "prettier")
	if info, err := os.Stat(bin); err == nil && !info.IsDir() {
		return bin
	}
	return ""
}

func prettier(ctx context.Context, root, path string, src []byte) ([]byte, error) {
	bin := PrettierPath(root)
	if bin == "" {
		return nil, ErrNoPrettier
	}
	ctx, cancel := context.WithTimeout(ctx, prettierTimeout)
	defer cancel()
	// The text comes on standard input, so what is formatted is what
	// the caller has, saved or not; the path tells Prettier the language
	// and where the project's configuration for it is.
	out, err := process.Output(ctx, process.Spec{
		Name:  bin,
		Args:  []string{"--stdin-filepath", path},
		Dir:   root,
		Stdin: bytes.NewReader(src),
	})
	if err != nil {
		return nil, fmt.Errorf("format: prettier: %w", err)
	}
	return out, nil
}
