// Package textedit holds editing operations on plain text that need no
// user interface: the editor applies their result to its buffer.
package textedit

import (
	"path/filepath"
	"strings"
)

// CommentMarker returns what starts a line comment in the file called
// name, or "" when its language has none or is not known.
func CommentMarker(name string) string {
	base := filepath.Base(name)
	switch base {
	case "go.mod", "go.work":
		return "//"
	case "Makefile", "Dockerfile", ".gitignore", ".dockerignore":
		return "#"
	}
	if strings.HasPrefix(base, ".env") {
		return "#"
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".go", ".js", ".jsx", ".ts", ".tsx", ".c", ".h", ".cc", ".cpp", ".java", ".rs", ".swift", ".kt", ".proto", ".scss", ".templ":
		return "//"
	case ".sh", ".bash", ".zsh", ".py", ".rb", ".yaml", ".yml", ".toml", ".conf", ".ini", ".mk":
		return "#"
	case ".sql", ".lua":
		return "--"
	}
	return ""
}

// ToggleLineComments comments the lines out with marker, or, when every
// line that has text is already a comment, removes the marker. Blank
// lines are left alone and do not count. The marker goes at the
// shallowest indentation among the lines, so a block stays aligned.
func ToggleLineComments(lines []string, marker string) []string {
	out := make([]string, len(lines))
	copy(out, lines)
	if marker == "" {
		return out
	}
	indent := func(s string) int { return len(s) - len(strings.TrimLeft(s, " \t")) }
	all, any, shallow := true, false, -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		any = true
		n := indent(l)
		if shallow < 0 || n < shallow {
			shallow = n
		}
		if !strings.HasPrefix(l[n:], marker) {
			all = false
		}
	}
	if !any {
		return out
	}
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if all {
			n := indent(l)
			rest := strings.TrimPrefix(l[n:], marker)
			rest = strings.TrimPrefix(rest, " ")
			out[i] = l[:n] + rest
		} else {
			out[i] = l[:shallow] + marker + " " + l[shallow:]
		}
	}
	return out
}
