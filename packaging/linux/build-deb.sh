#!/bin/bash
# Builds dist/pudim_<version>_<arch>.deb on a Debian or Ubuntu machine.
#
# Run it on the system the package is for (it was written for Ubuntu
# 26.04): Pudim links to that system's GTK, so it cannot be built on
# another one. Run from anywhere: packaging/linux/build-deb.sh
#
# It installs nothing. When something it needs is missing it says which
# command installs it and stops.
#
# The package carries the program, its menu entry and its icons. GTK,
# GtkSourceView and VTE (the terminal) come from the system, as
# dependencies of the package. Go
# is only recommended, not carried: an IDE for Go uses the go, gopls and
# dlv of the machine.
#
# go.mod asks for a Go that may be newer than the system's; the go
# command then fetches that one by itself, which needs the network.
#
# The first build compiles the GTK bindings and takes a long while, ten
# minutes or more; the ones after it take seconds.
#
# MAINTAINER="Name <address>" names who answers for the package; the
# project has no address of its own to put there.
#
# Known limitations: not signed, no repository to update from (install
# the next version the same way), and built for the architecture of this
# machine only.
set -euo pipefail

cd "$(dirname "$0")/../.."
ROOT=$PWD

missing=()
for tool in go gcc pkg-config dpkg-deb; do
	command -v "$tool" >/dev/null || missing+=("$tool")
done
if [ ${#missing[@]} -eq 0 ] && ! pkg-config --exists gtk4 gtksourceview-5 vte-2.91-gtk4 gobject-introspection-1.0; then
	missing+=("the development files of GTK 4, GtkSourceView 5, VTE or GObject introspection")
fi
if [ ${#missing[@]} -gt 0 ]; then
	echo "Missing: ${missing[*]}" >&2
	echo "Install what the build needs with:" >&2
	echo "  sudo apt install golang-go gcc pkg-config dpkg-dev libgtk-4-dev libgtksourceview-5-dev libvte-2.91-gtk4-dev libgirepository1.0-dev" >&2
	exit 1
fi
echo "GTK $(pkg-config --modversion gtk4), GtkSourceView $(pkg-config --modversion gtksourceview-5), VTE $(pkg-config --modversion vte-2.91-gtk4), $(go version | cut -d' ' -f3)"

STAGE=$(mktemp -d)
trap 'rm -rf "$STAGE"' EXIT
PKG=$STAGE/pkg
mkdir -p "$PKG/DEBIAN" "$PKG/usr/bin" "$PKG/usr/share/applications" "$PKG/usr/share/doc/pudim"

# The program. A release build is asked for with VERSION=0.5.2; without
# it the version is the development one, with the commit.
LDFLAGS="-s -w"
if [ -n "${VERSION:-}" ]; then
	LDFLAGS="$LDFLAGS -X main.version=$VERSION"
fi
go build -trimpath -ldflags "$LDFLAGS" -o "$PKG/usr/bin/pudim" ./cmd/pudim

# "pudim 0.5.2-dev+abc1234" is 0.5.2~dev+abc1234 for dpkg, so that the
# release sorts after its development builds.
SHOWN=$("$PKG/usr/bin/pudim" version | awk '{print $2}')
DEBVERSION=$(echo "$SHOWN" | sed 's/-/~/')
ARCH=$(dpkg --print-architecture)

install -m 644 packaging/linux/br.com.tibras.pudim.desktop "$PKG/usr/share/applications/"
mkdir -p "$PKG/usr/share/icons"
cp -R assets/icons/hicolor "$PKG/usr/share/icons/"
install -m 644 LICENSE "$PKG/usr/share/doc/pudim/copyright"
install -m 644 assets/branding/NOTICE "$PKG/usr/share/doc/pudim/NOTICE"
find "$PKG/usr" -type d -exec chmod 755 {} +
find "$PKG/usr/share" -type f -exec chmod 644 {} +

# The libraries the program links to, as the packages that carry them.
# dpkg-shlibdeps wants a debian/control beside it; without the tool the
# libraries the program is built on are named.
DEPENDS="libgtk-4-1, libgtksourceview-5-0, libvte-2.91-gtk4-0"
if command -v dpkg-shlibdeps >/dev/null; then
	mkdir -p "$STAGE/debian"
	printf 'Source: pudim\n\nPackage: pudim\nArchitecture: any\n' > "$STAGE/debian/control"
	if found=$(cd "$STAGE" && dpkg-shlibdeps -O pkg/usr/bin/pudim 2>/dev/null | sed -n 's/^shlibs:Depends=//p') && [ -n "$found" ]; then
		DEPENDS=$found
	fi
fi

cat > "$PKG/DEBIAN/control" <<CONTROL
Package: pudim
Version: $DEBVERSION
Architecture: $ARCH
Maintainer: ${MAINTAINER:-TIBRAS Open Source}
Section: devel
Priority: optional
Homepage: https://github.com/gtcesar/pudim
Depends: $DEPENDS
Recommends: golang-go | golang, git
Suggests: delve
Installed-Size: $(du -sk "$PKG/usr" | cut -f1)
Description: Lightweight native IDE for Go
 A lightweight, native, open-source IDE built exclusively for Go
 developers: editor with gopls, build, run, tests with coverage, the
 Delve debugger, Git, an API client and a database explorer, in one
 GTK 4 window. The same services answer on the command line and as an
 MCP server for AI agents.
CONTROL

mkdir -p dist
DEB=$ROOT/dist/pudim_${DEBVERSION}_${ARCH}.deb
dpkg-deb --build --root-owner-group "$PKG" "$DEB" >/dev/null
echo "Built $DEB"
dpkg-deb --info "$DEB" | sed -n 's/^ \(Version\|Depends\|Installed-Size\):/\1:/p'
echo "Install it with:  sudo apt install $DEB"
