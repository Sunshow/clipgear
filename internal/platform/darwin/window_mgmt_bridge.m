//go:build darwin

#import "bridge.h"
#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <math.h>
#include <pthread.h>

typedef struct {
    int is_self_settings;
    AXUIElementRef app_ref;
    AXUIElementRef win_ref;
} CGTargetWindowContext;

typedef struct {
    int is_self_settings;
    pid_t pid;
    AXUIElementRef win_ref;
} CGMinimizedEntry;

static pthread_mutex_t gMinimizeMu = PTHREAD_MUTEX_INITIALIZER;
static CGMinimizedEntry *gMinimizedBatch = NULL;
static size_t gMinimizedCount = 0;
static AXUIElementRef *gStubbornBatch = NULL;
static size_t gStubbornCount = 0;
static pid_t gSavedFrontPID = 0;
static AXUIElementRef gSavedFocusedWin = NULL;
static uint64_t gMinimizedBatchTimeMs = 0;

static uint64_t monotonic_now_ms(void) {
    return (uint64_t)([[NSProcessInfo processInfo] systemUptime] * 1000.0);
}

static void run_on_main_sync_wm(dispatch_block_t block) {
    if ([NSThread isMainThread] || NSApp == nil || ![NSApp isRunning]) {
        block();
    } else {
        dispatch_sync(dispatch_get_main_queue(), block);
    }
}

static BOOL ax_copy_string_attr(AXUIElementRef elem, CFStringRef attr, NSString **out_str) {
    if (out_str) *out_str = nil;
    if (!elem) return NO;
    CFTypeRef val = NULL;
    if (AXUIElementCopyAttributeValue(elem, attr, &val) == kAXErrorSuccess && val != NULL) {
        if (CFGetTypeID(val) == CFStringGetTypeID()) {
            if (out_str) {
                *out_str = [[(NSString *)val copy] autorelease];
            }
            CFRelease(val);
            return YES;
        }
        CFRelease(val);
    }
    return NO;
}

static BOOL ax_copy_bool_attr(AXUIElementRef elem, CFStringRef attr, BOOL *out_val) {
    if (out_val) *out_val = NO;
    if (!elem) return NO;
    CFTypeRef val = NULL;
    if (AXUIElementCopyAttributeValue(elem, attr, &val) == kAXErrorSuccess && val != NULL) {
        if (CFGetTypeID(val) == CFBooleanGetTypeID()) {
            if (out_val) {
                *out_val = CFBooleanGetValue((CFBooleanRef)val) ? YES : NO;
            }
            CFRelease(val);
            return YES;
        }
        CFRelease(val);
    }
    return NO;
}

static BOOL ax_read_window_rect(AXUIElementRef winRef, CGRect *out_rect) {
    if (!winRef || !out_rect) return NO;
    CFTypeRef posVal = NULL;
    CFTypeRef sizeVal = NULL;
    CGPoint pt = CGPointZero;
    CGSize sz = CGSizeZero;
    BOOL gotPos = (AXUIElementCopyAttributeValue(winRef, kAXPositionAttribute, &posVal) == kAXErrorSuccess &&
                   posVal != NULL && CFGetTypeID(posVal) == AXValueGetTypeID() &&
                   AXValueGetValue((AXValueRef)posVal, kAXValueCGPointType, &pt));
    BOOL gotSize = (AXUIElementCopyAttributeValue(winRef, kAXSizeAttribute, &sizeVal) == kAXErrorSuccess &&
                    sizeVal != NULL && CFGetTypeID(sizeVal) == AXValueGetTypeID() &&
                    AXValueGetValue((AXValueRef)sizeVal, kAXValueCGSizeType, &sz));
    if (posVal) CFRelease(posVal);
    if (sizeVal) CFRelease(sizeVal);
    if (!gotPos || !gotSize || sz.width < 10.0 || sz.height < 10.0) {
        return NO;
    }
    *out_rect = CGRectMake(pt.x, pt.y, sz.width, sz.height);
    return YES;
}

static BOOL ax_set_window_position(AXUIElementRef winRef, CGPoint pt) {
    AXValueRef val = AXValueCreate(kAXValueCGPointType, &pt);
    if (!val) return NO;
    AXError err = AXUIElementSetAttributeValue(winRef, kAXPositionAttribute, val);
    CFRelease(val);
    return err == kAXErrorSuccess;
}

