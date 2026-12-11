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

// splashArt is the opening picture, drawn at 640x380 and rendered at
// twice that for dense screens. It follows the TIBRAS brand manual: flat
// navy (#000A66) and gold (#FFCC00), the gold block with its cut corner,
// Exo 2 for the words, the logotype unaltered with clear space around it.
//
// Known limitation: Exo 2 is used when the machine has it installed;
// otherwise the words fall back to the system's sans-serif.
const splashArt = `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="1280" height="760" viewBox="0 0 640 380">
  <rect width="640" height="380" fill="#000A66"/>
  <path d="M 462 44 H 640 V 380 H 486 V 156 Q 486 144 480 133 L 444 66 Q 432 44 462 44 Z" fill="#FFCC00"/>
  <image x="452" y="126" width="178" height="235" xlink:href="data:image/svg+xml;base64,%s"/>
  <image x="48" y="90" width="72" height="72" xlink:href="data:image/png;base64,%s"/>
  <g font-family="'Exo 2', 'Helvetica Neue', sans-serif">
    <text x="136" y="138" font-size="50" font-weight="800" fill="#FFFFFF">GoForge</text>
    <text x="138" y="164" font-size="15" font-weight="500" fill="#FFCC00">A fast, native IDE for Go</text>
    <text x="50" y="214" font-size="12" fill="#FFFFFF" fill-opacity="0.7">Opening %s…</text>
  </g>
  <image x="48" y="290" width="200" height="45.8" xlink:href="data:image/png;base64,%s"/>
</svg>`

// showSplash puts up the opening picture while the project window is
// built. It is skipped by the self-test and by GOFORGE_NO_SPLASH.
func showSplash(app *gtk.Application, root string) *gtk.ApplicationWindow {
	win := gtk.NewApplicationWindow(app)
	win.SetDecorated(false)
	win.SetResizable(false)
	win.SetDefaultSize(640, 380)
	win.SetTitle("GoForge")
	win.AddCSSClass("goforge-splash")

	embed := func(name string) string {
		data, _ := brandFiles.ReadFile("brand/" + name)
		return base64.StdEncoding.EncodeToString(data)
	}
	art := fmt.Sprintf(splashArt, embed("gopher.svg"), embed("tibras-symbol.png"),
		html.EscapeString(filepath.Base(root)), embed("tibras-negative.png"))
	if t, err := gdk.NewTextureFromBytes(glib.NewBytesWithGo([]byte(art))); err == nil {
		pic := gtk.NewPictureForPaintable(t)
		pic.SetContentFit(gtk.ContentFitCover)
		pic.SetCanShrink(true)
		win.SetChild(pic)
	}
	win.Present()
	return win
}
