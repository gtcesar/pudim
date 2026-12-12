package ui

import "testing"

func TestIsGdkNoise(t *testing.T) {
	cases := []struct {
		goos, domain, msg string
		want              bool
	}{
		// The three messages seen in every session on macOS.
		{"darwin", "Gdk", "gdk_frame_timings_presented() called on skipped frame.", true},
		{"darwin", "Gdk", "Duplicate call to gdk_frame_timings_presented() with different values: presentation time is 13.333ms off from expected", true},
		{"darwin", "Gdk", "gdk_surface_thaw_updates: assertion 'surface->update_freeze_count > 0' failed", true},
		// The filter must be narrow: same text elsewhere is not known noise.
		{"linux", "Gdk", "gdk_frame_timings_presented() called on skipped frame.", false},
		{"darwin", "Gtk", "gdk_frame_timings_presented() called on skipped frame.", false},
		// Other problems must still be reported.
		{"darwin", "Gdk", "gdk_surface_thaw_updates: assertion 'GDK_IS_SURFACE (surface)' failed", false},
		{"darwin", "Gtk", "GtkGizmo 0xb3bc2c4e0 (tabs) reported min height -3, but sizes must be >= 0", false},
		{"darwin", "Gdk", "something new went wrong", false},
		{"darwin", "", "gdk_frame_timings_presented() called on skipped frame.", false},
	}
	for _, c := range cases {
		if got := isGdkNoise(c.goos, c.domain, c.msg); got != c.want {
			t.Errorf("isGdkNoise(%q, %q, %q) = %v, want %v", c.goos, c.domain, c.msg, got, c.want)
		}
	}
}

func TestTheVulkanLoadersReportIsNoiseEverywhere(t *testing.T) {
	const line = "Vulkan: Loader Message: linux_read_sorted_physical_devices:"
	for _, goos := range []string{"linux", "darwin"} {
		if !isGdkNoise(goos, "Gdk", line) {
			t.Errorf("on %s the loader's report was not dropped", goos)
		}
	}
	if isGdkNoise("linux", "Gtk", line) {
		t.Error("a line from another domain was dropped")
	}
}