static BOOL ax_set_window_size(AXUIElementRef winRef, CGSize sz) {
    AXValueRef val = AXValueCreate(kAXValueCGSizeType, &sz);
    if (!val) return NO;
    AXError err = AXUIElementSetAttributeValue(winRef, kAXSizeAttribute, val);
    CFRelease(val);
    return err == kAXErrorSuccess;
}

static BOOL is_desktop_or_non_manageable_subrole(AXUIElementRef winRef) {
    NSString *role = nil;
    if (ax_copy_string_attr(winRef, kAXRoleAttribute, &role)) {
        if (![role isEqualToString:(NSString *)kAXWindowRole]) {
            return YES;
        }
    }
    NSString *subrole = nil;
    if (ax_copy_string_attr(winRef, kAXSubroleAttribute, &subrole)) {
        if ([subrole isEqualToString:@"AXDesktop"] ||
            [subrole isEqualToString:@"AXSystemFloatingWindow"] ||
            [subrole isEqualToString:@"AXUnknown"]) {
            return YES;
        }
    }
    return NO;
}

size_t cg_collect_quartz_displays(CGQuartzDisplayGeom **out_displays) {
    if (out_displays) *out_displays = NULL;
    __block CGQuartzDisplayGeom *buf = NULL;
    __block size_t count = 0;

    run_on_main_sync_wm(^{
        @autoreleasepool {
            NSArray<NSScreen *> *screens = [NSScreen screens];
            if (!screens || [screens count] == 0) {
                return;
            }
            size_t n = (size_t)[screens count];
            CGQuartzDisplayGeom *arr = (CGQuartzDisplayGeom *)calloc(n, sizeof(CGQuartzDisplayGeom));
            if (!arr) {
                return;
            }
            CGFloat primaryH = screens[0].frame.size.height;
            for (size_t i = 0; i < n; i++) {
                NSScreen *s = screens[i];
                NSRect f = s.frame;
                NSRect v = s.visibleFrame;
                NSNumber *num = s.deviceDescription[@"NSScreenNumber"];
                arr[i].id = num ? [num intValue] : (int)(i + 1);
                arr[i].frame_x = (int)llround(f.origin.x);
                arr[i].frame_y = (int)llround(primaryH - (f.origin.y + f.size.height));
                arr[i].frame_w = (int)llround(f.size.width);
                arr[i].frame_h = (int)llround(f.size.height);
                arr[i].work_x = (int)llround(v.origin.x);
                arr[i].work_y = (int)llround(primaryH - (v.origin.y + v.size.height));
                arr[i].work_w = (int)llround(v.size.width);
                arr[i].work_h = (int)llround(v.size.height);
            }
            buf = arr;
            count = n;
        }
    });

    if (out_displays) {
        *out_displays = buf;
    } else if (buf) {
        free(buf);
    }
    return count;
}

static AXUIElementRef copy_best_ax_window_for_app(AXUIElementRef appRef) {
    CFTypeRef candidate = NULL;
    if (AXUIElementCopyAttributeValue(appRef, kAXFocusedWindowAttribute, &candidate) == kAXErrorSuccess && candidate != NULL) {
        if (CFGetTypeID(candidate) == AXUIElementGetTypeID() && !is_desktop_or_non_manageable_subrole((AXUIElementRef)candidate)) {
            return (AXUIElementRef)candidate;
        }
        CFRelease(candidate);
        candidate = NULL;
    }

    if (AXUIElementCopyAttributeValue(appRef, kAXMainWindowAttribute, &candidate) == kAXErrorSuccess && candidate != NULL) {
        if (CFGetTypeID(candidate) == AXUIElementGetTypeID() && !is_desktop_or_non_manageable_subrole((AXUIElementRef)candidate)) {
            return (AXUIElementRef)candidate;
        }
        CFRelease(candidate);
        candidate = NULL;
    }

    CFTypeRef winsVal = NULL;
    if (AXUIElementCopyAttributeValue(appRef, kAXWindowsAttribute, &winsVal) == kAXErrorSuccess && winsVal != NULL) {
        if (CFGetTypeID(winsVal) == CFArrayGetTypeID()) {
            CFArrayRef wins = (CFArrayRef)winsVal;
            CFIndex n = CFArrayGetCount(wins);
            for (CFIndex i = 0; i < n; i++) {
                AXUIElementRef w = (AXUIElementRef)CFArrayGetValueAtIndex(wins, i);
                if (!w || CFGetTypeID(w) != AXUIElementGetTypeID()) continue;
                if (is_desktop_or_non_manageable_subrole(w)) continue;
                BOOL isMin = NO;
                ax_copy_bool_attr(w, kAXMinimizedAttribute, &isMin);
                if (isMin) continue;
                CFRetain(w);
                CFRelease(winsVal);
                return w;
            }
        }
        CFRelease(winsVal);
    }
    return NULL;
}

