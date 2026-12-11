// Package assets holds the product's artwork: the source drawings the
// application shows, embedded in the binary. The exported PNG, ICNS and
// ICO files next to them are for packaging and are not embedded; see
// README.md in this folder for how they are produced.
package assets

import "embed"

// FS has the drawings the application itself uses.
//
//go:embed icons/pudim-app-icon.svg icons/pudim-app-icon-outline.svg
//go:embed branding/pudim-splash.svg branding/pudim-mascot.svg branding/pudim-wordmark.svg
//go:embed branding/tibras-negative.png
var FS embed.FS

// Read returns one embedded file, or nil if it is not there.
func Read(name string) []byte {
	data, _ := FS.ReadFile(name)
	return data
}
