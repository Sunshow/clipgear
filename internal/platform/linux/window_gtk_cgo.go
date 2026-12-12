//go:build linux && cgo && !gtk3

package linux

/*
#cgo linux pkg-config: gtk4

#include <gtk/gtk.h>
#include <stdlib.h>
#include <string.h>

typedef struct {
    GtkWindow *win;
    char      *title;
} cg_gtk_float_req;

static gboolean cg_css_installed = FALSE;

static void cg_apply_floating_window_now(GtkWindow *win, const char *title) {
    if (!win || !GTK_IS_WINDOW(win)) {
        return;
    }
    if (!cg_css_installed) {
        GdkDisplay *display = gdk_display_get_default();
        if (display) {
            GtkCssProvider *provider = gtk_css_provider_new();
            gtk_css_provider_load_from_string(
                provider,
                "window.clipgear-floating, window.clipgear-floating > * { background: transparent; background-color: transparent; box-shadow: none; border: none; }"
            );
            gtk_style_context_add_provider_for_display(
                display,
                GTK_STYLE_PROVIDER(provider),
                GTK_STYLE_PROVIDER_PRIORITY_APPLICATION + 10
            );
            g_object_unref(provider);
            cg_css_installed = TRUE;
        }
    }
    gtk_widget_add_css_class(GTK_WIDGET(win), "clipgear-floating");
    if (title && title[0] != '\0') {
        gtk_window_set_title(win, title);
    }
}

static gboolean cg_apply_floating_window_idle(gpointer data) {
    cg_gtk_float_req *req = (cg_gtk_float_req *)data;
    if (req) {
        cg_apply_floating_window_now(req->win, req->title);
        if (req->win) {
            g_object_unref(req->win);
        }
        if (req->title) {
            free(req->title);
        }
        free(req);
    }
    return G_SOURCE_REMOVE;
}

static void cg_configure_floating_window(void *win_ptr, const char *title) {
    if (!win_ptr) {
        return;
    }
    GtkWindow *win = (GtkWindow *)win_ptr;
    if (g_main_context_is_owner(g_main_context_default())) {
        cg_apply_floating_window_now(win, title);
        return;
    }
    cg_gtk_float_req *req = (cg_gtk_float_req *)malloc(sizeof(cg_gtk_float_req));
    if (!req) {
        return;
    }
    g_object_ref(win);
    req->win = win;
    req->title = (title && title[0] != '\0') ? strdup(title) : NULL;
    g_idle_add(cg_apply_floating_window_idle, req);
}
*/
import "C"

import (
	"sync"
	"unsafe"
)

var (
	winTitleMu sync.RWMutex
	winTitles  = make(map[uintptr]string)
)

func configureNativeGTKFloatingWindow(nativeWindowPtr uintptr, title string) {
	if nativeWindowPtr == 0 {
		return
	}
	if title != "" {
		winTitleMu.Lock()
		winTitles[nativeWindowPtr] = title
		winTitleMu.Unlock()
	}
	var cTitle *C.char
	if title != "" {
		cTitle = C.CString(title)
		defer C.free(unsafe.Pointer(cTitle))
	}
	C.cg_configure_floating_window(unsafe.Pointer(nativeWindowPtr), cTitle)
}

func queryNativeGTKWindowTitle(nativeWindowPtr uintptr) string {
	if nativeWindowPtr == 0 {
		return ""
	}
	winTitleMu.RLock()
	defer winTitleMu.RUnlock()
	return winTitles[nativeWindowPtr]
}