int cg_acquire_target_window(uintptr_t *out_handle, int *out_x, int *out_y, int *out_w, int *out_h) {
    if (out_handle) *out_handle = 0;
    @autoreleasepool {
        if (!AXIsProcessTrusted()) {
            return CG_WIN_MGR_NO_ACCESSIBILITY;
        }

        __block pid_t frontPID = 0;
        run_on_main_sync_wm(^{
            @autoreleasepool {
                NSRunningApplication *front = [[NSWorkspace sharedWorkspace] frontmostApplication];
                if (front && ![front isTerminated]) {
                    frontPID = front.processIdentifier;
                }
            }
        });

        pid_t selfPID = getpid();
        if (frontPID == selfPID) {
            if (cg_is_settings_window_key() != 0) {
                int sx = 0, sy = 0, sw = 0, sh = 0;
                if (cg_get_settings_window_quartz_rect(&sx, &sy, &sw, &sh) != 0) {
                    CGTargetWindowContext *ctx = (CGTargetWindowContext *)calloc(1, sizeof(CGTargetWindowContext));
                    if (!ctx) return CG_WIN_MGR_FAILED;
                    ctx->is_self_settings = 1;
                    if (out_handle) *out_handle = (uintptr_t)ctx;
                    if (out_x) *out_x = sx;
                    if (out_y) *out_y = sy;
                    if (out_w) *out_w = sw;
                    if (out_h) *out_h = sh;
                    return CG_WIN_MGR_OK;
                }
            }
            frontPID = (pid_t)cg_previous_external_app_pid();
        }

        if (frontPID <= 0) {
            return CG_WIN_MGR_NO_WINDOW;
        }

        AXUIElementRef appRef = AXUIElementCreateApplication(frontPID);
        if (!appRef) {
            return CG_WIN_MGR_NO_WINDOW;
        }
        AXUIElementSetMessagingTimeout(appRef, 0.5f);

        AXUIElementRef winRef = copy_best_ax_window_for_app(appRef);
        if (!winRef) {
            CFRelease(appRef);
            return CG_WIN_MGR_NO_WINDOW;
        }
        AXUIElementSetMessagingTimeout(winRef, 0.5f);

        BOOL isFullScreen = NO;
        if (ax_copy_bool_attr(winRef, CFSTR("AXFullScreen"), &isFullScreen) && isFullScreen) {
            CFRelease(winRef);
            CFRelease(appRef);
            return CG_WIN_MGR_FULLSCREEN;
        }

        BOOL isMinimized = NO;
        if (ax_copy_bool_attr(winRef, kAXMinimizedAttribute, &isMinimized) && isMinimized) {
            AXUIElementSetAttributeValue(winRef, kAXMinimizedAttribute, kCFBooleanFalse);
        }

        CGRect rect = CGRectZero;
        if (!ax_read_window_rect(winRef, &rect)) {
            CFRelease(winRef);
            CFRelease(appRef);
            return CG_WIN_MGR_NO_WINDOW;
        }

        CGTargetWindowContext *ctx = (CGTargetWindowContext *)calloc(1, sizeof(CGTargetWindowContext));
        if (!ctx) {
            CFRelease(winRef);
            CFRelease(appRef);
            return CG_WIN_MGR_FAILED;
        }
        ctx->is_self_settings = 0;
        ctx->app_ref = appRef;
        ctx->win_ref = winRef;

        if (out_handle) *out_handle = (uintptr_t)ctx;
        if (out_x) *out_x = (int)llround(rect.origin.x);
        if (out_y) *out_y = (int)llround(rect.origin.y);
        if (out_w) *out_w = (int)llround(rect.size.width);
        if (out_h) *out_h = (int)llround(rect.size.height);
        return CG_WIN_MGR_OK;
    }
}

