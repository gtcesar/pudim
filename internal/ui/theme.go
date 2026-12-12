package ui

import (
	"sort"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/gtcesar/pudim/internal/settings"
)

// themeIDs lists the installed editor colour schemes, sorted.
func themeIDs() []string {
	ids := gtksource.StyleSchemeManagerGetDefault().SchemeIDs()
	sort.Strings(ids)
	return ids
}

// newThemePicker builds the toolbar control for choosing the editor theme.
func (w *window) newThemePicker() *gtk.DropDown {
	ids := themeIDs()
	drop := gtk.NewDropDownFromStrings(ids)
	drop.SetTooltipText("Editor theme")
	for i, id := range ids {
		if id == w.theme {
			drop.SetSelected(uint(i))
		}
	}
	drop.NotifyProperty("selected", func() {
		if i := int(drop.Selected()); i < len(ids) {
			w.setTheme(ids[i], true)
		}
	})
	return drop
}

// setTheme applies a colour scheme to every open editor, makes the rest of
// the window light or dark to match, and optionally remembers the choice.
// An unknown id is ignored, so a theme that was uninstalled does no harm.
func (w *window) setTheme(id string, remember bool) {
	scheme := gtksource.StyleSchemeManagerGetDefault().Scheme(id)
	if scheme == nil {
		return
	}
	w.theme = id
	for _, d := range w.docs {
		d.buf.SetStyleScheme(scheme)
	}
	if w.api != nil {
		w.api.retheme(scheme)
	}
	if w.db != nil {
		w.db.retheme(scheme)
	}
	// GtkSourceView 5 schemes declare their variant; older ones that say
	// nothing are treated as light.
	dark := scheme.Metadata("variant") == "dark"
	setChromeDark(dark)
	setIconsDark(dark)
	w.dark = dark
	if w.term != nil {
		w.term.retheme(w.dark)
	}

	if remember && w.settingsPath != "" {
		// Failing to remember a colour scheme is not worth a dialog.
		s := settings.Load(w.settingsPath)
		s.EditorTheme = id
		_ = settings.Save(w.settingsPath, s)
	}
}

// lightTheme is what a first run uses on a system set to a light
// appearance; settings.DefaultTheme is the dark counterpart.
const lightTheme = "Adwaita"

// systemPrefersDark reports the desktop's appearance as GTK sees it,
// read before the window overrides it. A desktop that states no
// preference, GNOME's default, is a light one. Where GTK cannot tell at
// all it counts as dark, which is what the IDE used before it looked.
func systemPrefersDark() bool {
	scheme, ok := gtk.SettingsGetDefault().ObjectProperty("gtk-interface-color-scheme").(gtk.InterfaceColorScheme)
	if !ok || scheme == gtk.InterfaceColorSchemeUnsupported {
		return true
	}
	return scheme == gtk.InterfaceColorSchemeDark
}

// builtInThemes are the themes GTK carries inside its own library.
var builtInThemes = map[string]bool{"Default": true, "Adwaita": true, "HighContrast": true}

// setChromeDark makes everything around the editor dark or light.
//
// GTK has two ways to ask. The current one, gtk-interface-color-scheme,
// makes GTK 4.22 load the theme again, and a theme that keeps its style
// in a resource file of its own, as Ubuntu's Yaru does, is then not
// found: the window comes up with no theme at all, see-through. So it is
// used only with the themes GTK carries itself, where it was seen to
// work. Any other theme gets the older gtk-application-prefer-dark-theme,
// which switches both ways without loading anything twice.
//
// Known limitation: the older one can ask for dark, not for light. With
// such a theme, on a desktop set to dark, a light editor theme leaves the
// rest of the window dark.
func setChromeDark(dark bool) {
	s := gtk.SettingsGetDefault()
	name, _ := s.ObjectProperty("gtk-theme-name").(string)
	if !builtInThemes[name] {
		s.SetObjectProperty("gtk-application-prefer-dark-theme", dark)
		return
	}
	scheme := gtk.InterfaceColorSchemeLight
	if dark {
		scheme = gtk.InterfaceColorSchemeDark
	}
	s.SetObjectProperty("gtk-interface-color-scheme", scheme)
}
