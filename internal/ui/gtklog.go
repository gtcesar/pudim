package ui

import (
	"context"
	"log/slog"
	"os"
	"runtime"
	"strings"

	"github.com/gtcesar/pudim/internal/product"
)

// gdkNoise lists messages GDK's macOS backend logs during ordinary use of a
// working application: frame-timing bookkeeping on every window, and an
// assertion each time a surface is hidden. They report nothing we can act
// on, and left in they bury the messages that matter.
//
// Each entry is the start of the message, matched only in the "Gdk" log
// domain and only on macOS. Anything else GTK says still gets through.
var gdkNoise = []string{
	"gdk_frame_timings_presented() called on skipped frame",
	"Duplicate call to gdk_frame_timings_presented()",
	"gdk_surface_thaw_updates: assertion 'surface->update_freeze_count > 0' failed",
}

func isGdkNoise(goos, domain, message string) bool {
	if domain != "Gdk" {
		return false
	}
	// On Linux the Vulkan loader tells, through GDK, every driver it
	// looked at: dozens of lines at each start, none of them a problem.
	if strings.HasPrefix(message, "Vulkan: Loader Message:") {
		return true
	}
	if goos != "darwin" {
		return false
	}
	for _, prefix := range gdkNoise {
		if strings.HasPrefix(message, prefix) {
			return true
		}
	}
	return false
}

// installLogFilter routes GLib's log, which the binding sends to slog's
// default logger, through a handler that drops the known noise. Setting
// PUDIM_DEBUG_GTK shows everything.
func installLogFilter() {
	if product.Getenv("DEBUG_GTK") != "" {
		return
	}
	// A fresh handler, not slog.Default().Handler(): wrapping the default
	// one and installing it as the default would log through itself.
	slog.SetDefault(slog.New(noiseFilter{slog.NewTextHandler(os.Stderr, nil)}))
}

type noiseFilter struct{ inner slog.Handler }

func (f noiseFilter) Enabled(ctx context.Context, level slog.Level) bool {
	return f.inner.Enabled(ctx, level)
}

func (f noiseFilter) Handle(ctx context.Context, r slog.Record) error {
	domain := ""
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "glib_domain" {
			domain = a.Value.String()
			return false
		}
		return true
	})
	if isGdkNoise(runtime.GOOS, domain, r.Message) {
		return nil
	}
	return f.inner.Handle(ctx, r)
}

func (f noiseFilter) WithAttrs(attrs []slog.Attr) slog.Handler {
	return noiseFilter{f.inner.WithAttrs(attrs)}
}

func (f noiseFilter) WithGroup(name string) slog.Handler {
	return noiseFilter{f.inner.WithGroup(name)}
}