int cg_apply_target_window_rect(
    uintptr_t handle,
    int target_x,
    int target_y,
    int target_w,
    int target_h,
    int *out_actual_w,
    int *out_actual_h
) {
    if (handle == 0) return CG_WIN_MGR_FAILED;
    @autoreleasepool {
        CGTargetWindowContext *ctx = (CGTargetWindowContext *)handle;
        if (ctx->is_self_settings) {
            int ok = cg_set_settings_window_quartz_rect(target_x, target_y, target_w, target_h, out_actual_w, out_actual_h);
            return ok ? CG_WIN_MGR_OK : CG_WIN_MGR_FAILED;
        }

        BOOL hadEnhancedUI = NO;
        if (ax_copy_bool_attr(ctx->app_ref, CFSTR("AXEnhancedUserInterface"), &hadEnhancedUI) && hadEnhancedUI) {
            AXUIElementSetAttributeValue(ctx->app_ref, CFSTR("AXEnhancedUserInterface"), kCFBooleanFalse);
        }

        Boolean posSettable = false;
        Boolean sizeSettable = false;
        AXUIElementIsAttributeSettable(ctx->win_ref, kAXPositionAttribute, &posSettable);
        AXUIElementIsAttributeSettable(ctx->win_ref, kAXSizeAttribute, &sizeSettable);

        CGPoint pt = CGPointMake((CGFloat)target_x, (CGFloat)target_y);
        CGSize sz = CGSizeMake((CGFloat)target_w, (CGFloat)target_h);

        BOOL changed = NO;
        // 经典三段式 Size -> Position -> Size：避免跨不同分辨率显示器移动时被源显示器或旧尺寸夹紧
        if (sizeSettable) {
            if (ax_set_window_size(ctx->win_ref, sz)) changed = YES;
        }
        if (posSettable) {
            if (ax_set_window_position(ctx->win_ref, pt)) changed = YES;
        }
        if (sizeSettable) {
            if (ax_set_window_size(ctx->win_ref, sz)) changed = YES;
        }

        if (hadEnhancedUI) {
            AXUIElementSetAttributeValue(ctx->app_ref, CFSTR("AXEnhancedUserInterface"), kCFBooleanTrue);
        }

        CGRect actualRect = CGRectZero;
        if (ax_read_window_rect(ctx->win_ref, &actualRect)) {
            if (out_actual_w) *out_actual_w = (int)llround(actualRect.size.width);
            if (out_actual_h) *out_actual_h = (int)llround(actualRect.size.height);
        } else {
            if (out_actual_w) *out_actual_w = target_w;
            if (out_actual_h) *out_actual_h = target_h;
        }
        return changed ? CG_WIN_MGR_OK : CG_WIN_MGR_FAILED;
    }
}

int cg_set_target_window_position(uintptr_t handle, int target_x, int target_y) {
    if (handle == 0) return CG_WIN_MGR_FAILED;
    @autoreleasepool {
        CGTargetWindowContext *ctx = (CGTargetWindowContext *)handle;
        if (ctx->is_self_settings) {
            int sx = 0, sy = 0, sw = 0, sh = 0;
            if (cg_get_settings_window_quartz_rect(&sx, &sy, &sw, &sh) == 0) {
                return CG_WIN_MGR_FAILED;
            }
            return cg_set_settings_window_quartz_rect(target_x, target_y, sw, sh, NULL, NULL) ? CG_WIN_MGR_OK : CG_WIN_MGR_FAILED;
        }
        Boolean posSettable = false;
        AXUIElementIsAttributeSettable(ctx->win_ref, kAXPositionAttribute, &posSettable);
        if (!posSettable) {
            return CG_WIN_MGR_OK;
        }
        return ax_set_window_position(ctx->win_ref, CGPointMake((CGFloat)target_x, (CGFloat)target_y))
            ? CG_WIN_MGR_OK
            : CG_WIN_MGR_FAILED;
    }
}

