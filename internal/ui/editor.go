// Phase 0 proof of concept: a GTK4 window with a GtkSourceView editor that
// opens a real Go file. Used to validate the gotk4 bindings on macOS ARM64
// and to measure build time, startup time and memory.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"goforge-poc/editor/lsp"
)

var start = time.Now()

func main() {
	path := "main.go"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}
	path, err := filepath.Abs(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "goforge-poc:", err)
		os.Exit(1)
	}

	app := gtk.NewApplication("org.tibras.goforge.poc", gio.ApplicationNonUnique)
	app.ConnectActivate(func() { activate(app, path) })
	// Pass no arguments to GTK: the file path is ours.
	if code := app.Run(nil); code > 0 {
		os.Exit(code)
	}
}

func activate(app *gtk.Application, path string) {
	gtksource.Init()

	src, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "goforge-poc:", err)
		os.Exit(1)
	}

	buf := gtksource.NewBuffer(nil)
	if lang := gtksource.LanguageManagerGetDefault().GuessLanguage(filepath.Base(path), ""); lang != nil {
		buf.SetLanguage(lang)
	}
	if scheme := gtksource.StyleSchemeManagerGetDefault().Scheme("Adwaita-dark"); scheme != nil {
		buf.SetStyleScheme(scheme)
	}
	buf.SetText(string(src))

	view := gtksource.NewViewWithBuffer(buf)
	view.SetMonospace(true)
	view.SetShowLineNumbers(true)
	view.SetHighlightCurrentLine(true)
	view.SetAutoIndent(true)
	view.SetTabWidth(4)

	scroll := gtk.NewScrolledWindow()
	scroll.SetChild(view)

	win := gtk.NewApplicationWindow(app)
	win.SetTitle("GoForge PoC — " + filepath.Base(path))
	win.SetDefaultSize(1100, 720)
	win.SetChild(scroll)
	win.Present()

	if filepath.Ext(path) == ".go" {
		go startLSP(app, view, buf, path, string(src))
	}

	// First idle after present approximates time-to-first-frame.
	glib.IdleAdd(func() {
		fmt.Printf("startup: %s\n", time.Since(start).Round(time.Millisecond))
		if os.Getenv("GOFORGE_POC_EXIT") != "" {
			glib.TimeoutAdd(1500, func() bool { app.Quit(); return false })
		}
	})
}

// startLSP launches gopls off the main thread and, once it is ready, hooks
// completion and document sync into the view on the main thread.
func startLSP(app *gtk.Application, view *gtksource.View, buf *gtksource.Buffer, path, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	began := time.Now()
	client, err := lsp.Start(ctx, filepath.Dir(path))
	if err == nil {
		err = client.DidOpen(path, text)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "goforge-poc: gopls:", err)
		return
	}
	fmt.Printf("gopls ready: %s\n", time.Since(began).Round(time.Millisecond))

	glib.IdleAdd(func() {
		app.ConnectShutdown(func() { client.Close() })

		version := 1
		buf.ConnectChanged(func() {
			version++
			s, e := buf.Bounds()
			client.DidChange(path, version, buf.Text(s, e, true))
		})
		view.Completion().AddProvider(newProvider(client, path).iface())

		if os.Getenv("GOFORGE_POC_SELFTEST") != "" {
			selfTest(app, view, buf)
		}
	})
}

// selfTest types "os." at the end of the buffer's first function-free spot
// and opens the completion popup, so the provider can be exercised without a
// person at the keyboard. The provider logs what it produced.
func selfTest(app *gtk.Application, view *gtksource.View, buf *gtksource.Buffer) {
	_, end := buf.Bounds()
	buf.Insert(end, "\nvar _ = os.")
	_, end = buf.Bounds()
	buf.PlaceCursor(end)
	view.GrabFocus()
	view.Completion().Show()
	glib.TimeoutAdd(2500, func() bool { app.Quit(); return false })
}
