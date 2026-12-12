package ui

import (
	"embed"
	"fmt"
	"os"
	"strings"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/product"
)

// The icons are Lucide's (ISC licence, see icons/LICENSE), embedded so the
// window looks the same on every system. Icon names from the desktop's
// theme are not used for the interface: which of them exist varies, and a
// missing one is drawn as a broken image.
//
//go:embed icons/*.svg
var iconFiles embed.FS

// Lucide icons are outlines in "currentColor". GTK recolours only filled
// symbolic icons, so the colour is put into the SVG here and every icon
// in use is drawn again when the window turns light or dark.
type iconUse struct {
	img        *gtk.Image
	name, tint string
}

var iconState = struct {
	dark   bool
	uses   map[uintptr]iconUse
	cache  map[string]*gdk.Texture
	warned bool
}{uses: map[uintptr]iconUse{}, cache: map[string]*gdk.Texture{}}

// iconColours are the tints by name: light scheme, then dark.
var iconColours = map[string][2]string{
	"":      {"#3b3f45", "#d6d8dc"},
	"dim":   {"#7b8088", "#8f949c"},
	"green": {"#1f883d", "#4ac26b"},
	"red":   {"#cf222e", "#f47067"},
	"amber": {"#9a6700", "#d4a72c"},
	"blue":  {"#0969da", "#58a6ff"},
	"white": {"#ffffff", "#ffffff"},
	// For the folders that say what they hold.
	"purple": {"#8250df", "#b392f0"},
	"orange": {"#bc4c00", "#f0883e"},
	"teal":   {"#0f766e", "#39c5bb"},
	"pink":   {"#bf3989", "#f778ba"},
}

func iconColour(tint string) string {
	c, ok := iconColours[tint]
	if !ok {
		c = iconColours[""]
	}
	if iconState.dark {
		return c[1]
	}
	return c[0]
}

// iconTexture draws an icon in a tint for the current scheme. It is
// rasterised at three times the largest size used, so it stays sharp on
// dense displays.
func iconTexture(name, tint string) *gdk.Texture {
	if name == "" {
		return nil // a row with no icon is not a missing file
	}
	colour := iconColour(tint)
	key := name + "|" + colour
	if t, ok := iconState.cache[key]; ok {
		return t
	}
	data, err := iconFiles.ReadFile("icons/" + name + ".svg")
	if err == nil {
		svg := strings.NewReplacer(`width="24"`, `width="72"`, `height="24"`, `height="72"`,
			`stroke="currentColor"`, `stroke="`+colour+`"`).Replace(string(data))
		var t *gdk.Texture
		if t, err = gdk.NewTextureFromBytes(glib.NewBytesWithGo([]byte(svg))); err == nil {
			iconState.cache[key] = t
			return t
		}
	}
	if !iconState.warned {
		iconState.warned = true
		fmt.Fprintf(os.Stderr, product.Command+": icon %q cannot be drawn: %v\n", name, err)
	}
	iconState.cache[key] = nil
	return nil
}

// setIcon shows an icon in img and keeps it in step with the scheme.
func setIcon(img *gtk.Image, name, tint string) {
	if t := iconTexture(name, tint); t != nil {
		img.SetFromPaintable(t)
	} else {
		img.Clear()
	}
	id := coreglib.BaseObject(img).Native()
	if _, known := iconState.uses[id]; !known {
		img.ConnectDestroy(func() { delete(iconState.uses, id) })
	}
	iconState.uses[id] = iconUse{img, name, tint}
}

func newIcon(name string, size int, tint string) *gtk.Image {
	img := gtk.NewImage()
	img.SetPixelSize(size)
	setIcon(img, name, tint)
	return img
}

// setIconsDark redraws every icon for a light or dark window.
func setIconsDark(dark bool) {
	if iconState.dark == dark {
		return
	}
	iconState.dark = dark
	for _, u := range iconState.uses {
		if t := iconTexture(u.name, u.tint); t != nil {
			u.img.SetFromPaintable(t)
		}
	}
}

