package ui

/*
#cgo pkg-config: gtk4
#include <stdint.h>
#include <stdlib.h>
#include <gtk/gtk.h>

// pudim_shoot draws a window into a PNG file the way GTK would draw it
// on the screen. It returns 0 when the file was written.
// The window comes as a number: that is how the binding gives out the
// address of an object.
static int pudim_shoot(uintptr_t window, const char *file) {
	GtkWidget *widget = GTK_WIDGET((void *)window);
	int width = gtk_widget_get_width(widget), height = gtk_widget_get_height(widget);
	GskRenderer *renderer = gtk_native_get_renderer(GTK_NATIVE(widget));
	if (renderer == NULL || width <= 0 || height <= 0) return 1;
	GdkPaintable *paintable = gtk_widget_paintable_new(widget);
	GtkSnapshot *snapshot = gtk_snapshot_new();
	gdk_paintable_snapshot(paintable, snapshot, width, height);
	GskRenderNode *node = gtk_snapshot_free_to_node(snapshot);
	g_object_unref(paintable);
	if (node == NULL) return 2;
	GdkTexture *texture = gsk_renderer_render_texture(renderer, node, &GRAPHENE_RECT_INIT(0, 0, width, height));
	gsk_render_node_unref(node);
	if (texture == NULL) return 3;
	gboolean saved = gdk_texture_save_to_png(texture, file);
	g_object_unref(texture);
	return saved ? 0 : 4;
}
*/
import "C"

import (
	"fmt"
	"unsafe"

	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// shootWindow saves a picture of a window as GTK draws it. It goes to
// GTK directly because the binding cannot hand over a render node,
// which is not a GObject.
func shootWindow(win *gtk.Window, file string) error {
	name := C.CString(file)
	defer C.free(unsafe.Pointer(name))
	if code := C.pudim_shoot(C.uintptr_t(win.Widget.InitiallyUnowned.Object.Native()), name); code != 0 {
		return fmt.Errorf("picture not taken (step %d)", int(code))
	}
	return nil
}