void cg_release_target_window(uintptr_t handle) {
    if (handle == 0) return;
    CGTargetWindowContext *ctx = (CGTargetWindowContext *)handle;
    if (ctx->win_ref) CFRelease(ctx->win_ref);
    if (ctx->app_ref) CFRelease(ctx->app_ref);
    free(ctx);
}

static void clear_minimized_batch_locked(void) {
    if (gMinimizedBatch) {
        for (size_t i = 0; i < gMinimizedCount; i++) {
            if (gMinimizedBatch[i].win_ref) {
                CFRelease(gMinimizedBatch[i].win_ref);
            }
        }
        free(gMinimizedBatch);
        gMinimizedBatch = NULL;
    }
    gMinimizedCount = 0;

    if (gStubbornBatch) {
        for (size_t i = 0; i < gStubbornCount; i++) {
            if (gStubbornBatch[i]) {
                CFRelease(gStubbornBatch[i]);
            }
        }
        free(gStubbornBatch);
        gStubbornBatch = NULL;
    }
    gStubbornCount = 0;

    if (gSavedFocusedWin) {
        CFRelease(gSavedFocusedWin);
        gSavedFocusedWin = NULL;
    }
    gSavedFrontPID = 0;
    gMinimizedBatchTimeMs = 0;
}

static BOOL ax_element_in_list(AXUIElementRef elem, AXUIElementRef *list, size_t count) {
    if (!elem || !list) return NO;
    for (size_t i = 0; i < count; i++) {
        if (list[i] != NULL && CFEqual(elem, list[i])) {
            return YES;
        }
    }
    return NO;
}

static BOOL ax_element_in_min_batch(AXUIElementRef elem, const CGMinimizedEntry *batch, size_t count) {
    if (!elem || !batch) return NO;
    for (size_t i = 0; i < count; i++) {
        if (!batch[i].is_self_settings && batch[i].win_ref != NULL && CFEqual(elem, batch[i].win_ref)) {
            return YES;
        }
    }
    return NO;
}

static BOOL pid_has_matching_onscreen_layer0_window(CFArrayRef winList, pid_t pid, CGRect axRect) {
    if (!winList) return YES;
    CFIndex n = CFArrayGetCount(winList);
    for (CFIndex i = 0; i < n; i++) {
        CFDictionaryRef dict = (CFDictionaryRef)CFArrayGetValueAtIndex(winList, i);
        if (!dict || CFGetTypeID(dict) != CFDictionaryGetTypeID()) continue;

        CFNumberRef ownerPIDRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowOwnerPID);
        int ownerPID = 0;
        if (!ownerPIDRef || !CFNumberGetValue(ownerPIDRef, kCFNumberIntType, &ownerPID) || ownerPID != (int)pid) {
            continue;
        }

        CFNumberRef layerRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowLayer);
        int layer = -1;
        if (!layerRef || !CFNumberGetValue(layerRef, kCFNumberIntType, &layer) || layer != 0) {
            continue;
        }

        CFNumberRef alphaRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowAlpha);
        double alpha = 1.0;
        if (alphaRef) {
            CFNumberGetValue(alphaRef, kCFNumberDoubleType, &alpha);
        }
        if (alpha <= 0.01) continue;

        CFDictionaryRef boundsDict = (CFDictionaryRef)CFDictionaryGetValue(dict, kCGWindowBounds);
        CGRect bounds = CGRectZero;
        if (!boundsDict || !CGRectMakeWithDictionaryRepresentation(boundsDict, &bounds)) {
            continue;
        }
        if (bounds.size.width < 50.0 || bounds.size.height < 40.0) {
            continue;
        }
        if (fabs(bounds.origin.x - axRect.origin.x) <= 24.0 &&
            fabs(bounds.origin.y - axRect.origin.y) <= 24.0 &&
            fabs(bounds.size.width - axRect.size.width) <= 32.0 &&
            fabs(bounds.size.height - axRect.size.height) <= 32.0) {
            return YES;
        }
    }
    return NO;
}

