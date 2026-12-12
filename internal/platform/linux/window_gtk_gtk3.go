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
} cg_gtk3_float_req;

static void cg_apply_gtk3_floating_now(GtkWindow *win, const char *title) {
    if (!win || !GTK_IS_WINDOW(win)) {
        return;
    }
    gtk_window_set_skip_taskbar_hint(win, TRUE);
    gtk_window_set_skip_pager_hint(win, TRUE);
    gtk_window_set_keep_above(win, TRUE);
    if (title && title[0] != '\0') {
        gtk_window_set_title(win, title);
    }
}

static gboolean cg_apply_gtk3_floating_idle(gpointer data) {
    cg_gtk3_float_req *req = (cg_gtk3_float_req *)data;
    if (req) {
        cg_apply_gtk3_floating_now(req->win, req->title);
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

static void cg_configure_gtk3_floating_window(void *win_ptr, const char *title) {
    if (!win_ptr) {
        return;
    }
    GtkWindow *win = (GtkWindow *)win_ptr;
    if (g_main_context_is_owner(g_main_context_default())) {
        cg_apply_gtk3_floating_now(win, title);
        return;
    }
    cg_gtk3_float_req *req = (cg_gtk3_float_req *)malloc(sizeof(cg_gtk3_float_req));
    if (!req) {
        return;
    }
    g_object_ref(win);
    req->win = win;
    req->title = (title && title[0] != '\0') ? strdup(title) : NULL;
    g_idle_add(cg_apply_gtk3_floating_idle, req);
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
	C.cg_configure_gtk3_floating_window(unsafe.Pointer(nativeWindowPtr), cTitle)
}

func queryNativeGTKWindowTitle(nativeWindowPtr uintptr) string {
	if nativeWindowPtr == 0 {
		return ""
	}
	winTitleMu.RLock()
	defer winTitleMu.RUnlock()
	return winTitles[nativeWindowPtr]
}
