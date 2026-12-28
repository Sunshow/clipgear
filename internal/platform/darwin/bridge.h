//go:build darwin

#ifndef CLIPGEAR_DARWIN_BRIDGE_H
#define CLIPGEAR_DARWIN_BRIDGE_H

#include <stdint.h>
#include <stddef.h>

typedef struct {
    char *uti;
    unsigned char *bytes;
    size_t len;
} CGFormatEntry;

typedef struct {
    long change_count;
    int is_empty;
    int is_sensitive;
    int is_self_write;
    CGFormatEntry *formats;
    size_t format_count;
    char **file_paths;
    char **staged_file_paths;
    size_t file_count;
} CGPasteboardSnapshot;

long cg_pasteboard_change_count(void);
CGPasteboardSnapshot cg_read_pasteboard(const char *self_marker_uti, const char *staging_dir);
void cg_free_snapshot(CGPasteboardSnapshot snap);

long cg_write_pasteboard(
    const CGFormatEntry *formats,
    size_t format_count,
    const char **file_paths,
    size_t file_count,
    const char *self_marker_uti,
    long expected_count
);

void cg_frontmost_app(char **out_bundle_id, char **out_name);
unsigned char *cg_extract_app_icon_png(const char *bundle_id, size_t *out_len);

void cg_configure_floating_panel(uintptr_t ns_window_ptr);
void cg_focus_floating_panel(uintptr_t ns_window_ptr);
void cg_start_window_drag(uintptr_t ns_window_ptr);
int cg_is_window_visible(uintptr_t ns_window_ptr);
void cg_set_settings_window_open(uintptr_t ns_window_ptr, int is_open);
void cg_set_accessory_policy(void);
void cg_activate_app_foreground(void);
void cg_capture_previous_app(const char *self_bundle_id);
void cg_set_tray_keep_awake_state(int active, const char *tooltip);
int cg_render_keep_awake_tray_image_sample(
    const unsigned char *png_bytes,
    size_t png_len,
    int dark_mode,
    int *out_is_template,
    int *out_r,
    int *out_g,
    int *out_b,
    int *out_a
);

typedef struct {
    double frame_x;
    double frame_y;
    double frame_w;
    double frame_h;
    double vis_x;
    double vis_y;
    double vis_w;
    double vis_h;
} CGScreenGeom;

typedef struct {
    double x;
    double y;
    double w;
    double h;
    int is_visible;
    int is_occlusion_visible;
} CGStatusWinGeom;

typedef struct {
    int is_tray_origin;
    int from_tray_click;
    int mode;
    int win_w;
    int win_h;
    double mouse_x;
    double mouse_y;
    int has_focused_win;
    double focused_win_x;
    double focused_win_y;
    double focused_win_w;
    double focused_win_h;
} CGPopupLayoutQuery;

void cg_solve_popup_origin(
    const CGScreenGeom *screens,
    size_t screen_count,
    const CGStatusWinGeom *status_wins,
    size_t status_win_count,
    CGPopupLayoutQuery q,
    int *out_x,
    int *out_y
);
void cg_compute_popup_origin(int mode, int win_w, int win_h, int *out_x, int *out_y);
void cg_compute_tray_popup_origin(int from_tray_click, int win_w, int win_h, int *out_x, int *out_y);
int cg_is_accessibility_trusted(int prompt_user);
void cg_open_accessibility_settings(void);
void cg_current_app_bundle(char **out_bundle_id, char **out_bundle_path);
int cg_set_launch_at_login(int enabled);
int cg_is_control_pressed(void);
enum { CG_INPUT_FAILED = -2, CG_INPUT_NO_FOCUS = -1, CG_INPUT_UNSUPPORTED = 0, CG_INPUT_OK = 1 };
int cg_type_phrase(const uint16_t *chars, size_t length, int auto_submit);
int cg_restore_focus_and_paste_ex(int simulate_cmd_v, int auto_submit);

int cg_keychain_set(const char *service, const char *account, const unsigned char *data, size_t data_len);
int cg_keychain_get(const char *service, const char *account, unsigned char **out_data, size_t *out_len);
int cg_keychain_delete(const char *service, const char *account);

