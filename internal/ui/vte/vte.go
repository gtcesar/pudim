//go:build !novte && !windows

// Package vte is a small binding to VTE, GNOME's terminal emulator
// widget, in its GTK 4 flavour. gotk4 has none, so this wraps by hand the
// handful of calls the Terminal tab needs.
//
// VTE is LGPL and is linked dynamically. Build with the "novte" tag to
// leave it out; the Terminal tab then falls back to the plain command
// console.
//
// The shell runs in a pseudo-terminal that VTE owns, so it does not go
// through internal/process: that package has no terminal to offer, and an
// interactive shell is the kind of long-lived process the rule excepts.
// Kill hangs the shell up; the shell in turn hangs up its jobs, and the
// kernel does the same to the foreground job when the terminal goes away.
// A program that ignores SIGHUP (nohup, disown) survives, as it would in
// any terminal.
package vte

/*
#cgo pkg-config: vte-2.91-gtk4
#include <stdlib.h>
#include <stdint.h>
#include <signal.h>
#include <vte/vte.h>

extern void goforgeVteSpawned(VteTerminal *terminal, GPid pid, GError *error, gpointer data);
extern void goforgeVteExited(VteTerminal *terminal, int status, gpointer data);

// The Go side's handle travels as an integer: it is not a pointer, and
// cgo's checks should not take it for one.
static GtkWidget *goforge_vte_new(uintptr_t data) {
	GtkWidget *w = vte_terminal_new();
	g_signal_connect(w, "child-exited", G_CALLBACK(goforgeVteExited), (gpointer)data);
	return w;
}

static void goforge_vte_spawn(GtkWidget *w, const char *cwd, char **argv, char **envv, uintptr_t data) {
	vte_terminal_spawn_async(VTE_TERMINAL(w), VTE_PTY_DEFAULT, cwd, argv, envv, G_SPAWN_DEFAULT,
		NULL, NULL, NULL, -1, NULL, (VteTerminalSpawnAsyncCallback)goforgeVteSpawned, (gpointer)data);
}

static void goforge_vte_feed_child(GtkWidget *w, const char *text, gssize n) {
	vte_terminal_feed_child(VTE_TERMINAL(w), text, n);
}

static void goforge_vte_feed(GtkWidget *w, const char *text, gssize n) {
	vte_terminal_feed(VTE_TERMINAL(w), text, n);
}

static char *goforge_vte_text(GtkWidget *w) {
	return vte_terminal_get_text_format(VTE_TERMINAL(w), VTE_FORMAT_TEXT);
}

static void goforge_vte_copy(GtkWidget *w) {
	vte_terminal_copy_clipboard_format(VTE_TERMINAL(w), VTE_FORMAT_TEXT);
}

static void goforge_vte_paste(GtkWidget *w) { vte_terminal_paste_clipboard(VTE_TERMINAL(w)); }

static void goforge_vte_reset(GtkWidget *w) { vte_terminal_reset(VTE_TERMINAL(w), TRUE, TRUE); }

static gboolean goforge_vte_has_selection(GtkWidget *w) { return vte_terminal_get_has_selection(VTE_TERMINAL(w)); }

static void goforge_vte_setup(GtkWidget *w, const char *font, long scrollback) {
	VteTerminal *t = VTE_TERMINAL(w);
	vte_terminal_set_scrollback_lines(t, scrollback);
	vte_terminal_set_scroll_on_keystroke(t, TRUE);
	vte_terminal_set_mouse_autohide(t, TRUE);
	if (font != NULL) {
		PangoFontDescription *d = pango_font_description_from_string(font);
		vte_terminal_set_font(t, d);
		pango_font_description_free(d);
	}
}

// colours: foreground, background, then 16 palette entries, as strings
// gdk_rgba_parse understands.
static void goforge_vte_colours(GtkWidget *w, char **spec) {
	GdkRGBA c[18];
	for (int i = 0; i < 18; i++) {
		if (!gdk_rgba_parse(&c[i], spec[i])) return;
	}
	vte_terminal_set_colors(VTE_TERMINAL(w), &c[0], &c[1], &c[2], 16);
}

static void goforge_kill_group(GPid pid) { if (pid > 0) kill(-pid, SIGHUP); }
*/
import "C"

