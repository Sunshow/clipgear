//go:build linux && cgo && gtk3

package linux

/*
#cgo linux pkg-config: gtk+-3.0

#include <gtk/gtk.h>
#include <stdlib.h>
#include <string.h>

typedef struct {
    GtkWindow *win;
    char      *title;
    int        width;
    int        height;
} cg_gtk3_float_req;

static void cg_apply_gtk3_floating_now(GtkWindow *win, const char *title, int width, int height) {
    if (!win || !GTK_IS_WINDOW(win)) {
        return;
    }
    gtk_window_set_decorated(win, FALSE);
    gtk_window_set_skip_taskbar_hint(win, TRUE);
    gtk_window_set_skip_pager_hint(win, TRUE);
    gtk_window_set_keep_above(win, TRUE);
    if (title && title[0] != '\0') {
        gtk_window_set_title(win, title);
    }
    if (width > 0 && height > 0) {
        gtk_widget_set_size_request(GTK_WIDGET(win), width, height);
        gtk_window_set_default_size(win, width, height);
        gtk_window_set_resizable(win, FALSE);
    }
}

static gboolean cg_apply_gtk3_floating_idle(gpointer data) {
    cg_gtk3_float_req *req = (cg_gtk3_float_req *)data;
    if (req) {
        cg_apply_gtk3_floating_now(req->win, req->title, req->width, req->height);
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

static void cg_configure_gtk3_floating_window(void *win_ptr, const char *title, int width, int height) {
    if (!win_ptr) {
        return;
    }
    GtkWindow *win = (GtkWindow *)win_ptr;
    if (g_main_context_is_owner(g_main_context_default())) {
        cg_apply_gtk3_floating_now(win, title, width, height);
        return;
    }
    cg_gtk3_float_req *req = (cg_gtk3_float_req *)malloc(sizeof(cg_gtk3_float_req));
    if (!req) {
        return;
    }
    g_object_ref(win);
    req->win = win;
    req->title = (title && title[0] != '\0') ? strdup(title) : NULL;
    req->width = width;
    req->height = height;
    g_idle_add(cg_apply_gtk3_floating_idle, req);
}

static int cg_is_gtk3_window_visible(void *win_ptr) {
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
	C.cg_configure_gtk3_floating_window(unsafe.Pointer(nativeWindowPtr), cTitle, C.int(w), C.int(h))
}

func checkNativeGTKWindowVisible(nativeWindowPtr uintptr) (visible bool, supported bool) {
	if nativeWindowPtr == 0 {
		return false, false
	}
	return C.cg_is_gtk3_window_visible(unsafe.Pointer(nativeWindowPtr)) != 0, true
}

func queryNativeGTKWindowTitle(nativeWindowPtr uintptr) string {
	if nativeWindowPtr == 0 {
		return ""
	}
	winTitleMu.RLock()
	defer winTitleMu.RUnlock()
	return winTitles[nativeWindowPtr]
}
