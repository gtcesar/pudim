package ui

import (
	"encoding/base64"
	"html"
	"path/filepath"
	"strings"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/assets"
	"github.com/gtcesar/pudim/internal/product"
)

// splashMillis is how long the splash stays once the project window is
// up: long enough to be read, short enough not to be waited for.
const splashMillis = 1400

// Version is the IDE's version, set by the command before Run.
var Version = "dev"

// splashArt fills in the opening picture, assets/branding/pudim-splash.svg:
// the words in braces, and the two pictures it refers to by file name,
// which a texture loaded from memory cannot follow.
//
// Known limitation: the words use a rounded typeface when the machine has
// one of those the drawing names, and the system's sans-serif otherwise.
// The name itself is drawn, not typeset, and always looks the same.
func splashArt(workspace string) []byte {
	inline := func(name, mime string) string {
		return `xlink:href="data:` + mime + `;base64,` +
			base64.StdEncoding.EncodeToString(assets.Read("branding/"+name)) + `"`
	}
	return []byte(strings.NewReplacer(
		`xlink:href="pudim-mascot.svg"`, inline("pudim-mascot.svg", "image/svg+xml"),
		`xlink:href="tibras-negative.png"`, inline("tibras-negative.png", "image/png"),
		"{tagline}", html.EscapeString(product.Tagline),
		"{workspace}", html.EscapeString(workspace),
		"{version}", html.EscapeString(Version),
		"{license}", html.EscapeString(product.License),
	).Replace(string(assets.Read("branding/pudim-splash.svg"))))
}

// showSplash puts up the opening picture while the project window is
// built. It is skipped by the self-test and by PUDIM_NO_SPLASH.
func showSplash(app *gtk.Application, root string) *gtk.ApplicationWindow {
	win := gtk.NewApplicationWindow(app)
	win.SetDecorated(false)
	win.SetResizable(false)
	win.SetDefaultSize(800, 450)
	win.SetTitle(product.Name)
	win.AddCSSClass("pudim-splash")

	// A long folder name must not run into the picture.
	name := []rune(filepath.Base(root))
	if len(name) > 34 {
		name = append(name[:33], '…')
	}
	overlay := gtk.NewOverlay()
	if t, err := gdk.NewTextureFromBytes(glib.NewBytesWithGo(splashArt(string(name)))); err == nil {
		pic := gtk.NewPictureForPaintable(t)
		pic.SetContentFit(gtk.ContentFitCover)
		pic.SetCanShrink(true)
		overlay.SetChild(pic)
	}
	// A thin caramel line on a visible track, under the status text. How
	// long the window takes is not known, so it pulses instead of filling.
	bar := gtk.NewProgressBar()
	bar.AddCSSClass("pudim-splash-bar")
	bar.SetHAlign(gtk.AlignStart)
	bar.SetVAlign(gtk.AlignStart)
	bar.SetMarginStart(76)
	bar.SetMarginTop(328)
	bar.SetSizeRequest(280, -1)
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
