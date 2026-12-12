package ui

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/database"
	"github.com/gtcesar/pudim/internal/workspace"
)

// Rows in and out of files, and tables as Go. The work is the core's
// (database.Export, Import, GoStructs); here are the buttons, the file
// choosers and the questions.

// saveAs asks where to write a file.
func (p *dbPanel) saveAs(title, name string, then func(path string)) {
	dialog := gtk.NewFileDialog()
	dialog.SetTitle(title)
	dialog.SetInitialName(name)
	if p.w.root != "" {
		dialog.SetInitialFolder(gio.NewFileForPath(p.w.root))
	}
	p.w.dialog = dialog
	dialog.Save(context.Background(), &p.w.win.Window, func(res gio.AsyncResulter) {
		if file, err := dialog.SaveFinish(res); err == nil && file != nil {
			then(file.Path())
		}
	})
}

// openFile asks for a file to read.
func (p *dbPanel) openFile(title string, then func(path string)) {
	dialog := gtk.NewFileDialog()
	dialog.SetTitle(title)
	if p.w.root != "" {
		dialog.SetInitialFolder(gio.NewFileForPath(p.w.root))
	}
	p.w.dialog = dialog
	dialog.Open(context.Background(), &p.w.win.Window, func(res gio.AsyncResulter) {
		if file, err := dialog.OpenFinish(res); err == nil && file != nil {
			then(file.Path())
		}
	})
}

// exportFormat is the format a file's name asks for; CSV for a name
// that says nothing.
func exportFormat(path string) string {
	if f := database.FormatOf(path); f != "" {
		return f
	}
	return database.FormatCSV
}

// writeRows runs an export into a file, off the window's thread, and
// tells how it went. The rows go to a file beside the one asked for,
// which takes its place only when the export is whole: one that fails
// or is stopped leaves what was there before as it was.
func writeRows(ctx context.Context, path string, export func(w io.Writer) (int64, error), done func(rows int64, err error)) {
	go func() {
		var n int64
		err := workspace.WriteThrough(path, func(w io.Writer) error {
			var err error
			n, err = export(w)
			return err
		})
		if err != nil {
			n = 0
		}
		glib.IdleAdd(func() { done(n, err) })
	}()
}

// goView is a read-only page of Go.
func (p *dbPanel) goView() (*gtksource.Buffer, *gtk.ScrolledWindow) {
	buf := gtksource.NewBuffer(nil)
	buf.SetLanguage(gtksource.LanguageManagerGetDefault().Language("go"))
	if scheme := gtksource.StyleSchemeManagerGetDefault().Scheme(p.w.theme); scheme != nil {
		buf.SetStyleScheme(scheme)
	}
	view := gtksource.NewViewWithBuffer(buf)
	view.SetMonospace(true)
	view.SetEditable(false)
	view.SetShowLineNumbers(true)
	view.SetTabWidth(4)
	view.SetLeftMargin(6)
	scroll := gtk.NewScrolledWindow()
	scroll.SetChild(view)
	return buf, scroll
}

// showGo writes the table as a Go struct on its page.
func (t *dbTab) showGo(table *database.Table) {
	code, err := database.GoStructs(t.se.Conn.Driver, []*database.Table{table}, database.GoOptions{})
	if err != nil {
		code = "// " + err.Error() + "\n"
	}
	t.gosrc.SetText(code)
}

// transferButtons are the export and import buttons of a table's tab.
func (t *dbTab) transferButtons() (export, imp *gtk.Button) {
	export = iconButton("download", "Export the rows to a file: all of them, with the filters and the order of this page. "+
		"The file's name chooses the format: .csv, .json, .jsonl or .sql", func() {
		t.p.saveAs("Export "+t.ref.Name, t.ref.Name+".csv", t.exportFile)
	})
	export.SetHasFrame(false)
	imp = iconButton("file-plus", "Import rows from a file (.csv with a first line of column names, .json, .jsonl): all of them or none", func() {
		if why := t.importLocked(); why != "" {
			t.say("Not imported: %s", why)
			return
		}
		t.p.openFile("Import into "+t.ref.Name, t.importFile)
	})
	imp.SetHasFrame(false)
	return export, imp
}

// exportFile writes every row the page's filters select to a file.
func (t *dbTab) exportFile(path string) {
	if t.table == nil {
		return
	}
	format := exportFormat(path)
	q := t.query(0)
	q.Limit = 0
	ctx := t.busy()
	se := t.se
	t.say("Exporting…")
	writeRows(ctx, path, func(f io.Writer) (int64, error) { return se.Export(ctx, f, q, format) }, func(n int64, err error) {
		stopped := ctx.Err() != nil
		if t.stop != nil && !stopped {
			t.stop = nil
		}
		if !stopped {
			t.idle()
		}
		switch {
		case stopped:
			// Something else was asked of the tab meanwhile.
		case err != nil:
			t.say("Not exported: %v", err)
		default:
			t.say("%s written to %s as %s", plural(int(n), "row"), filepath.Base(path), format)
		}
	})
}

