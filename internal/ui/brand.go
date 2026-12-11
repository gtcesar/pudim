package ui

import (
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/assets"
)

// The artwork lives in the assets package: the pudding is the IDE's mark,
// and TIBRAS signs the splash. See assets/branding/NOTICE for what belongs
// to whom.

var brandCache = map[string]*gdk.Texture{}

// brandTexture loads one of the embedded drawings, or nil.
func brandTexture(name string) *gdk.Texture {
	if t, ok := brandCache[name]; ok {
		return t
	}
	var t *gdk.Texture
	if data := assets.Read(name); data != nil {
		t, _ = gdk.NewTextureFromBytes(glib.NewBytesWithGo(data))
	}
	brandCache[name] = t
	return t
}

// brandMark is the application icon at a given size.
func brandMark(size int) *gtk.Image {
	img := gtk.NewImage()
	img.SetPixelSize(size)
	if t := brandTexture("icons/pudim-app-icon.svg"); t != nil {
		img.SetFromPaintable(t)
	}
	return img
}
