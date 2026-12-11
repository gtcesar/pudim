package ui

import (
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// appCSS is the one place that decides spacing and type sizes, so panels
// built at different times look like parts of the same window.
const appCSS = `
.goforge-rail { padding: 6px 4px; }
.goforge-rail button {
	min-width: 58px; padding: 7px 2px; margin: 1px 0;
	border: none; box-shadow: none; background: none; border-radius: 8px;
}
.goforge-rail button label { font-size: 0.8em; }
.goforge-rail button:hover { background-color: alpha(@theme_fg_color, 0.07); }
.goforge-rail button:checked { background-color: alpha(#FFCC00, 0.20); }

.goforge-side-title { font-weight: 700; padding: 9px 12px 5px 12px; }
.goforge-tree, .goforge-tree row { background: none; }
.goforge-tree row { padding: 1px 4px; min-height: 22px; border-radius: 5px; margin: 0 4px; }
.goforge-tree row:hover { background-color: alpha(@theme_fg_color, 0.06); }
.goforge-tree row:selected { background-color: alpha(@theme_selected_bg_color, 0.25); color: @theme_fg_color; }

paned > separator {
	min-width: 5px; min-height: 5px;
	background-image: none; background-color: alpha(@theme_fg_color, 0.08);
}
paned > separator:hover { background-color: alpha(@theme_selected_bg_color, 0.7); }

notebook > header { padding: 0; border-width: 0 0 1px 0; }
notebook > header tab { padding: 3px 10px; min-height: 22px; }
notebook > header tab button { min-width: 0; min-height: 0; padding: 2px; }

/* Lists of many short rows: changed files, commits, dependencies. */
.goforge-list, .goforge-list row { background: none; }
.goforge-list row { padding: 0 2px; min-height: 0; border-radius: 5px; }
.goforge-list row:hover { background-color: alpha(@theme_fg_color, 0.06); }
.goforge-list row button { min-width: 22px; min-height: 22px; padding: 1px; }

.goforge-brand { font-weight: 800; }
.goforge-badge {
	background-color: #2f7fe0; color: white; border-radius: 7px;
	padding: 1px 7px; font-weight: 800;
}
.goforge-search { min-width: 300px; }
.goforge-search label { opacity: 0.7; }
.goforge-key {
	font-size: 0.9em; padding: 1px 6px;
	border-radius: 4px; background-color: alpha(@theme_fg_color, 0.1);
}
.goforge-status { padding: 3px 10px; font-size: 0.9em; }
.goforge-status > box { margin-left: 8px; opacity: 0.85; }

.goforge-th { font-size: 0.85em; font-weight: 700; opacity: 0.6; padding-bottom: 2px; }
.goforge-td-name { font-weight: 700; }
button.goforge-compact { min-height: 22px; padding: 1px 12px; font-size: 0.92em; }
.goforge-hint { opacity: 0.5; }

.goforge-splash { background-color: #000A66; }
progressbar.goforge-splash-bar > trough { min-height: 3px; border: none; border-radius: 2px; background-color: alpha(white, 0.16); }
progressbar.goforge-splash-bar > trough > progress { min-height: 3px; min-width: 24px; border: none; border-radius: 2px; background-color: #FFCC00; background-image: none; }

.goforge-tools { padding: 10px; }
.goforge-section { font-weight: 700; margin-top: 8px; }
.goforge-card {
	border: 1px solid alpha(@theme_fg_color, 0.13); border-radius: 8px; padding: 9px;
}
.goforge-value { font-family: monospace; font-size: 0.9em; }
.goforge-welcome-title { font-size: 1.6em; font-weight: 800; }
`

func installStyle() {
	css := gtk.NewCSSProvider()
	css.LoadFromString(appCSS)
	gtk.StyleContextAddProviderForDisplay(gdk.DisplayGetDefault(), css, gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)
}