// importLocked says why nothing is imported into this table, or "".
func (t *dbTab) importLocked() string {
	switch {
	case t.table == nil:
		return "the table is not read yet"
	case t.se.Conn.ReadOnly:
		return "the connection is read-only"
	case t.table.Kind != database.KindTable:
		return "this is a " + t.table.Kind
	case t.nPending() > 0:
		return "apply or discard the changes of this page first"
	}
	return ""
}

// importFile checks a file against the table and, if it fits, asks
// before adding its rows.
func (t *dbTab) importFile(path string) {
	if why := t.importLocked(); why != "" {
		t.say("Not imported: %s", why)
		return
	}
	format := database.FormatOf(path)
	if format == "" || format == database.FormatSQL {
		t.say("Not imported: the file's name must end in .csv, .json or .jsonl")
		return
	}
	se, ref := t.se, t.ref
	t.say("Reading %s…", filepath.Base(path))
	go func() {
		var found *database.Imported
		f, err := os.Open(path)
		if err == nil {
			found, err = se.Import(context.Background(), f, ref, format, true)
			f.Close()
		}
		glib.IdleAdd(func() {
			if err != nil {
				t.say("Not imported: %s", strings.TrimPrefix(err.Error(), "database: "))
				return
			}
			if found.Rows == 0 {
				t.say("Not imported: %s has no rows", filepath.Base(path))
				return
			}
			t.say("%s fits the table: %s", filepath.Base(path), plural(int(found.Rows), "row"))
			win := &t.p.w.win.Window
			detail := fmt.Sprintf("From %s, into the columns %s.\nAll of them are added, or none if the server refuses one.",
				filepath.Base(path), strings.Join(found.Columns, ", "))
			if se.Conn.Environment == database.Production {
				choose(win, fmt.Sprintf("Import %s into %s on PRODUCTION?", plural(int(found.Rows), "row"), ref.Name), detail, []string{"Cancel", "Continue…"}, func(choice int) {
					if choice != 1 {
						return
					}
					prompt(win, "Type "+ref.Name+" to change production", "", "Import", func(text string) {
						if text != ref.Name {
							t.say("Nothing was imported: that is not the table's name")
							return
						}
						t.importNow(path, format)
					})
				})
				return
			}
			choose(win, fmt.Sprintf("Import %s into %s?", plural(int(found.Rows), "row"), ref.Name), detail, []string{"Cancel", "Import"}, func(choice int) {
				if choice == 1 {
					t.importNow(path, format)
				}
			})
		})
	}()
}

// importNow adds the file's rows and reads the page again.
func (t *dbTab) importNow(path, format string) {
	ctx := t.busy()
	se, ref := t.se, t.ref
	t.say("Importing…")
	go func() {
		var done *database.Imported
		f, err := os.Open(path)
		if err == nil {
			done, err = se.Import(ctx, f, ref, format, false)
			f.Close()
		}
		glib.IdleAdd(func() {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				t.idle()
				t.say("%s", strings.TrimPrefix(err.Error(), "database: "))
				return
			}
			t.counted = ""
			t.readPage(t.offset)
			t.applied = fmt.Sprintf("%s imported from %s", plural(int(done.Rows), "row"), filepath.Base(path))
			t.say("%s", t.applied)
		})
	}()
}

// exportFile writes what the last statement that answered with rows
// answers, by running it again: the grid holds only the first rows, cut
// to fit a screen. It runs outside the console's own connection, so it
// does not see what an open transaction has not committed.
func (c *dbConsole) exportFile(path string) {
	stmt := c.lastRows
	if stmt == "" || c.stop != nil {
		return
	}
	format := exportFormat(path)
	ctx, cancel := context.WithCancel(context.Background())
	c.stop = cancel
	c.spinner.Start()
	c.runBtn.SetSensitive(false)
	c.allBtn.SetSensitive(false)
	c.stopBtn.SetSensitive(true)
	c.exportBtn.SetSensitive(false)
	c.say("Exporting…")
	se, db := c.se, c.database
	writeRows(ctx, path, func(f io.Writer) (int64, error) { return se.ExportQuery(ctx, f, db, stmt, format, "result") }, func(n int64, err error) {
		stopped := ctx.Err() != nil
		cancel()
		c.stop = nil
		c.spinner.Stop()
		c.runBtn.SetSensitive(true)
		c.allBtn.SetSensitive(true)
		c.stopBtn.SetSensitive(false)
		c.exportBtn.SetSensitive(true)
		switch {
		case stopped:
			c.say("Stopped: nothing was exported")
		case err != nil:
			c.say("Not exported: %v", err)
		default:
			c.say("%s written to %s as %s", plural(int(n), "row"), filepath.Base(path), format)
		}
	})
}
