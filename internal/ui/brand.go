package ui

import (
	"embed"

	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// GoForge is a TIBRAS open source project and carries its identity: the
// pennant as the IDE's mark, navy and gold as its colours. The images come
// from the TIBRAS brand manual and remain TIBRAS's; they are not covered
// by the licence of the code.
//
//go:embed brand/*
var brandFiles embed.FS

var brandCache = map[string]*gdk.Texture{}

// brandTexture loads one of the embedded brand images, or nil.
func brandTexture(name string) *gdk.Texture {
	if t, ok := brandCache[name]; ok {
		return t
	}
	var t *gdk.Texture
	if data, err := brandFiles.ReadFile("brand/" + name); err == nil {
		t, _ = gdk.NewTextureFromBytes(glib.NewBytesWithGo(data))
	}
	brandCache[name] = t
	return t
}

// brandMark is the pennant at a given size.
func brandMark(size int) *gtk.Image {
	img := gtk.NewImage()
	img.SetPixelSize(size)
	if t := brandTexture("tibras-symbol.png"); t != nil {
		img.SetFromPaintable(t)
	}
	return img
}
