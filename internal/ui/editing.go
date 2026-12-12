package ui

import (
	"context"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	"github.com/gtcesar/pudim/internal/format"
	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/textedit"
)

// This file is the bridge between gopls's view of a document (lines and
// UTF-16 columns) and GTK's (iterators over a buffer).

// lineText returns the text of a zero-based line without its terminator.
func (d *document) lineText(line int) string {
	start, ok := d.buf.IterAtLine(line)
	if !ok {
		return ""
	}
	end := start.Copy()
	// ForwardToLineEnd on an iterator already at a line end would jump to
	// the end of the next line.
	if !end.EndsLine() {
		end.ForwardToLineEnd()
	}
	return d.buf.Text(start, end, true)
}

// lspPosition converts a buffer iterator to an LSP position.
func (d *document) lspPosition(iter *gtk.TextIter) lsp.Position {
	line := iter.Line()
	return lsp.Position{Line: line, Character: lsp.ByteToUTF16(d.lineText(line), iter.LineIndex())}
}

// iterAt converts an LSP position to a buffer iterator. A position past the
// end of its line lands on the line end; a line past the end reports false.
func (d *document) iterAt(pos lsp.Position) (*gtk.TextIter, bool) {
	if pos.Line < 0 || pos.Line >= d.buf.LineCount() {
		return nil, false
	}
	return d.buf.IterAtLineIndex(pos.Line, lsp.UTF16ToByte(d.lineText(pos.Line), pos.Character))
}

const (
	tagError   = "pudim-diag-error"
	tagWarning = "pudim-diag-warning"
)

func (d *document) createDiagnosticTags() {
	// Errors get the red squiggle. Warnings get a plain underline rather
	// than an amber squiggle: the binding cannot set a GdkRGBA property, so
	// "underline-rgba" is out of reach from Go.
	for name, style := range map[string]pango.Underline{
		tagError:   pango.UnderlineError,
		tagWarning: pango.UnderlineSingle,
	} {
		tag := gtk.NewTextTag(name)
		tag.SetObjectProperty("underline", style)
		d.buf.TagTable().Add(tag)
	}
}

// showDiagnostics underlines the given diagnostics, replacing whatever was
// underlined before. It returns how many ranges were marked.
func (d *document) showDiagnostics(diags []lsp.Diagnostic) int {
	start, end := d.buf.Bounds()
	d.buf.RemoveTagByName(tagError, start, end)
	d.buf.RemoveTagByName(tagWarning, start, end)

	marked := 0
	for _, dg := range diags {
		name := tagError
		switch dg.Severity {
		case lsp.SeverityError:
		case lsp.SeverityWarning:
			name = tagWarning
		default:
			continue
		}
		from, ok := d.iterAt(dg.Range.Start)
		if !ok {
			continue
		}
		to, ok := d.iterAt(dg.Range.End)
		if !ok || from.Compare(to) >= 0 {
			// An empty range would be invisible: underline one character,
			// or the rest of the line when at its end.
			to = from.Copy()
			if to.EndsLine() || !to.ForwardChar() {
				if from.StartsLine() {
					continue
				}
				from.BackwardChar()
			}
		}
		d.buf.ApplyTagByName(name, from, to)
		marked++
	}
	return marked
}

// replaceText turns the buffer's contents into text by rewriting only the
// part that differs, as a single undoable action. Touching only the changed
// span keeps the cursor and scroll position where the user left them.
func (d *document) replaceText(text string) {
	old := d.text()
	if old == text {
		return
	}
	prefix := 0
	for prefix < len(old) && prefix < len(text) && old[prefix] == text[prefix] {
		prefix++
	}
	// Never split a multi-byte character.
	for prefix > 0 && prefix < len(old) && !utf8.RuneStart(old[prefix]) {
		prefix--
	}
	suffix := 0
	for suffix < len(old)-prefix && suffix < len(text)-prefix &&
		old[len(old)-1-suffix] == text[len(text)-1-suffix] {
		suffix++
	}
	for suffix > 0 && !utf8.RuneStart(old[len(old)-suffix]) {
		suffix--
	}

	from := d.buf.IterAtOffset(utf8.RuneCountInString(old[:prefix]))
	to := d.buf.IterAtOffset(utf8.RuneCountInString(old[:len(old)-suffix]))
	d.buf.BeginUserAction()
	d.buf.Delete(from, to)
	d.buf.Insert(from, text[prefix:len(text)-suffix])
	d.buf.EndUserAction()
}

