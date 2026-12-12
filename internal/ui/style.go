package ui

import (
	"github.com/diamondburned/gotk4/pkg/gdk/v4"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// appCSS is the one place that decides spacing and type sizes, so panels
// built at different times look like parts of the same window.
const appCSS = `
.pudim-rail { padding: 6px 4px; }
.pudim-flow > flowboxchild { padding: 0; }
.pudim-rail button {
	min-width: 58px; padding: 7px 2px; margin: 1px 0;
	border: none; box-shadow: none; background: none; border-radius: 8px;
}
.pudim-rail button label { font-size: 0.8em; }
.pudim-rail button:hover { background-color: alpha(@theme_fg_color, 0.07); }
.pudim-rail button:checked { background-color: alpha(#FFCC00, 0.20); }

.pudim-side-title { font-weight: 700; padding: 9px 12px 5px 12px; }
.pudim-tree, .pudim-tree row { background: none; }
.pudim-tree row { padding: 1px 4px; min-height: 22px; border-radius: 5px; margin: 0 4px; }
.pudim-tree row:hover { background-color: alpha(@theme_fg_color, 0.06); }
.pudim-tree row:selected { background-color: alpha(@theme_selected_bg_color, 0.25); color: @theme_fg_color; }

paned > separator {
	min-width: 5px; min-height: 5px;
	background-image: none; background-color: alpha(@theme_fg_color, 0.08);
}
paned > separator:hover { background-color: alpha(@theme_selected_bg_color, 0.7); }

notebook > header { padding: 0; border-width: 0 0 1px 0; }
notebook > header tab { padding: 3px 10px; min-height: 22px; }
notebook > header tab button { min-width: 0; min-height: 0; padding: 2px; }

/* Lists of many short rows: changed files, commits, dependencies. */
.pudim-list, .pudim-list row { background: none; }
.pudim-list row { padding: 0 2px; min-height: 0; border-radius: 5px; }
.pudim-list row:hover { background-color: alpha(@theme_fg_color, 0.06); }
.pudim-list row button { min-width: 22px; min-height: 22px; padding: 1px; }

.pudim-brand { font-weight: 800; }
.pudim-badge {
	background-color: #2f7fe0; color: white; border-radius: 7px;
	padding: 1px 7px; font-weight: 800;
}
.pudim-search { min-width: 300px; }
.pudim-compact .pudim-search { min-width: 90px; }
.pudim-search label { opacity: 0.7; }
.pudim-key {
	font-size: 0.9em; padding: 1px 6px;
	border-radius: 4px; background-color: alpha(@theme_fg_color, 0.1);
}
.pudim-status { padding: 3px 10px; font-size: 0.9em; }
.pudim-status > box { margin-left: 8px; opacity: 0.85; }

.pudim-th { font-size: 0.85em; font-weight: 700; opacity: 0.6; padding-bottom: 2px; }
.pudim-td-name { font-weight: 700; }
button.pudim-compact { min-height: 22px; padding: 1px 12px; font-size: 0.92em; }
.pudim-hint { opacity: 0.5; }
.pudim-tip { padding: 4px 2px; }
.pudim-tip-code { font-size: 0.92em; opacity: 0.8; }

.pudim-splash { background-color: #0B1426; }
progressbar.pudim-splash-bar > trough { min-height: 3px; border: none; border-radius: 2px; background-color: alpha(white, 0.16); }
progressbar.pudim-splash-bar > trough > progress { min-height: 3px; min-width: 24px; border: none; border-radius: 2px; background-color: #F2A23A; background-image: none; }

.pudim-tools { padding: 10px; }
.pudim-section { font-weight: 700; margin-top: 8px; }
.pudim-card {
	border: 1px solid alpha(@theme_fg_color, 0.13); border-radius: 8px; padding: 9px;
}
.pudim-value { font-family: monospace; font-size: 0.9em; }
.pudim-db-bar { padding: 5px 10px; }
.pudim-db-pager { padding: 4px 10px; }
.pudim-db-pager button { min-height: 22px; padding: 1px 10px; }
.pudim-env { font-size: 0.72em; font-weight: 800; padding: 1px 7px; border-radius: 4px;
  background-color: alpha(@theme_fg_color, 0.10); }
.pudim-env-production { background-color: #cf222e; color: #ffffff; }
.pudim-env-staging { background-color: #d4a72c; color: #1f2328; }
.pudim-env-development { background-color: alpha(#2da44e, 0.28); }
columnview.pudim-grid > header > button { padding: 3px 8px; font-weight: 600; font-size: 0.92em; }
columnview.pudim-grid > listview > row > cell { padding: 0; }
columnview.pudim-grid > listview > row > cell > label { padding: 2px 8px; }
.pudim-grid-current { box-shadow: inset 0 0 0 1px @theme_selected_bg_color; }
.pudim-grid-changed { background-color: alpha(#d4a72c, 0.28); }
.pudim-grid-new { background-color: alpha(#2da44e, 0.22); }
.pudim-grid-gone { background-color: alpha(#cf222e, 0.20); text-decoration: line-through; }
.pudim-db-filter { padding: 4px 10px; }
.pudim-db-filter button, .pudim-db-filter entry, .pudim-db-filter dropdown > button { min-height: 22px; padding-top: 1px; padding-bottom: 1px; }
.pudim-db-chip { border-radius: 10px; padding: 0 4px 0 9px; background-color: alpha(@theme_selected_bg_color, 0.22); font-size: 0.9em; }
.pudim-db-chip button { min-height: 16px; min-width: 16px; padding: 0; }
.pudim-db-pending { padding: 4px 10px; background-color: alpha(#d4a72c, 0.16); }
columnview.pudim-grid > listview > row { min-height: 22px; }
columnview.pudim-grid > listview > row:nth-child(even):not(:selected) { background-color: alpha(@theme_fg_color, 0.028); }
.pudim-grid-null { opacity: 0.45; font-style: italic; }
.pudim-api-bar { padding: 6px 10px; }
.pudim-method { font-family: monospace; font-size: 0.8em; font-weight: 800; }
.pudim-method-get, .pudim-method-head, .pudim-method-options { color: #2da44e; }
.pudim-method-post { color: #d4a72c; }
.pudim-method-put, .pudim-method-patch { color: #58a6ff; }
.pudim-method-delete { color: #f47067; }
.pudim-http { font-weight: 800; padding: 1px 8px; border-radius: 6px; }
.pudim-http-ok { background-color: alpha(#2da44e, 0.22); }
.pudim-http-redirect { background-color: alpha(#d4a72c, 0.25); }
.pudim-tests-failed { color: #f47067; font-weight: 700; }
.pudim-http-error { background-color: alpha(#f47067, 0.28); }
.pudim-welcome-title { font-size: 1.6em; font-weight: 800; }
`

func installStyle() {
	css := gtk.NewCSSProvider()
	css.LoadFromString(appCSS)
	gtk.StyleContextAddProviderForDisplay(gdk.DisplayGetDefault(), css, gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)
}