int cg_toggle_minimize_all_windows(int *out_minimized, int *out_restored) {
    if (out_minimized) *out_minimized = 0;
    if (out_restored) *out_restored = 0;

    @autoreleasepool {
        if (!AXIsProcessTrusted()) {
            return CG_WIN_MGR_NO_ACCESSIBILITY;
        }

        pthread_mutex_lock(&gMinimizeMu);

        uint64_t nowMs = monotonic_now_ms();
        BOOL inAnimationGrace = (gMinimizedBatchTimeMs > 0 && nowMs >= gMinimizedBatchTimeMs && (nowMs - gMinimizedBatchTimeMs) < 900);

        // 1. 清理批次中已被用户手动恢复或已销毁的失效窗口
        size_t aliveIdx = 0;
        for (size_t i = 0; i < gMinimizedCount; i++) {
            CGMinimizedEntry entry = gMinimizedBatch[i];
            BOOL keep = NO;
            if (entry.is_self_settings) {
                keep = inAnimationGrace || (cg_is_settings_window_miniaturized() != 0);
            } else if (entry.win_ref != NULL) {
                BOOL isMin = NO;
                BOOL queried = ax_copy_bool_attr(entry.win_ref, kAXMinimizedAttribute, &isMin);
                if (queried && (isMin || inAnimationGrace)) {
                    keep = YES;
                }
            }
            if (keep) {
                gMinimizedBatch[aliveIdx++] = entry;
            } else {
                if (entry.win_ref) CFRelease(entry.win_ref);
            }
        }
        gMinimizedCount = aliveIdx;

        // 2. 枚举当前桌面 Space 上所有可见、未最小化且支持最小化的普通窗口
        __block pid_t frontPID = 0;
        __block NSArray<NSRunningApplication *> *runningApps = nil;
        run_on_main_sync_wm(^{
            @autoreleasepool {
                NSWorkspace *ws = [NSWorkspace sharedWorkspace];
                NSRunningApplication *front = [ws frontmostApplication];
                if (front && ![front isTerminated]) {
                    frontPID = front.processIdentifier;
                }
                runningApps = [[[ws runningApplications] copy] autorelease];
                [runningApps retain];
            }
        });
        if (runningApps) {
            [runningApps autorelease];
        }

        pid_t selfPID = getpid();
        if (frontPID == selfPID && cg_is_settings_window_key() == 0) {
            pid_t prevPID = (pid_t)cg_previous_external_app_pid();
            if (prevPID > 0) {
                frontPID = prevPID;
            }
        }

        CFArrayRef onScreenWins = CGWindowListCopyWindowInfo(
            kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements,
            kCGNullWindowID
        );

        NSMutableSet<NSNumber *> *onScreenPIDs = [NSMutableSet set];
        if (onScreenWins) {
            CFIndex total = CFArrayGetCount(onScreenWins);
            for (CFIndex i = 0; i < total; i++) {
                CFDictionaryRef dict = (CFDictionaryRef)CFArrayGetValueAtIndex(onScreenWins, i);
                if (!dict || CFGetTypeID(dict) != CFDictionaryGetTypeID()) continue;
                CFNumberRef layerRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowLayer);
                int layer = -1;
                if (!layerRef || !CFNumberGetValue(layerRef, kCFNumberIntType, &layer) || layer != 0) continue;
                CFNumberRef pidRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowOwnerPID);
                int pidVal = 0;
                if (pidRef && CFNumberGetValue(pidRef, kCFNumberIntType, &pidVal) && pidVal > 0) {
                    [onScreenPIDs addObject:@(pidVal)];
                }
            }
        }

        NSSet<NSString *> *ignoredBundles = [NSSet setWithArray:@[
            @"com.apple.dock",
            @"com.apple.WindowServer",
            @"com.apple.controlcenter",
            @"com.apple.notificationcenterui",
            @"com.apple.systemuiserver",
            @"com.apple.Spotlight",
            @"com.apple.loginwindow",
            @"com.apple.Wallpaper"
        ]];

        size_t cap = 32;
        CGMinimizedEntry *candidates = (CGMinimizedEntry *)calloc(cap, sizeof(CGMinimizedEntry));
        size_t candCount = 0;
        size_t freshCount = 0;

        if (cg_get_settings_window_number_if_open() != 0) {
            BOOL selfInGraceBatch = NO;
            if (inAnimationGrace) {
                for (size_t i = 0; i < gMinimizedCount; i++) {
                    if (gMinimizedBatch[i].is_self_settings) {
                        selfInGraceBatch = YES;
                        break;
                    }
                }
            }
            if (!selfInGraceBatch) {
                candidates[candCount].is_self_settings = 1;
                candidates[candCount].pid = selfPID;
                candidates[candCount].win_ref = NULL;
                candCount++;
                freshCount++;
            }
        }

        for (NSRunningApplication *app in runningApps) {
            if (!app || [app isTerminated] || [app isHidden]) continue;
            pid_t pid = app.processIdentifier;
            if (pid <= 0 || pid == selfPID) continue;
            if (app.activationPolicy != NSApplicationActivationPolicyRegular) continue;
            if (app.bundleIdentifier && [ignoredBundles containsObject:app.bundleIdentifier]) continue;
            if (![onScreenPIDs containsObject:@((int)pid)]) continue;

            AXUIElementRef appRef = AXUIElementCreateApplication(pid);
            if (!appRef) continue;
            AXUIElementSetMessagingTimeout(appRef, 0.35f);

            CFTypeRef winsVal = NULL;
            if (AXUIElementCopyAttributeValue(appRef, kAXWindowsAttribute, &winsVal) == kAXErrorSuccess &&
                winsVal != NULL && CFGetTypeID(winsVal) == CFArrayGetTypeID()) {
                CFArrayRef wins = (CFArrayRef)winsVal;
                CFIndex wn = CFArrayGetCount(wins);
                for (CFIndex wi = 0; wi < wn; wi++) {
                    AXUIElementRef w = (AXUIElementRef)CFArrayGetValueAtIndex(wins, wi);
                    if (!w || CFGetTypeID(w) != AXUIElementGetTypeID()) continue;
                    if (is_desktop_or_non_manageable_subrole(w)) continue;

                    BOOL isMin = NO;
                    if (ax_copy_bool_attr(w, kAXMinimizedAttribute, &isMin) && isMin) continue;

                    BOOL isFS = NO;
                    if (ax_copy_bool_attr(w, CFSTR("AXFullScreen"), &isFS) && isFS) continue;

                    Boolean settable = false;
                    if (AXUIElementIsAttributeSettable(w, kAXMinimizedAttribute, &settable) != kAXErrorSuccess || !settable) {
                        continue;
                    }

                    CGRect axRect = CGRectZero;
                    if (!ax_read_window_rect(w, &axRect)) continue;
                    if (!pid_has_matching_onscreen_layer0_window(onScreenWins, pid, axRect)) continue;
                    if (inAnimationGrace && ax_element_in_min_batch(w, gMinimizedBatch, gMinimizedCount)) {
                        continue;
                    }

                    if (candCount >= cap) {
                        cap *= 2;
                        CGMinimizedEntry *grown = (CGMinimizedEntry *)realloc(candidates, cap * sizeof(CGMinimizedEntry));
                        if (!grown) break;
                        candidates = grown;
                    }
                    CFRetain(w);
                    AXUIElementSetMessagingTimeout(w, 0.35f);
                    candidates[candCount].is_self_settings = 0;
                    candidates[candCount].pid = pid;
                    candidates[candCount].win_ref = w;
                    candCount++;

                    if (!ax_element_in_list(w, gStubbornBatch, gStubbornCount)) {
                        freshCount++;
                    }
                }
            }
            if (winsVal) CFRelease(winsVal);
            CFRelease(appRef);
        }

        if (onScreenWins) {
            CFRelease(onScreenWins);
        }

        // 3. 若当前无新增可见窗口且上次最小化的批次仍存在 -> 精准恢复上次被收起的窗口
        if (gMinimizedCount > 0 && freshCount == 0) {
            for (size_t i = 0; i < candCount; i++) {
                if (candidates[i].win_ref) CFRelease(candidates[i].win_ref);
            }
            free(candidates);

            int restored = 0;
            for (size_t idx = gMinimizedCount; idx > 0; idx--) {
                CGMinimizedEntry entry = gMinimizedBatch[idx - 1];
                if (entry.is_self_settings) {
                    cg_set_settings_window_miniaturized(0);
                    restored++;
                } else if (entry.win_ref != NULL) {
                    if (AXUIElementSetAttributeValue(entry.win_ref, kAXMinimizedAttribute, kCFBooleanFalse) == kAXErrorSuccess) {
                        restored++;
                    }
                }
            }

            pid_t restorePID = gSavedFrontPID;
            AXUIElementRef restoreWin = gSavedFocusedWin ? (AXUIElementRef)CFRetain(gSavedFocusedWin) : NULL;
            clear_minimized_batch_locked();
            pthread_mutex_unlock(&gMinimizeMu);

            if (restorePID > 0) {
                run_on_main_sync_wm(^{
                    @autoreleasepool {
                        NSRunningApplication *targetApp = [NSRunningApplication runningApplicationWithProcessIdentifier:restorePID];
                        if (targetApp && ![targetApp isTerminated]) {
                            if (@available(macOS 14.0, *)) {
                                if (NSApp != nil) {
                                    [NSApp yieldActivationToApplication:targetApp];
                                }
                            }
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
                            [targetApp activateWithOptions:NSApplicationActivateIgnoringOtherApps];
#pragma clang diagnostic pop
                        }
                    }
                });
            }
            if (restoreWin) {
                AXUIElementPerformAction(restoreWin, kAXRaiseAction);
                AXUIElementSetAttributeValue(restoreWin, kAXMainAttribute, kCFBooleanTrue);
                CFRelease(restoreWin);
            }

            if (out_restored) *out_restored = restored;
            return CG_WIN_MGR_OK;
        }

        // 4. 否则执行「一键最小化所有窗口」并记录本批次
        clear_minimized_batch_locked();

        if (candCount == 0) {
            free(candidates);
            pthread_mutex_unlock(&gMinimizeMu);
            return CG_WIN_MGR_OK;
        }

        AXUIElementRef focusedBefore = NULL;
        if (frontPID > 0 && frontPID != selfPID) {
            AXUIElementRef frontAppRef = AXUIElementCreateApplication(frontPID);
            if (frontAppRef) {
                AXUIElementSetMessagingTimeout(frontAppRef, 0.35f);
                focusedBefore = copy_best_ax_window_for_app(frontAppRef);
                CFRelease(frontAppRef);
            }
        }

        gMinimizedBatch = (CGMinimizedEntry *)calloc(candCount, sizeof(CGMinimizedEntry));
        gStubbornBatch = (AXUIElementRef *)calloc(candCount, sizeof(AXUIElementRef));
        int minimized = 0;

        for (size_t i = 0; i < candCount; i++) {
            CGMinimizedEntry cand = candidates[i];
            if (cand.is_self_settings) {
                cg_set_settings_window_miniaturized(1);
                if (gMinimizedBatch) {
                    gMinimizedBatch[gMinimizedCount++] = cand;
                }
                minimized++;
                continue;
            }

            if (AXUIElementSetAttributeValue(cand.win_ref, kAXMinimizedAttribute, kCFBooleanTrue) == kAXErrorSuccess) {
                if (gMinimizedBatch) {
                    gMinimizedBatch[gMinimizedCount++] = cand; // 转移所有权
                } else {
                    CFRelease(cand.win_ref);
                }
                minimized++;
            } else {
                if (gStubbornBatch) {
                    gStubbornBatch[gStubbornCount++] = cand.win_ref; // 转移所有权记录顽固窗口
                } else {
                    CFRelease(cand.win_ref);
                }
            }
        }
        free(candidates);

        if (minimized > 0) {
            gSavedFrontPID = frontPID;
            gSavedFocusedWin = focusedBefore;
            gMinimizedBatchTimeMs = monotonic_now_ms();
        } else {
            if (focusedBefore) CFRelease(focusedBefore);
            clear_minimized_batch_locked();
        }

        pthread_mutex_unlock(&gMinimizeMu);

        if (out_minimized) *out_minimized = minimized;
        return CG_WIN_MGR_OK;
    }
}
