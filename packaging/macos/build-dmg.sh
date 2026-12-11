#!/bin/bash
# Builds dist/Pudim.app and dist/Pudim-<version>-<arch>.dmg.
#
# The application carries GTK and everything else it links to, copied
# from Homebrew, so the Mac it is installed on needs neither. It does not
# carry Go: an IDE for Go uses the go, gopls and dlv of the machine.
#
# Needs: Go, the Homebrew packages the README lists, python3 and the
# command line tools of Xcode (otool, install_name_tool, codesign,
# hdiutil). Run from anywhere: packaging/macos/build-dmg.sh
#
# Known limitations: the bundle is signed ad hoc, not with a Developer
# ID, and is not notarized, so a Mac that downloaded it asks before
# opening it the first time (right-click, Open). It is built for the
# architecture of this machine only, and for the macOS this Homebrew
# targets or newer.
set -euo pipefail

cd "$(dirname "$0")/../.."
ROOT=$PWD
BREW=$(brew --prefix)
ARCH=$(uname -m)
APP=$ROOT/dist/Pudim.app
RES=$APP/Contents/Resources
FW=$APP/Contents/Frameworks

rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$RES" "$FW"

# The program. A release build is asked for with VERSION=0.4.0; without
# it the version is the development one, with the commit.
LDFLAGS=""
if [ -n "${VERSION:-}" ]; then
	LDFLAGS="-X main.version=$VERSION"
fi
go build -ldflags "$LDFLAGS" -o "$APP/Contents/MacOS/pudim-bin" ./cmd/pudim 2> >(grep -v 'ld: warning' >&2)
VERSION_TEXT=$("$APP/Contents/MacOS/pudim-bin" version | awk '{print $2}')

sed -e "s|<string>0\.[0-9][0-9.]*</string>|<string>${VERSION_TEXT%%-*}</string>|g" packaging/macos/Info.plist >"$APP/Contents/Info.plist"
cp assets/icons/pudim.icns "$RES/pudim.icns"
cp LICENSE "$RES/LICENSE"
cp assets/branding/NOTICE "$RES/NOTICE"

