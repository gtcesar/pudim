# Pudim artwork

The sources are the `.svg` files. Everything else here is rendered from
them by `./export.sh` (needs `rsvg-convert` and Go; the `.icns` step
needs macOS) and committed, so packaging needs no tools.

| File | What it is |
|---|---|
| `icons/pudim-app-icon.svg` | The application icon: a pudding on Go blue |
| `icons/pudim-app-icon-outline.svg` | The same in one colour (`currentColor`), for menus, title bars, favicons |
| `branding/pudim-wordmark.svg` | The name, drawn as strokes: needs no font. Takes `currentColor` |
| `branding/pudim-mascot.svg` | The mascot: a gopher in a hoodie eating a pudding |
| `branding/pudim-splash.svg` | The opening picture. A template: the application fills in the words in braces |
| `pudim-brand-board.svg` | The brand board, composed from the files above |
| `icons/pudim.icns`, `icons/pudim.ico`, `icons/hicolor/` | The icon for macOS, Windows and Linux |
| `branding/*.png`, `icons/*.png` | PNG exports |

## Palette

| Name | Hex | Use |
|---|---|---|
| Go Blue | `#00ADD8` | The brand colour; `#19C2EC` on dark backgrounds |
| Night | `#0B1426` | Splash and brand backgrounds |
| Surface | `#121E36` | Cards on Night |
| Panel | `#1B2A4A` | Borders and raised areas on Night |
| Caramel | `#D9801F` | The accent; `#F2A23A` for thin lines on dark |
| Custard | `#F6CE6A` | The pudding |
| Cream | `#FFF4D6` | The plate, soft highlights |
| Off-white | `#F5F7FA` | Text on dark |

## In the application

`assets.go` embeds the drawings the IDE shows. The splash
(`internal/ui/splash.go`) and the mark in the header
(`internal/ui/brand.go`) read them from there.

## In packages

A window's icon in the dock, taskbar or launcher comes from how the
application is installed, not from the running program:

- **macOS:** put `icons/pudim.icns` in the bundle's `Contents/Resources`
  and use `packaging/macos/Info.plist`.
- **Linux:** install `icons/hicolor` under `share/icons` and
  `packaging/linux/br.com.tibras.pudim.desktop` under
  `share/applications`. The file names match the application id, which is
  how the desktop finds the icon for the window.
- **Windows:** `icons/pudim.ico` has to be linked into the executable as
  a resource (for example with `go-winres` or `windres`).

Known limitations: no installer or bundle is built yet, so none of the
three has been tried in a real package; run from a terminal, the window
has the system's generic icon. The words on the splash use a rounded
typeface only where one is installed.
