package product

import (
	"os"
	"path/filepath"
)

// The product was first called GoForge. These are the only places the
// old name survives: they exist so that what users configured under it
// is found and kept. They can go once nobody upgrades from those builds.
const (
	legacyCommand = "goforge"
	// LegacyProjectDir is the per-project folder of earlier builds. The
	// project tree keeps hiding it in case one is left behind.
	LegacyProjectDir = ".goforge"
)

// adopt renames old to cur when cur does not exist yet and old does. It
// never overwrites and never merges: if both exist, cur wins and old is
// left alone. A failure is not reported; the caller simply starts fresh,
// as it would in a new project.
func adopt(old, cur string) bool {
	if _, err := os.Lstat(cur); err == nil {
		return false
	}
	if info, err := os.Lstat(old); err != nil || !info.IsDir() {
		return false
	}
	return os.Rename(old, cur) == nil
}

// MigrateUserConfig moves the per-user settings, MCP permissions and
// audit log of earlier builds to the current name. It reports whether it
// moved anything. The command calls it once at start.
func MigrateUserConfig() bool {
	base, err := os.UserConfigDir()
	if err != nil {
		return false
	}
	return adopt(filepath.Join(base, legacyCommand), filepath.Join(base, Command))
}
