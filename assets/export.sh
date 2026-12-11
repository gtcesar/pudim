#!/bin/sh
# Renders the drawings in this folder to the files packaging needs: PNGs,
# the macOS .icns, the Windows .ico and the Linux icon-theme tree.
#
# Needs rsvg-convert (librsvg) and Go; the .icns step needs macOS's
# iconutil and is skipped elsewhere. Run it after changing an .svg and
# commit the result.
set -eu
cd "$(dirname "$0")"
ID=br.com.tibras.pudim
NIGHT='#0B1426'
LIGHT='#F5F7FA'
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# Application icon.
rsvg-convert -w 1024 icons/pudim-app-icon.svg -o icons/pudim-app-icon.png
for n in 16 24 32 48 64 128 256 512; do
	dir=icons/hicolor/${n}x${n}/apps
	mkdir -p "$dir"
	rsvg-convert -w "$n" icons/pudim-app-icon.svg -o "$dir/$ID.png"
done
mkdir -p icons/hicolor/scalable/apps icons/hicolor/symbolic/apps
cp icons/pudim-app-icon.svg "icons/hicolor/scalable/apps/$ID.svg"
cp icons/pudim-app-icon-outline.svg "icons/hicolor/symbolic/apps/$ID-symbolic.svg"

# The outline takes the text colour where it is used; these two are it
# already coloured, for places that cannot do that.
sed "s/currentColor/$NIGHT/" icons/pudim-app-icon-outline.svg | rsvg-convert -w 256 -o icons/pudim-app-icon-outline.png
sed "s/currentColor/$LIGHT/" icons/pudim-app-icon-outline.svg | rsvg-convert -w 256 -o icons/pudim-app-icon-outline-light.png

# Windows.
go run ./internal/mkico icons/pudim.ico \
	icons/hicolor/16x16/apps/$ID.png icons/hicolor/24x24/apps/$ID.png \
	icons/hicolor/32x32/apps/$ID.png icons/hicolor/48x48/apps/$ID.png \
	icons/hicolor/64x64/apps/$ID.png icons/hicolor/256x256/apps/$ID.png

# macOS.
if command -v iconutil >/dev/null 2>&1; then
	set=$tmp/pudim.iconset
	mkdir "$set"
	for n in 16 32 128 256 512; do
		rsvg-convert -w "$n" icons/pudim-app-icon.svg -o "$set/icon_${n}x${n}.png"
		rsvg-convert -w $((n * 2)) icons/pudim-app-icon.svg -o "$set/icon_${n}x${n}@2x.png"
	done
	iconutil -c icns "$set" -o icons/pudim.icns
fi

# Branding.
sed "s/currentColor/$NIGHT/g" branding/pudim-wordmark.svg | rsvg-convert -w 1320 -o branding/pudim-wordmark.png
sed "s/currentColor/$LIGHT/g" branding/pudim-wordmark.svg | rsvg-convert -w 1320 -o branding/pudim-wordmark-light.png
rsvg-convert -w 800 branding/pudim-mascot.svg -o branding/pudim-mascot.png
# The splash as the application shows it, with sample words.
sed -e 's/{tagline}/Native Go IDE/' -e 's/{workspace}/my-project/' -e 's/{version}/0.4.0/' -e 's/{license}/MIT/' \
	branding/pudim-splash.svg >branding/.splash-sample.svg
rsvg-convert -w 1600 branding/.splash-sample.svg -o branding/pudim-splash.png
rm branding/.splash-sample.svg
rsvg-convert -w 1600 pudim-brand-board.svg -o branding/pudim-brand-board.png