# What GTK reads at run time: the image loaders (the icons are SVG), the
# settings schemas, GtkSourceView's languages and colour schemes, and the
# index of the icon theme.
LOADERS=lib/gdk-pixbuf-2.0/2.10.0/loaders
mkdir -p "$RES/$LOADERS" "$RES/share/glib-2.0/schemas" "$RES/share/icons"
for f in "$BREW/$LOADERS"/*.so; do
	cp -L "$f" "$RES/$LOADERS/"
done
cp -L "$BREW/share/glib-2.0/schemas/gschemas.compiled" "$RES/share/glib-2.0/schemas/"
cp -RL "$BREW/share/gtksourceview-5" "$RES/share/gtksourceview-5"
cp -RL "$BREW/share/icons/hicolor" "$RES/share/icons/hicolor"
# The loaders' list names each by its full path, which is only known
# where the application ends up: the launcher writes the real one.
sed -e "s|$BREW/$LOADERS|@LOADERS@|g" "$BREW/lib/gdk-pixbuf-2.0/2.10.0/loaders.cache" >"$RES/lib/gdk-pixbuf-2.0/2.10.0/loaders.cache.in"

# The libraries: everything the program and the loaders link to that is
# not the system's, and what those link to, copied beside the program
# and told to look for each other there.
python3 - "$APP" "$BREW" <<'PY'
import os, shutil, subprocess, sys

app, brew = sys.argv[1], os.path.realpath(sys.argv[2])
fw = os.path.join(app, "Contents", "Frameworks")
system = ("/usr/lib/", "/System/")

def deps(path):
    out = subprocess.run(["otool", "-L", path], capture_output=True, text=True, check=True).stdout
    return [l.split(" (")[0].strip() for l in out.splitlines()[1:] if l.strip()]

def resolve(ref, owner):
    """The file a reference in owner means, or None for the system's."""
    if ref.startswith(system):
        return None
    if ref.startswith("@loader_path/"):
        return os.path.realpath(os.path.join(os.path.dirname(owner), ref[len("@loader_path/"):]))
    if ref.startswith("@rpath/"):
        name = ref[len("@rpath/"):]
        for d in (os.path.dirname(owner), os.path.join(brew, "lib")):
            p = os.path.join(d, name)
            if os.path.exists(p):
                return os.path.realpath(p)
        raise SystemExit(f"cannot find {ref}, which {owner} links to")
    if ref.startswith("@"):
        return None
    return os.path.realpath(ref)

# start is the files already in the bundle; origin says where each came
# from, which is where its relative references are resolved.
start = [os.path.join(app, "Contents", "MacOS", "pudim-bin")]
loaders = os.path.join(app, "Contents", "Resources", "lib", "gdk-pixbuf-2.0", "2.10.0", "loaders")
origin = {start[0]: start[0]}
for f in sorted(os.listdir(loaders)):
    p = os.path.join(loaders, f)
    start.append(p)
    origin[p] = os.path.join(brew, "lib", "gdk-pixbuf-2.0", "2.10.0", "loaders", f)

copied = {}  # real path of a library -> its copy in Frameworks
todo = list(start)
plan = {}    # file in the bundle -> [(reference, name of the copy)]
while todo:
    here = todo.pop()
    plan[here] = []
    for ref in deps(origin[here]):
        real = resolve(ref, origin[here])
        if real is None or real == os.path.realpath(origin[here]):
            continue
        if real not in copied:
            name = os.path.basename(real)
            if name in (os.path.basename(c) for c in copied.values()):
                raise SystemExit(f"two libraries are called {name}")
            dest = os.path.join(fw, name)
            shutil.copy2(real, dest)
            os.chmod(dest, 0o644)
            copied[real] = dest
            origin[dest] = real
            todo.append(dest)
        plan[here].append((ref, os.path.basename(copied[real])))

for here, changes in plan.items():
    args = ["install_name_tool"]
    if here.startswith(fw):
        args += ["-id", "@executable_path/../Frameworks/" + os.path.basename(here)]
    elif here != start[0]:
        # A loader names itself too, by where Homebrew keeps it.
        args += ["-id", os.path.basename(here)]
    for ref, name in changes:
        args += ["-change", ref, "@executable_path/../Frameworks/" + name]
    if len(args) > 1:
        subprocess.run(args + [here], check=True, stderr=subprocess.DEVNULL)

# Nothing may still point outside the bundle.
left = []
for here in plan:
    for ref in deps(here):
        if not ref.startswith(system) and not ref.startswith("@executable_path/") and ref != os.path.basename(here):
            left.append(f"{os.path.basename(here)} -> {ref}")
if left:
    raise SystemExit("still linked outside the bundle:\n  " + "\n  ".join(left))
print(f"{len(copied)} libraries copied")
PY

# The launcher is what the bundle runs. It tells GTK where its files are
# and, opened from the Finder, where the user's own programs are: an
# application opened there gets a PATH without Homebrew or ~/go/bin, and
# an IDE for Go that cannot find go is of no use.
cat >"$APP/Contents/MacOS/pudim" <<'SH'
#!/bin/bash
here=$(cd "$(dirname "$0")" && pwd -P)
res=$here/../Resources

loaders=$res/lib/gdk-pixbuf-2.0/2.10.0/loaders
cache=${TMPDIR:-/tmp}/pudim-loaders-$(id -u).cache
if sed -e "s|@LOADERS@|$loaders|g" "$res/lib/gdk-pixbuf-2.0/2.10.0/loaders.cache.in" >"$cache.$$" 2>/dev/null; then
	mv -f "$cache.$$" "$cache"
	export GDK_PIXBUF_MODULE_FILE=$cache
fi
export XDG_DATA_DIRS=$res/share
export GSETTINGS_SCHEMA_DIR=$res/share/glib-2.0/schemas
export GTK_DATA_PREFIX=$res
export GTK_EXE_PREFIX=$res

# Only when go is not found, and with nothing of the shell's own output
# reaching ours: "pudim mcp serve" speaks a protocol on stdout.
if ! command -v go >/dev/null 2>&1; then
	found=$("${SHELL:-/bin/zsh}" -l -i -c 'printf "\n__PUDIM_PATH__%s\n" "$PATH"' 2>/dev/null </dev/null | sed -n 's/^__PUDIM_PATH__//p' | tail -1)
	if [ -n "$found" ]; then
		export PATH=$found
	fi
	for dir in /opt/homebrew/bin /usr/local/bin /usr/local/go/bin "$HOME/go/bin"; do
		case ":$PATH:" in
		*":$dir:"*) ;;
		*) [ -d "$dir" ] && PATH=$PATH:$dir ;;
		esac
	done
	export PATH
fi

# Clicking the icon gives no arguments: that is "open", which goes to
# the project opened last or asks for one.
if [ $# -eq 0 ]; then
	set -- open
fi
exec "$here/pudim-bin" "$@"
SH
chmod 755 "$APP/Contents/MacOS/pudim"

# Changing what a library links to breaks its signature, and Apple
# silicon runs nothing unsigned: sign each again, then the whole.
find "$FW" "$RES/lib" -type f \( -name '*.dylib' -o -name '*.so' \) -exec codesign --force -s - {} \; 2>/dev/null
codesign --force -s - "$APP/Contents/MacOS/pudim-bin" 2>/dev/null
codesign --force --deep -s - "$APP" 2>/dev/null

DMG=$ROOT/dist/Pudim-$VERSION_TEXT-$ARCH.dmg
STAGE=$(mktemp -d)
cp -R "$APP" "$STAGE/Pudim.app"
ln -s /Applications "$STAGE/Applications"
rm -f "$DMG"
hdiutil create -volname "Pudim" -srcfolder "$STAGE" -format UDZO -quiet "$DMG"
rm -rf "$STAGE"

echo "$APP"
echo "$DMG ($(du -h "$DMG" | cut -f1))"