import (
	"errors"
	"runtime/cgo"
	"unsafe"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// Available reports that this build has VTE.
const Available = true

// Terminal is one terminal widget and the shell running in it.
type Terminal struct {
	// Widget goes into the window.
	Widget gtk.Widgetter
	ptr    *C.GtkWidget
	// handle lets the C callbacks find this value. It is never deleted:
	// a callback may still arrive while the widget is being destroyed,
	// and one small entry per terminal ever opened is the cheaper risk.
	handle cgo.Handle
	pid    int

	// OnSpawn is called when the shell has started, or failed to.
	OnSpawn func(err error)
	// OnExit is called when the shell ends, with its wait status.
	OnExit func(status int)
}

// New makes a terminal with nothing running in it. font is a Pango font
// description such as "Menlo 12", or empty for the default.
func New(font string, scrollback int) (*Terminal, error) {
	t := &Terminal{}
	t.handle = cgo.NewHandle(t)
	t.ptr = C.goforge_vte_new(C.uintptr_t(t.handle))
	if t.ptr == nil {
		t.handle.Delete()
		return nil, errors.New("vte: the widget could not be created")
	}
	// The new widget's floating reference becomes ours, as for any widget
	// gotk4 constructs.
	obj := coreglib.Take(unsafe.Pointer(t.ptr))
	w, ok := obj.Cast().(gtk.Widgetter)
	if !ok {
		// gotk4 does not know VteTerminal; any GtkWidget will do.
		w, ok = obj.CastType(gtk.GTypeWidget).(gtk.Widgetter)
	}
	if !ok {
		t.handle.Delete()
		return nil, errors.New("vte: the widget could not be handed to gotk4")
	}
	t.Widget = w
	var cfont *C.char
	if font != "" {
		cfont = C.CString(font)
		defer C.free(unsafe.Pointer(cfont))
	}
	C.goforge_vte_setup(t.ptr, cfont, C.long(scrollback))
	return t, nil
}

func cstrings(list []string) (**C.char, func()) {
	arr := C.malloc(C.size_t(len(list)+1) * C.size_t(unsafe.Sizeof(uintptr(0))))
	view := unsafe.Slice((**C.char)(arr), len(list)+1)
	for i, s := range list {
		view[i] = C.CString(s)
	}
	view[len(list)] = nil
	return (**C.char)(arr), func() {
		for i := range list {
			C.free(unsafe.Pointer(view[i]))
		}
		C.free(arr)
	}
}

// Spawn starts argv in the terminal, in dir, with env as its whole
// environment. The outcome arrives through OnSpawn.
func (t *Terminal) Spawn(dir string, argv, env []string) {
	cdir := C.CString(dir)
	defer C.free(unsafe.Pointer(cdir))
	cargv, freeArgv := cstrings(argv)
	defer freeArgv()
	cenv, freeEnv := cstrings(env)
	defer freeEnv()
	C.goforge_vte_spawn(t.ptr, cdir, cargv, cenv, C.uintptr_t(t.handle))
}

//export goforgeVteSpawned
func goforgeVteSpawned(_ *C.VteTerminal, pid C.GPid, gerr *C.GError, data C.gpointer) {
	t, ok := cgo.Handle(uintptr(data)).Value().(*Terminal)
	if !ok {
		return
	}
	var err error
	if gerr != nil {
		err = errors.New("vte: " + C.GoString(gerr.message))
	} else {
		t.pid = int(pid)
	}
	if t.OnSpawn != nil {
		t.OnSpawn(err)
	}
}

//export goforgeVteExited
func goforgeVteExited(_ *C.VteTerminal, status C.int, data C.gpointer) {
	t, ok := cgo.Handle(uintptr(data)).Value().(*Terminal)
	if !ok {
		return
	}
	t.pid = 0
	if t.OnExit != nil {
		t.OnExit(int(status))
	}
}

// Running reports whether the shell is alive.
func (t *Terminal) Running() bool { return t.pid != 0 }

// Send types text into the terminal, as the keyboard would.
func (t *Terminal) Send(text string) {
	c := C.CString(text)
	defer C.free(unsafe.Pointer(c))
	C.goforge_vte_feed_child(t.ptr, c, C.gssize(len(text)))
}

// Print writes text on the screen without sending it to the shell.
func (t *Terminal) Print(text string) {
	c := C.CString(text)
	defer C.free(unsafe.Pointer(c))
	C.goforge_vte_feed(t.ptr, c, C.gssize(len(text)))
}

// Text is what the terminal holds, scrollback included.
func (t *Terminal) Text() string {
	c := C.goforge_vte_text(t.ptr)
	if c == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(c))
	return C.GoString(c)
}

// HasSelection reports whether text is selected.
func (t *Terminal) HasSelection() bool { return C.goforge_vte_has_selection(t.ptr) != 0 }

// Copy puts the selection on the clipboard; Paste types the clipboard.
func (t *Terminal) Copy()  { C.goforge_vte_copy(t.ptr) }
func (t *Terminal) Paste() { C.goforge_vte_paste(t.ptr) }

// Reset clears the screen and the scrollback.
func (t *Terminal) Reset() { C.goforge_vte_reset(t.ptr) }

// SetColours sets foreground, background and the 16-colour palette, each
// a colour gdk_rgba_parse understands. It does nothing unless given
// exactly 18 valid colours.
func (t *Terminal) SetColours(colours []string) {
	if len(colours) != 18 {
		return
	}
	arr, free := cstrings(colours)
	defer free()
	C.goforge_vte_colours(t.ptr, arr)
}

// Kill hangs up the shell and everything in its process group.
func (t *Terminal) Kill() {
	if t.pid != 0 {
		C.goforge_kill_group(C.GPid(t.pid))
	}
}
