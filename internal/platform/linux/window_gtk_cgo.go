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
    int        width;
    int        height;
} cg_gtk_float_req;

static gboolean cg_css_installed = FALSE;

static void cg_apply_floating_window_now(GtkWindow *win, const char *title, int width, int height) {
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
    gtk_window_set_decorated(win, FALSE);
    if (title && title[0] != '\0') {
        gtk_window_set_title(win, title);
    }
    if (width > 0 && height > 0) {
        gtk_widget_set_size_request(GTK_WIDGET(win), width, height);
        gtk_window_set_default_size(win, width, height);
        gtk_window_set_resizable(win, FALSE);
    }
}

static gboolean cg_apply_floating_window_idle(gpointer data) {
    cg_gtk_float_req *req = (cg_gtk_float_req *)data;
    if (req) {
        cg_apply_floating_window_now(req->win, req->title, req->width, req->height);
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

static void cg_configure_floating_window(void *win_ptr, const char *title, int width, int height) {
    if (!win_ptr) {
        return;
    }
    GtkWindow *win = (GtkWindow *)win_ptr;
    if (g_main_context_is_owner(g_main_context_default())) {
        cg_apply_floating_window_now(win, title, width, height);
        return;
    }
    cg_gtk_float_req *req = (cg_gtk_float_req *)malloc(sizeof(cg_gtk_float_req));
    if (!req) {
        return;
    }
    g_object_ref(win);
    req->win = win;
    req->title = (title && title[0] != '\0') ? strdup(title) : NULL;
    req->width = width;
    req->height = height;
    g_idle_add(cg_apply_floating_window_idle, req);
}

static int cg_is_gtk_window_visible(void *win_ptr) {
    if (!win_ptr) {
        return 0;
    }
    GtkWidget *widget = (GtkWidget *)win_ptr;
    if (!GTK_IS_WIDGET(widget)) {
        return 0;
    }
    return gtk_widget_get_visible(widget) ? 1 : 0;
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

func configureNativeGTKFloatingWindow(nativeWindowPtr uintptr, title string, w, h int) {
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
	C.cg_configure_floating_window(unsafe.Pointer(nativeWindowPtr), cTitle, C.int(w), C.int(h))
}

func checkNativeGTKWindowVisible(nativeWindowPtr uintptr) (visible bool, supported bool) {
	if nativeWindowPtr == 0 {
		return false, false
	}
	return C.cg_is_gtk_window_visible(unsafe.Pointer(nativeWindowPtr)) != 0, true
}

func queryNativeGTKWindowTitle(nativeWindowPtr uintptr) string {
	if nativeWindowPtr == 0 {
		return ""
	}
	winTitleMu.RLock()
	defer winTitleMu.RUnlock()
	return winTitles[nativeWindowPtr]
}