typedef struct {
    uint64_t window_id;
    char *app_name;
    char *title;
    int x;
    int y;
    int w;
    int h;
} CGScreenshotWinEntry;

typedef struct {
    int ok;
    char *err_msg;
    int logical_x;
    int logical_y;
    int logical_w;
    int logical_h;
    double scale_factor;
    int pixel_w;
    int pixel_h;
    unsigned char *nrgba_bytes;
    size_t nrgba_len;
    CGScreenshotWinEntry *windows;
    size_t window_count;
} CGCapturedDisplayResult;

typedef struct {
    int ok;
    char *err_msg;
    uint64_t window_id;
    double scale_factor;
    int pixel_w;
    int pixel_h;
    unsigned char *nrgba_bytes;
    size_t nrgba_len;
} CGCapturedWindowResult;

int cg_is_screen_capture_trusted(void);
int cg_request_screen_capture_permission(void);
void cg_open_screen_capture_settings(void);
CGCapturedDisplayResult cg_capture_active_display(void);
void cg_free_captured_display(CGCapturedDisplayResult res);
CGCapturedWindowResult cg_capture_window(uint64_t window_id);
void cg_free_captured_window(CGCapturedWindowResult res);
void cg_configure_screenshot_window(uintptr_t ns_window_ptr, int logical_x, int logical_y, int logical_w, int logical_h);
uintptr_t cg_get_settings_window_number_if_open(void);

typedef struct {
    char *source_id;
    char *name;
    int is_ascii;
} CGInputSourceEntry;

typedef struct {
    CGInputSourceEntry *items;
    size_t count;
} CGInputSourceList;

CGInputSourceList cg_list_input_sources(void);
void cg_free_input_sources(CGInputSourceList list);
char *cg_current_input_source(void);
int cg_select_input_source(const char *source_id);

int cg_set_prevent_sleep(int active, int prevent_display);

typedef struct {
    int id;
    int frame_x;
    int frame_y;
    int frame_w;
    int frame_h;
    int work_x;
    int work_y;
    int work_w;
    int work_h;
} CGQuartzDisplayGeom;

enum {
    CG_WIN_MGR_OK = 0,
    CG_WIN_MGR_NO_ACCESSIBILITY = -1,
    CG_WIN_MGR_NO_WINDOW = -2,
    CG_WIN_MGR_FULLSCREEN = -3,
    CG_WIN_MGR_FAILED = -4
};

size_t cg_collect_quartz_displays(CGQuartzDisplayGeom **out_displays);
int cg_acquire_target_window(uintptr_t *out_handle, int *out_x, int *out_y, int *out_w, int *out_h);
int cg_apply_target_window_rect(
    uintptr_t handle,
    int target_x,
    int target_y,
    int target_w,
    int target_h,
    int *out_actual_w,
    int *out_actual_h
);
int cg_set_target_window_position(uintptr_t handle, int target_x, int target_y);
void cg_release_target_window(uintptr_t handle);
int cg_toggle_minimize_all_windows(int *out_minimized, int *out_restored);
int cg_is_settings_window_key(void);
int cg_get_settings_window_quartz_rect(int *out_x, int *out_y, int *out_w, int *out_h);
int cg_set_settings_window_quartz_rect(int x, int y, int w, int h, int *out_actual_w, int *out_actual_h);
int cg_is_settings_window_miniaturized(void);
void cg_set_settings_window_miniaturized(int miniaturize);
int cg_previous_external_app_pid(void);

#define CG_SYNTHETIC_EVENT_TAG ((int64_t)0x434753594E5448LL)

typedef struct {
    int id;
    uint16_t key_code;
    uint8_t ctrl_side;
    uint8_t alt_side;
    uint8_t shift_side;
    uint8_t super_side;
} CGSidedComboSpec;

int cg_keycode_for_ascii_letter(unsigned short lower_ascii);
void cg_sync_special_shortcut_monitors(
    int need_tap_monitor,
    int recording_active,
    const CGSidedComboSpec *combos,
    size_t combo_count
);
void cg_shutdown_special_shortcut_monitors(void);

#endif
