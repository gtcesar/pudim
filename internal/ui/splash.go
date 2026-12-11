package ui

import (
	"encoding/base64"
	"fmt"
	"html"
	"path/filepath"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/product"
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
  <path d="M 566 0 H 800 V 450 H 634 V 156 Q 634 138 626 121 Z" fill="#FFCC00"/>
  <ellipse cx="717" cy="384" rx="56" ry="5" fill="#000A66" fill-opacity="0.16"/>
  <image x="645" y="206" width="144" height="190" xlink:href="data:image/svg+xml;base64,%s"/>
  <image x="64" y="128" width="76" height="76" xlink:href="data:image/png;base64,%s"/>
  <g font-family="'Exo 2', 'Helvetica Neue', sans-serif">
    <text x="158" y="178" font-size="54" font-weight="800" fill="#FFFFFF">%s</text>
    <text x="160" y="206" font-size="16" font-weight="500" fill="#FFCC00">%s</text>
    <text x="66" y="292" font-size="12" fill="#FFFFFF" fill-opacity="0.75">Initializing workspace…</text>
    <text x="66" y="326" font-size="11" fill="#FFFFFF" fill-opacity="0.5">Workspace: %s</text>
    <text x="206" y="404" font-size="11" fill="#FFFFFF" fill-opacity="0.6">Open source · %s License · Powered by %s</text>
    <text x="66" y="52" font-size="11" fill="#FFFFFF" fill-opacity="0.45">v%s</text>
  </g>
  <image x="64" y="382" width="124" height="28.4" xlink:href="data:image/png;base64,%s"/>
</svg>`

// showSplash puts up the opening picture while the project window is
// built. It is skipped by the self-test and by PUDIM_NO_SPLASH.
func showSplash(app *gtk.Application, root string) *gtk.ApplicationWindow {
	win := gtk.NewApplicationWindow(app)
	win.SetDecorated(false)
	win.SetResizable(false)
	win.SetDefaultSize(800, 450)
	win.SetTitle(product.Name)
	win.AddCSSClass("pudim-splash")

	embed := func(name string) string {
		data, _ := brandFiles.ReadFile("brand/" + name)
		return base64.StdEncoding.EncodeToString(data)
	}
	// A long folder name must not run into the gold block.
	name := []rune(filepath.Base(root))
	if len(name) > 40 {
		name = append(name[:39], '…')
	}
	art := fmt.Sprintf(splashArt, embed("gopher.svg"), embed("tibras-symbol.png"),
		html.EscapeString(product.Name), html.EscapeString(product.Slogan),
		html.EscapeString(string(name)), html.EscapeString(product.License), html.EscapeString(product.Publisher),
		html.EscapeString(Version), embed("tibras-negative.png"))
	overlay := gtk.NewOverlay()
	if t, err := gdk.NewTextureFromBytes(glib.NewBytesWithGo([]byte(art))); err == nil {
		pic := gtk.NewPictureForPaintable(t)
		pic.SetContentFit(gtk.ContentFitCover)
		pic.SetCanShrink(true)
		overlay.SetChild(pic)
	}
	// A thin gold line on a visible track, under the status text. How
	// long the window takes is not known, so it pulses instead of filling.
	bar := gtk.NewProgressBar()
	bar.AddCSSClass("pudim-splash-bar")
	bar.SetHAlign(gtk.AlignStart)
	bar.SetVAlign(gtk.AlignStart)
	bar.SetMarginStart(66)
	bar.SetMarginTop(302)
	bar.SetSizeRequest(300, -1)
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
