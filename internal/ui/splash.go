package ui

import (
	"encoding/base64"
	"fmt"
	"html"
	"path/filepath"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// splashMillis is how long the splash stays once the project window is
// up: long enough to be read, short enough not to be waited for.
const splashMillis = 1400

// Version is the IDE's version, set by the command before Run.
var Version = "dev"

// splashArt is the opening picture, drawn at 800x450 and rendered at
// twice that for dense screens. It follows the TIBRAS brand manual: flat
// navy (#000A66) and gold (#FFCC00), the gold block with its cut corner,
// Exo 2 for the words, the logotype unaltered with clear space around it.
//
// Known limitations: Exo 2 is used when the machine has it installed,
// otherwise the words fall back to the system's sans-serif. The TIBRAS
// logotype is a signature here, 124 points wide, which on a screen that
// is not dense is under the 300 pixels the manual asks for.
const splashArt = `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="1600" height="900" viewBox="0 0 800 450">
  <rect width="800" height="450" fill="#000A66"/>
  <path d="M 612 70 H 800 V 450 H 634 V 176 Q 634 165 629 155 L 596 92 Q 585 70 612 70 Z" fill="#FFCC00"/>
  <image x="610" y="196" width="150" height="198" xlink:href="data:image/svg+xml;base64,%s"/>
  <image x="64" y="128" width="76" height="76" xlink:href="data:image/png;base64,%s"/>
  <g font-family="'Exo 2', 'Helvetica Neue', sans-serif">
    <text x="158" y="178" font-size="54" font-weight="800" fill="#FFFFFF">GoForge</text>
    <text x="160" y="206" font-size="16" font-weight="500" fill="#FFCC00">Fast. Native. Built for Go.</text>
    <text x="66" y="296" font-size="12" fill="#FFFFFF" fill-opacity="0.72">Initializing workspace…</text>
    <text x="66" y="318" font-size="11" fill="#FFFFFF" fill-opacity="0.45">%s</text>
    <text x="206" y="404" font-size="11" fill="#FFFFFF" fill-opacity="0.6">Open source · MIT License · Powered by TIBRAS</text>
    <text x="66" y="52" font-size="11" fill="#FFFFFF" fill-opacity="0.45">v%s</text>
  </g>
  <image x="64" y="382" width="124" height="28.4" xlink:href="data:image/png;base64,%s"/>
</svg>`

// showSplash puts up the opening picture while the project window is
// built. It is skipped by the self-test and by GOFORGE_NO_SPLASH.
func showSplash(app *gtk.Application, root string) *gtk.ApplicationWindow {
	win := gtk.NewApplicationWindow(app)
	win.SetDecorated(false)
	win.SetResizable(false)
	win.SetDefaultSize(800, 450)
	win.SetTitle("GoForge")
	win.AddCSSClass("goforge-splash")

	embed := func(name string) string {
		data, _ := brandFiles.ReadFile("brand/" + name)
		return base64.StdEncoding.EncodeToString(data)
	}
	art := fmt.Sprintf(splashArt, embed("gopher.svg"), embed("tibras-symbol.png"),
		html.EscapeString(filepath.Base(root)), html.EscapeString(Version), embed("tibras-negative.png"))
	overlay := gtk.NewOverlay()
	if t, err := gdk.NewTextureFromBytes(glib.NewBytesWithGo([]byte(art))); err == nil {
		pic := gtk.NewPictureForPaintable(t)
		pic.SetContentFit(gtk.ContentFitCover)
		pic.SetCanShrink(true)
		overlay.SetChild(pic)
	}
	// A thin gold line that moves while the window behind is built: how
	// long that takes is not known, so it pulses instead of filling.
	bar := gtk.NewProgressBar()
	bar.AddCSSClass("goforge-splash-bar")
	bar.SetVAlign(gtk.AlignEnd)
	bar.SetPulseStep(0.08)
	overlay.AddOverlay(bar)
	gone := false
	win.ConnectDestroy(func() { gone = true })
	glib.TimeoutAdd(40, func() bool {
		if gone {
			return false
		}
		bar.Pulse()
		return true
	})
	win.SetChild(overlay)
	win.Present()
	return win
}
