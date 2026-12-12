package ui

import (
	"context"
	"time"

	"github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/glib/v2"

	"github.com/gtcesar/pudim/internal/lsp"
	"github.com/gtcesar/pudim/internal/settings"
)

// maxHintLines is the longest file whose hints are asked for: they are
// asked for whole, after every pause in typing.
const maxHintLines = 6000

// hintState is a document's hints: what gopls can add to its lines,
// written after the end of each. GtkSourceView draws text beside a line
// (its annotations), not inside one, so the types and the parameter
// names of a line are gathered at its end instead of sitting each at
// its place.
type hintState struct {
	provider *gtksource.AnnotationProvider
	// edit counts changes, so that an answer to an older text is dropped.
	edit int
	// lines is what is shown, by 1-based line: the self-test reads it.
	lines map[int]string
}

// scheduleHints asks for fresh hints once typing pauses.
func (d *document) scheduleHints(w *window) {
	d.hint.edit++
	edit := d.hint.edit
	glib.TimeoutAdd(700, func() bool {
		if edit == d.hint.edit {
			d.refreshHints(w, 3)
		}
		return false
	})
}

// refreshHints fetches the document's hints from gopls and shows them,
// or removes them when the user turned them off. A failure is tried
// again a few times: a server that has just started is still loading
// the packages.
func (d *document) refreshHints(w *window, tries int) {
	if d.client == nil {
		return
	}
	if w.noHints || d.buf.LineCount() > maxHintLines {
		d.showHints(nil)
		return
	}
	client, path, text, edit := d.client, d.path, d.text(), d.hint.edit
	last := d.buf.LineCount() - 1
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		hints, err := client.InlayHints(ctx, path, text, 0, last)
		glib.IdleAdd(func() {
			if edit != d.hint.edit || d.client != client {
				return
			}
			// A failure keeps what is shown: gopls refuses while the
			// file does not parse, which is most of the time one types.
			if err != nil {
				if tries > 1 {
					glib.TimeoutAdd(3000, func() bool {
						if edit == d.hint.edit {
							d.refreshHints(w, tries-1)
						}
						return false
					})
				}
				return
			}
			d.showHints(lsp.LineHints(hints))
		})
	}()
}

func (d *document) showHints(lines map[int]string) {
	if d.hint.provider == nil {
		if len(lines) == 0 {
			return
		}
		d.hint.provider = gtksource.NewAnnotationProvider()
		d.view.Annotations().AddProvider(d.hint.provider)
	}
	d.hint.provider.RemoveAll()
	d.hint.lines = lines
	for line, text := range lines {
		if d.hidden(line - 1) {
			continue
		}
		d.hint.provider.AddAnnotation(gtksource.NewAnnotation(text, nil, line-1, gtksource.SourceAnnotationStyleNone))
	}
}

// setHints turns the hints on or off for every document and remembers
// the choice.
func (w *window) setHints(on bool) {
	w.noHints = !on
	for _, d := range w.docs {
		d.hint.edit++
		d.refreshHints(w, 1)
	}
	if w.settingsPath != "" {
		s := settings.Load(w.settingsPath)
		s.NoHints = w.noHints
		// Failing to remember a preference is not worth a dialog.
		_ = settings.Save(w.settingsPath, s)
	}
}