// formatTimeout bounds how long a save waits for gopls. Formatting is a
// convenience; a slow or stuck server must not hold up a save for long.
// The window is not held meanwhile, so this can be generous.
const formatTimeout = 5 * time.Second

// formatThen organizes imports and gofmt's the buffer through gopls, and
// calls then on the window's thread when that is over, whether it worked
// or not; code that does not parse is left exactly as it is. gopls is
// asked from another goroutine, so the window keeps answering while it
// thinks. With nothing to ask, then is called before this returns.
//
// An answer is about the text as it was when the question was asked. If
// the user typed in between, the answer is dropped and formatting stops:
// what they typed is not to be mangled, and it is formatted at the next
// save.
func (d *document) formatThen(then func()) {
	if d.client == nil || !d.isGo() || d.readOnly {
		then()
		return
	}
	// Imports first: adding or removing one changes what gofmt lays out.
	steps := []func(context.Context, string) ([]lsp.TextEdit, error){d.client.OrganizeImports, d.client.Formatting}
	var step func(i int)
	step = func(i int) {
		if i == len(steps) {
			then()
			return
		}
		request, path, base, version := steps[i], d.path, d.text(), d.version
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), formatTimeout)
			edits, err := request(ctx, path)
			cancel()
			glib.IdleAdd(func() {
				if d.version != version {
					then()
					return
				}
				if err == nil {
					if text, err := lsp.ApplyEdits(base, edits); err == nil {
						// The change goes to gopls as it is applied, so
						// the next request sees the result of this one.
						d.replaceText(text)
					}
				}
				step(i + 1)
			})
		}()
	}
	step(0)
}

// formatDocument lays the current file out as its language's tool does:
// a Go file through gopls, imports included, as saving it does; any
// other through internal/format, which knows JSON and, where the project
// has Prettier, the languages of the web. The buffer is changed and not
// saved, so the result can be looked at and undone. A file that does
// not parse, or that nothing here formats, is said so and left alone.
func (w *window) formatDocument() {
	d := w.current()
	if d == nil || d.readOnly {
		return
	}
	if d.isGo() && d.client != nil {
		d.formatThen(func() {})
		return
	}
	path, base, version := d.path, d.text(), d.version
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		out, err := format.Source(ctx, w.root, path, []byte(base))
		cancel()
		glib.IdleAdd(func() {
			switch {
			case err != nil:
				showError(&w.win.Window, "Cannot format "+filepath.Base(path), err)
			case d.version != version:
				// Typed in meanwhile: the result is of an older text.
			default:
				d.replaceText(string(out))
			}
		})
	}()
}

// selectedLines returns the first and last line the selection touches,
// or the cursor's line. A selection that ends at the very start of a
// line does not include that line: that is what selecting whole lines
// with Shift+Down leaves behind.
func (d *document) selectedLines() (first, last int) {
	start, end, has := d.buf.SelectionBounds()
	if !has {
		line := d.buf.IterAtMark(d.buf.GetInsert()).Line()
		return line, line
	}
	first, last = start.Line(), end.Line()
	if last > first && end.LineOffset() == 0 {
		last--
	}
	return first, last
}

// toggleComment comments the selected lines out, or back in.
func (d *document) toggleComment() {
	marker := textedit.CommentMarker(d.path)
	if marker == "" || d.readOnly {
		return
	}
	first, last := d.selectedLines()
	lines := make([]string, 0, last-first+1)
	for l := first; l <= last; l++ {
		lines = append(lines, d.lineText(l))
	}
	changed := textedit.ToggleLineComments(lines, marker)
	d.buf.BeginUserAction()
	// Line by line, and only the lines that differ: the cursor and the
	// selection stay where they are.
	for i, text := range changed {
		if text == lines[i] {
			continue
		}
		start, _ := d.buf.IterAtLine(first + i)
		end := start.Copy()
		if !end.EndsLine() {
			end.ForwardToLineEnd()
		}
		d.buf.Delete(start, end)
		d.buf.Insert(start, text)
	}
	d.buf.EndUserAction()
}

// duplicateLines copies the selected lines, or the cursor's line, right
// below themselves.
func (d *document) duplicateLines() {
	if d.readOnly {
		return
	}
	first, last := d.selectedLines()
	var text strings.Builder
	for l := first; l <= last; l++ {
		text.WriteString("\n" + d.lineText(l))
	}
	end, _ := d.buf.IterAtLine(last)
	if !end.EndsLine() {
		end.ForwardToLineEnd()
	}
	d.buf.BeginUserAction()
	d.buf.Insert(end, text.String())
	d.buf.EndUserAction()
}
