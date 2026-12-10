// Package ui is the GTK4 front end. It holds no business logic: everything
// it does goes through the same internal packages the CLI and the MCP server
// use.
package ui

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

	"goforge/internal/lsp"
)

// Run opens the editor window on the file at path and blocks until the
// application quits. It returns the process exit code.
func Run(path string) int {
	path, err := filepath.Abs(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "goforge:", err)
		return 1
	}
	src, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "goforge:", err)
		return 1
	}

	start := time.Now()
	app := gtk.NewApplication("org.tibras.goforge", gio.ApplicationNonUnique)
	app.ConnectActivate(func() { activate(app, path, string(src), start) })
	// Pass no arguments to GTK: the command line is ours.
	return app.Run(nil)
}

func activate(app *gtk.Application, path, src string, start time.Time) {
	gtksource.Init()

	buf := gtksource.NewBuffer(nil)
	if lang := gtksource.LanguageManagerGetDefault().GuessLanguage(filepath.Base(path), ""); lang != nil {
		buf.SetLanguage(lang)
	}
	if scheme := gtksource.StyleSchemeManagerGetDefault().Scheme("Adwaita-dark"); scheme != nil {
		buf.SetStyleScheme(scheme)
	}
	buf.SetText(src)

	view := gtksource.NewViewWithBuffer(buf)
	view.SetMonospace(true)
	view.SetShowLineNumbers(true)
	view.SetHighlightCurrentLine(true)
	view.SetAutoIndent(true)
	view.SetTabWidth(4)

	scroll := gtk.NewScrolledWindow()
	scroll.SetChild(view)

	win := gtk.NewApplicationWindow(app)
	win.SetTitle("GoForge — " + filepath.Base(path))
	win.SetDefaultSize(1100, 720)
	win.SetChild(scroll)
	win.Present()

	if filepath.Ext(path) == ".go" {
		go startLSP(app, view, buf, path, src)
	}

	// GOFORGE_DEBUG_STARTUP prints the time to the first idle after the
	// window is presented, which approximates time-to-first-frame.
	if os.Getenv("GOFORGE_DEBUG_STARTUP") != "" {
		glib.IdleAdd(func() {
			fmt.Printf("startup: %s\n", time.Since(start).Round(time.Millisecond))
		})
	}
}

// startLSP launches gopls off the main thread and, once it is ready, hooks
// completion and document sync into the view on the main thread.
func startLSP(app *gtk.Application, view *gtksource.View, buf *gtksource.Buffer, path, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := lsp.Start(ctx, filepath.Dir(path))
	if err == nil {
		err = client.DidOpen(path, text)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "goforge: gopls:", err)
		return
	}

	glib.IdleAdd(func() {
		app.ConnectShutdown(func() { client.Close() })

		version := 1
		buf.ConnectChanged(func() {
			version++
			s, e := buf.Bounds()
			client.DidChange(path, version, buf.Text(s, e, true))
		})
		view.Completion().AddProvider(newProvider(client, path).iface())

		if os.Getenv("GOFORGE_SELFTEST") != "" {
			selfTest(app, view, buf)
		}
	})
}

// selfTest appends "var _ = os." to the buffer and opens the completion
// popup, then quits. With GOFORGE_SELFTEST set, the provider logs what it
// produced, so completion can be checked without a person at the keyboard.
func selfTest(app *gtk.Application, view *gtksource.View, buf *gtksource.Buffer) {
	_, end := buf.Bounds()
	buf.Insert(end, "\nvar _ = os.")
	_, end = buf.Bounds()
	buf.PlaceCursor(end)
	view.GrabFocus()
	view.Completion().Show()
	glib.TimeoutAdd(2500, func() bool { app.Quit(); return false })
}