// iconButton is a button showing only an icon; the tooltip names it.
func iconButton(icon, tooltip string, clicked func()) *gtk.Button {
	b := gtk.NewButton()
	b.SetChild(newIcon(icon, 16, ""))
	b.SetTooltipText(tooltip)
	b.ConnectClicked(clicked)
	return b
}

// textButton is a button with an icon and a word, for the actions that
// deserve to be read rather than guessed.
func textButton(icon, tint, text, tooltip string, clicked func()) *gtk.Button {
	box := gtk.NewBox(gtk.OrientationHorizontal, 6)
	box.Append(newIcon(icon, 16, tint))
	box.Append(gtk.NewLabel(text))
	b := gtk.NewButton()
	b.SetChild(box)
	b.SetTooltipText(tooltip)
	b.ConnectClicked(clicked)
	return b
}

// tabLabel is a notebook tab: an icon and a label the caller may update,
// for instance with a count.
func tabLabel(icon string, label *gtk.Label) *gtk.Box {
	box := gtk.NewBox(gtk.OrientationHorizontal, 6)
	box.Append(newIcon(icon, 14, "dim"))
	box.Append(label)
	return box
}

// fileIcon picks the icon for a file name.
func fileIcon(name string) string {
	switch {
	case strings.HasSuffix(name, ".go"):
		return "file-code"
	case name == "go.mod" || name == "go.sum" || name == "go.work":
		return "package"
	}
	return "file-text"
}

// folderKinds are the folders whose name says what is inside, by the
// conventions of Go projects and of the web frameworks used beside
// them: each has its own sign and colour in the tree, so the eye finds
// "database" or "public" without reading. Names are compared in lower
// case. Any other folder is the plain blue one.
var folderKinds = map[string][2]string{}

func init() {
	for kind, names := range map[[2]string][]string{
		{"folder-data", "amber"}:  {"database", "db", "migrations", "seeders", "seeds", "factories", "sql", "schema", "data"},
		{"folder-web", "green"}:   {"public", "static", "assets", "www", "web", "dist", "build", "out"},
		{"folder-check", "green"}: {"test", "tests", "testdata", "e2e", "spec", "specs", "__tests__"},
		{"folder-cog", "purple"}:  {"config", "configs", "conf", "settings", "bootstrap", "deploy", "deployments", "packaging", ".github", ".vscode", ".idea"},
		{"folder-code", "blue"}:   {"src", "app", "lib", "libs", "pkg", "cmd", "handlers", "controllers", "services", "providers", "jobs", "listeners", "middleware", "middlewares"},
		{"folder-box", "orange"}:  {"models", "model", "entities", "domain", "types", "dto", "dtos"},
		{"folder-route", "teal"}:  {"routes", "router", "routers", "api", "http", "grpc", "rpc", "graphql", "proto"},
		{"folder-view", "pink"}:   {"resources", "views", "templates", "components", "pages", "layouts", "ui", "styles", "css", "lang", "locales", "i18n"},
		{"folder-lock", "red"}:    {"internal", "private", "secrets", "certs", "auth", "security"},
		{"folder-term", "teal"}:   {"scripts", "bin", "tools", "hack", "console", "commands"},
		{"folder-doc", "blue"}:    {"docs", "doc", "documentation", "wiki", "examples", "mails", "mail"},
		{"folder-git", "orange"}:  {".git", ".githooks"},
		{"folder-dots", "dim"}:    {"node_modules", "vendor", "storage", "logs", "log", "tmp", "temp", "cache", ".cache", "coverage", "third_party"},
	} {
		for _, name := range names {
			folderKinds[name] = kind
		}
	}
}

// folderIcon picks the icon and the tint of a folder by its name.
func folderIcon(name string) (icon, tint string) {
	if kind, ok := folderKinds[strings.ToLower(name)]; ok {
		return kind[0], kind[1]
	}
	// The IDE's own folder is configuration, whatever it is called.
	if name == "."+product.Command {
		return "folder-cog", "purple"
	}
	return "folder", "blue"
}
