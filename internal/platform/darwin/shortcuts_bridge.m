//go:build darwin

#import "bridge.h"
#import <Cocoa/Cocoa.h>
#import <Carbon/Carbon.h>
#import <ApplicationServices/ApplicationServices.h>
#include <pthread.h>
#include <stdlib.h>
#include <string.h>

extern void cgGoSpecialComboTriggered(int comboID);
extern void cgGoSpecialModifierEvent(int physMod, int isDown, int allowedMask);
extern void cgGoSpecialOtherActivity(void);

// Device-dependent modifier masks from <IOKit/hidsystem/IOLLEvent.h>
#define CG_NX_DEVICELCTLKEYMASK   0x00000001ULL
#define CG_NX_DEVICELSHIFTKEYMASK 0x00000002ULL
#define CG_NX_DEVICERSHIFTKEYMASK 0x00000004ULL
#define CG_NX_DEVICELCMDKEYMASK   0x00000008ULL
#define CG_NX_DEVICERCMDKEYMASK   0x00000010ULL
#define CG_NX_DEVICELALTKEYMASK   0x00000020ULL
#define CG_NX_DEVICERALTKEYMASK   0x00000040ULL
#define CG_NX_DEVICERCTLKEYMASK   0x00002000ULL

enum {
    CG_PHYS_NONE   = 0,
    CG_PHYS_LCTRL  = 1 << 0,
    CG_PHYS_RCTRL  = 1 << 1,
    CG_PHYS_LALT   = 1 << 2,
    CG_PHYS_RALT   = 1 << 3,
    CG_PHYS_LSHIFT = 1 << 4,
    CG_PHYS_RSHIFT = 1 << 5,
    CG_PHYS_LSUPER = 1 << 6,
    CG_PHYS_RSUPER = 1 << 7,
    CG_PHYS_FN     = 1 << 8,
};

enum {
    CG_SIDE_NONE  = 0,
    CG_SIDE_LEFT  = 1,
    CG_SIDE_RIGHT = 2,
    CG_SIDE_BOTH  = 3,
    CG_SIDE_ANY   = 4,
};

static pthread_mutex_t gSpecialScMu = PTHREAD_MUTEX_INITIALIZER;
static CGSidedComboSpec *gComboSpecs = NULL;
static size_t gComboCount = 0;
static int gNeedTapMonitor = 0;
static int gRecordingActive = 0;
static int gPhysHeldMask = 0;
static int gSwallowedKeyCode = -1;

// Main-thread owned monitor handles
static CFMachPortRef gEventTap = NULL;
static CFRunLoopSourceRef gEventTapSource = NULL;
static int gEventTapIsActiveMode = 0;
static id gGlobalNSEventMonitor = nil;
static id gLocalNSEventMonitor = nil;
static NSTimer *gTapRetryTimer = nil;

static void run_on_main_shortcut_sync(dispatch_block_t block) {
    if ([NSThread isMainThread] || NSApp == nil || ![NSApp isRunning]) {
        block();
    } else {
        dispatch_sync(dispatch_get_main_queue(), block);
    }
}

static int scan_layout_for_char(const UCKeyboardLayout *layout, unsigned short target) {
    if (!layout) return -1;
    UInt32 kbdType = LMGetKbdType();
    for (int code = 0; code < 128; code++) {
        UInt32 deadKeyState = 0;
        UniChar chars[4];
        UniCharCount len = 0;
        OSStatus status = UCKeyTranslate(
            layout,
            (UInt16)code,
            kUCKeyActionDown,
            0,
            kbdType,
            kUCKeyTranslateNoDeadKeysBit,
            &deadKeyState,
            4,
            &len,
            chars
        );
        if (status == noErr && len == 1) {
            UniChar c = chars[0];
            if (c >= 'A' && c <= 'Z') {
                c = (UniChar)(c - 'A' + 'a');
            }
            if (c == target) {
                return code;
            }
        }
    }
    return -1;
}

int cg_keycode_for_ascii_letter(unsigned short lower_ascii) {
    __block int resolved = -1;
    run_on_main_shortcut_sync(^{
        @autoreleasepool {
            TISInputSourceRef src = TISCopyCurrentKeyboardLayoutInputSource();
            if (src == NULL) {
                return;
            }
            CFDataRef data = (CFDataRef)TISGetInputSourceProperty(src, kTISPropertyUnicodeKeyLayoutData);
            if (data == NULL) {
                CFRelease(src);
                src = TISCopyCurrentASCIICapableKeyboardLayoutInputSource();
                if (src == NULL) {
                    return;
                }
                data = (CFDataRef)TISGetInputSourceProperty(src, kTISPropertyUnicodeKeyLayoutData);
                if (data == NULL) {
                    CFRelease(src);
                    return;
                }
            }
            resolved = scan_layout_for_char((const UCKeyboardLayout *)CFDataGetBytePtr(data), lower_ascii);
            CFRelease(src);
        }
    });
    return resolved;
}

static int compute_allowed_phys_mask(CGEventFlags flags) {
    int mask = 0;
    if ((flags & kCGEventFlagMaskControl) != 0) {
        mask |= (CG_PHYS_LCTRL | CG_PHYS_RCTRL);
    }
    if ((flags & kCGEventFlagMaskAlternate) != 0) {
        mask |= (CG_PHYS_LALT | CG_PHYS_RALT);
    }
    if ((flags & kCGEventFlagMaskShift) != 0) {
        mask |= (CG_PHYS_LSHIFT | CG_PHYS_RSHIFT);
    }
    if ((flags & kCGEventFlagMaskCommand) != 0) {
        mask |= (CG_PHYS_LSUPER | CG_PHYS_RSUPER);
    }
    if ((flags & kCGEventFlagMaskSecondaryFn) != 0) {
        mask |= CG_PHYS_FN;
    }
    return mask;
}

// Must be called with gSpecialScMu held.
static int decode_flags_changed_locked(
    uint16_t keyCode,
    CGEventFlags flags,
    int *outIsDown,
    int *outAllowedMask,
    int *outOtherActivity
) {
    *outIsDown = 0;
    *outOtherActivity = 0;
    int allowed = compute_allowed_phys_mask(flags);
    *outAllowedMask = allowed;
    gPhysHeldMask &= allowed;

    int mod = CG_PHYS_NONE;
    uint64_t devBit = 0;
    uint64_t famPair = 0;
    CGEventFlags highMask = 0;

    switch (keyCode) {
        case 59: // kVK_Control (Left)
            mod = CG_PHYS_LCTRL;
            devBit = CG_NX_DEVICELCTLKEYMASK;
            famPair = CG_NX_DEVICELCTLKEYMASK | CG_NX_DEVICERCTLKEYMASK;
            highMask = kCGEventFlagMaskControl;
            break;
        case 62: // kVK_RightControl
            mod = CG_PHYS_RCTRL;
            devBit = CG_NX_DEVICERCTLKEYMASK;
            famPair = CG_NX_DEVICELCTLKEYMASK | CG_NX_DEVICERCTLKEYMASK;
            highMask = kCGEventFlagMaskControl;
            break;
        case 58: // kVK_Option (Left)
            mod = CG_PHYS_LALT;
            devBit = CG_NX_DEVICELALTKEYMASK;
            famPair = CG_NX_DEVICELALTKEYMASK | CG_NX_DEVICERALTKEYMASK;
            highMask = kCGEventFlagMaskAlternate;
            break;
        case 61: // kVK_RightOption
            mod = CG_PHYS_RALT;
            devBit = CG_NX_DEVICERALTKEYMASK;
            famPair = CG_NX_DEVICELALTKEYMASK | CG_NX_DEVICERALTKEYMASK;
            highMask = kCGEventFlagMaskAlternate;
            break;
        case 56: // kVK_Shift (Left)
            mod = CG_PHYS_LSHIFT;
            devBit = CG_NX_DEVICELSHIFTKEYMASK;
            famPair = CG_NX_DEVICELSHIFTKEYMASK | CG_NX_DEVICERSHIFTKEYMASK;
            highMask = kCGEventFlagMaskShift;
            break;
        case 60: // kVK_RightShift
            mod = CG_PHYS_RSHIFT;
            devBit = CG_NX_DEVICERSHIFTKEYMASK;
            famPair = CG_NX_DEVICELSHIFTKEYMASK | CG_NX_DEVICERSHIFTKEYMASK;
            highMask = kCGEventFlagMaskShift;
            break;
        case 55: // kVK_Command (Left)
            mod = CG_PHYS_LSUPER;
            devBit = CG_NX_DEVICELCMDKEYMASK;
            famPair = CG_NX_DEVICELCMDKEYMASK | CG_NX_DEVICERCMDKEYMASK;
            highMask = kCGEventFlagMaskCommand;
            break;
        case 54: // kVK_RightCommand
            mod = CG_PHYS_RSUPER;
            devBit = CG_NX_DEVICERCMDKEYMASK;
            famPair = CG_NX_DEVICELCMDKEYMASK | CG_NX_DEVICERCMDKEYMASK;
            highMask = kCGEventFlagMaskCommand;
            break;
        case 63:  // kVK_Function
        case 179: // Apple Globe / Fn HID bridge keycode
            mod = CG_PHYS_FN;
            *outIsDown = ((flags & kCGEventFlagMaskSecondaryFn) != 0) ? 1 : 0;
            if (*outIsDown) {
                gPhysHeldMask |= CG_PHYS_FN;
            } else {
                gPhysHeldMask &= ~CG_PHYS_FN;
            }
            return mod;
        default:
            *outOtherActivity = 1;
            return CG_PHYS_NONE;
    }

    int isDown = 0;
    if ((flags & highMask) == 0) {
        isDown = 0;
    } else if ((flags & famPair) != 0) {
        isDown = ((flags & devBit) != 0) ? 1 : 0;
    } else {
        isDown = ((gPhysHeldMask & mod) == 0) ? 1 : 0;
    }

    if (isDown) {
        gPhysHeldMask |= mod;
    } else {
        gPhysHeldMask &= ~mod;
    }
    *outIsDown = isDown;
    return mod;
}

static BOOL side_spec_matches(uint8_t spec, BOOL leftHeld, BOOL rightHeld) {
    switch (spec) {
        case CG_SIDE_NONE:
            return !leftHeld && !rightHeld;
        case CG_SIDE_LEFT:
            return leftHeld && !rightHeld;
        case CG_SIDE_RIGHT:
            return !leftHeld && rightHeld;
        case CG_SIDE_BOTH:
            return leftHeld && rightHeld;
        case CG_SIDE_ANY:
            return leftHeld || rightHeld;
        default:
            return NO;
    }
}

static void resolve_effective_sides_locked(
    CGEventFlags flags,
    BOOL *lCtrl, BOOL *rCtrl,
    BOOL *lAlt, BOOL *rAlt,
    BOOL *lShift, BOOL *rShift,
    BOOL *lCmd, BOOL *rCmd
) {
    int allowed = compute_allowed_phys_mask(flags);
    gPhysHeldMask &= allowed;

    if ((flags & kCGEventFlagMaskControl) == 0) {
        *lCtrl = NO; *rCtrl = NO;
    } else if ((flags & (CG_NX_DEVICELCTLKEYMASK | CG_NX_DEVICERCTLKEYMASK)) != 0) {
        *lCtrl = (flags & CG_NX_DEVICELCTLKEYMASK) != 0;
        *rCtrl = (flags & CG_NX_DEVICERCTLKEYMASK) != 0;
    } else {
        *lCtrl = (gPhysHeldMask & CG_PHYS_LCTRL) != 0;
        *rCtrl = (gPhysHeldMask & CG_PHYS_RCTRL) != 0;
    }

    if ((flags & kCGEventFlagMaskAlternate) == 0) {
        *lAlt = NO; *rAlt = NO;
    } else if ((flags & (CG_NX_DEVICELALTKEYMASK | CG_NX_DEVICERALTKEYMASK)) != 0) {
        *lAlt = (flags & CG_NX_DEVICELALTKEYMASK) != 0;
        *rAlt = (flags & CG_NX_DEVICERALTKEYMASK) != 0;
    } else {
        *lAlt = (gPhysHeldMask & CG_PHYS_LALT) != 0;
        *rAlt = (gPhysHeldMask & CG_PHYS_RALT) != 0;
    }

    if ((flags & kCGEventFlagMaskShift) == 0) {
        *lShift = NO; *rShift = NO;
    } else if ((flags & (CG_NX_DEVICELSHIFTKEYMASK | CG_NX_DEVICERSHIFTKEYMASK)) != 0) {
        *lShift = (flags & CG_NX_DEVICELSHIFTKEYMASK) != 0;
        *rShift = (flags & CG_NX_DEVICERSHIFTKEYMASK) != 0;
    } else {
        *lShift = (gPhysHeldMask & CG_PHYS_LSHIFT) != 0;
        *rShift = (gPhysHeldMask & CG_PHYS_RSHIFT) != 0;
    }

    if ((flags & kCGEventFlagMaskCommand) == 0) {
        *lCmd = NO; *rCmd = NO;
    } else if ((flags & (CG_NX_DEVICELCMDKEYMASK | CG_NX_DEVICERCMDKEYMASK)) != 0) {
        *lCmd = (flags & CG_NX_DEVICELCMDKEYMASK) != 0;
        *rCmd = (flags & CG_NX_DEVICERCMDKEYMASK) != 0;
    } else {
        *lCmd = (gPhysHeldMask & CG_PHYS_LSUPER) != 0;
        *rCmd = (gPhysHeldMask & CG_PHYS_RSUPER) != 0;
    }
}

static BOOL keycode_matches_spec(uint16_t actualKeyCode, uint16_t specKeyCode) {
    if (actualKeyCode == specKeyCode) {
        return YES;
    }
    // Treat Return (36) and Keypad Enter (76) equivalently
    if (specKeyCode == 36 && actualKeyCode == 76) {
        return YES;
    }
    return NO;
}

static CGEventRef special_event_tap_callback(
    CGEventTapProxy proxy,
    CGEventType type,
    CGEventRef event,
    void *userInfo
) {
    (void)proxy;
    (void)userInfo;

    if (type == kCGEventTapDisabledByTimeout || type == kCGEventTapDisabledByUserInput) {
        if (gEventTap != NULL) {
            CGEventTapEnable(gEventTap, true);
        }
        return event;
    }
    if (!event) {
        return event;
    }
    if (CGEventGetIntegerValueField(event, kCGEventSourceUserData) == CG_SYNTHETIC_EVENT_TAG) {
        return event;
    }

    if (type == kCGEventFlagsChanged) {
        uint16_t keyCode = (uint16_t)CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
        CGEventFlags flags = CGEventGetFlags(event);
        int isDown = 0;
        int allowed = 0;
        int otherAct = 0;

        pthread_mutex_lock(&gSpecialScMu);
        int mod = decode_flags_changed_locked(keyCode, flags, &isDown, &allowed, &otherAct);
        pthread_mutex_unlock(&gSpecialScMu);

        if (mod != CG_PHYS_NONE) {
            cgGoSpecialModifierEvent(mod, isDown, allowed);
        } else if (otherAct) {
            cgGoSpecialOtherActivity();
        }
        return event;
    }

    if (type == kCGEventKeyDown) {
        uint16_t keyCode = (uint16_t)CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
        CGEventFlags flags = CGEventGetFlags(event);
        int64_t isAutoRepeat = CGEventGetIntegerValueField(event, kCGKeyboardEventAutorepeat);

        int matchedID = -1;
        BOOL swallow = NO;

        pthread_mutex_lock(&gSpecialScMu);
        if (!gRecordingActive && gComboCount > 0 && gComboSpecs != NULL) {
            BOOL lCtrl, rCtrl, lAlt, rAlt, lShift, rShift, lCmd, rCmd;
            resolve_effective_sides_locked(flags, &lCtrl, &rCtrl, &lAlt, &rAlt, &lShift, &rShift, &lCmd, &rCmd);
            for (size_t i = 0; i < gComboCount; i++) {
                const CGSidedComboSpec *sp = &gComboSpecs[i];
                if (keycode_matches_spec(keyCode, sp->key_code) &&
                    side_spec_matches(sp->ctrl_side, lCtrl, rCtrl) &&
                    side_spec_matches(sp->alt_side, lAlt, rAlt) &&
                    side_spec_matches(sp->shift_side, lShift, rShift) &&
                    side_spec_matches(sp->super_side, lCmd, rCmd)) {
                    swallow = YES;
                    gSwallowedKeyCode = (int)keyCode;
                    if (isAutoRepeat == 0) {
                        matchedID = sp->id;
                    }
                    break;
                }
            }
        }
        pthread_mutex_unlock(&gSpecialScMu);

        cgGoSpecialOtherActivity();
        if (matchedID >= 0) {
            cgGoSpecialComboTriggered(matchedID);
        }
        if (swallow && gEventTapIsActiveMode) {
            return NULL;
        }
        return event;
    }

    if (type == kCGEventKeyUp) {
        uint16_t keyCode = (uint16_t)CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
        BOOL swallowUp = NO;
        pthread_mutex_lock(&gSpecialScMu);
        if (gSwallowedKeyCode == (int)keyCode) {
            gSwallowedKeyCode = -1;
            swallowUp = YES;
        }
        pthread_mutex_unlock(&gSpecialScMu);
        if (swallowUp && gEventTapIsActiveMode) {
            return NULL;
        }
        return event;
    }

    if (type == kCGEventLeftMouseDown ||
        type == kCGEventRightMouseDown ||
        type == kCGEventOtherMouseDown ||
        type == kCGEventScrollWheel) {
        cgGoSpecialOtherActivity();
    }
    return event;
}

static BOOL is_event_tap_live_on_main(void) {
    return gEventTap != NULL && CGEventTapIsEnabled(gEventTap);
}

static void handle_nsevent_fallback_on_main(NSEvent *ev) {
    if (!ev || is_event_tap_live_on_main()) {
        return;
    }
    NSEventType t = [ev type];
    if (t == NSEventTypeFlagsChanged) {
        uint16_t keyCode = [ev keyCode];
        CGEventFlags flags = (CGEventFlags)[ev modifierFlags];
        int isDown = 0;
        int allowed = 0;
        int otherAct = 0;

        pthread_mutex_lock(&gSpecialScMu);
        int mod = decode_flags_changed_locked(keyCode, flags, &isDown, &allowed, &otherAct);
        pthread_mutex_unlock(&gSpecialScMu);

        if (mod != CG_PHYS_NONE) {
            cgGoSpecialModifierEvent(mod, isDown, allowed);
        } else if (otherAct) {
            cgGoSpecialOtherActivity();
        }
        return;
    }
    if (t == NSEventTypeKeyDown ||
        t == NSEventTypeLeftMouseDown ||
        t == NSEventTypeRightMouseDown ||
        t == NSEventTypeOtherMouseDown ||
        t == NSEventTypeScrollWheel) {
        cgGoSpecialOtherActivity();
    }
}

static void teardown_event_tap_on_main(void) {
    if (gEventTap != NULL) {
        CGEventTapEnable(gEventTap, false);
    }
    if (gEventTapSource != NULL) {
        CFRunLoopRemoveSource(CFRunLoopGetMain(), gEventTapSource, kCFRunLoopCommonModes);
        CFRelease(gEventTapSource);
        gEventTapSource = NULL;
    }
    if (gEventTap != NULL) {
        CFMachPortInvalidate(gEventTap);
        CFRelease(gEventTap);
        gEventTap = NULL;
    }
    gEventTapIsActiveMode = 0;
}

static void teardown_nsevent_monitors_on_main(void) {
    if (gGlobalNSEventMonitor != nil) {
        [NSEvent removeMonitor:gGlobalNSEventMonitor];
        gGlobalNSEventMonitor = nil;
    }
    if (gLocalNSEventMonitor != nil) {
        [NSEvent removeMonitor:gLocalNSEventMonitor];
        gLocalNSEventMonitor = nil;
    }
}

static void stop_retry_timer_on_main(void) {
    if (gTapRetryTimer != nil) {
        [gTapRetryTimer invalidate];
        gTapRetryTimer = nil;
    }
}

static void reconcile_monitors_on_main(void);

static void ensure_retry_timer_on_main(void) {
    if (gTapRetryTimer != nil || NSApp == nil || ![NSApp isRunning]) {
        return;
    }
    gTapRetryTimer = [NSTimer scheduledTimerWithTimeInterval:1.5
                                                     repeats:YES
                                                       block:^(NSTimer * _Nonnull timer) {
        (void)timer;
        reconcile_monitors_on_main();
    }];
}

static void reconcile_monitors_on_main(void) {
    @autoreleasepool {
        pthread_mutex_lock(&gSpecialScMu);
        int needTap = gNeedTapMonitor;
        int recActive = gRecordingActive;
        size_t comboCount = gComboCount;
        pthread_mutex_unlock(&gSpecialScMu);

        BOOL wantAny = (needTap != 0) || (recActive != 0) || (comboCount > 0);
        if (!wantAny || NSApp == nil || ![NSApp isRunning]) {
            stop_retry_timer_on_main();
            teardown_event_tap_on_main();
            teardown_nsevent_monitors_on_main();
            return;
        }

        // 1. Always keep NSEvent Global + Local fallback monitors ready so double-tap modifiers & Fn
        // work out-of-the-box even before Accessibility permission is granted!
        if (gGlobalNSEventMonitor == nil) {
            NSEventMask globalMask = NSEventMaskFlagsChanged |
                                     NSEventMaskKeyDown |
                                     NSEventMaskLeftMouseDown |
                                     NSEventMaskRightMouseDown |
                                     NSEventMaskOtherMouseDown |
                                     NSEventMaskScrollWheel;
            gGlobalNSEventMonitor = [NSEvent addGlobalMonitorForEventsMatchingMask:globalMask
                                                                           handler:^(NSEvent * _Nonnull ev) {
                handle_nsevent_fallback_on_main(ev);
            }];
        }
        if (gLocalNSEventMonitor == nil) {
            NSEventMask localMask = NSEventMaskFlagsChanged |
                                    NSEventMaskKeyDown |
                                    NSEventMaskLeftMouseDown |
                                    NSEventMaskRightMouseDown |
                                    NSEventMaskOtherMouseDown |
                                    NSEventMaskScrollWheel;
            gLocalNSEventMonitor = [NSEvent addLocalMonitorForEventsMatchingMask:localMask
                                                                         handler:^NSEvent * _Nullable(NSEvent * _Nonnull ev) {
                handle_nsevent_fallback_on_main(ev);
                return ev;
            }];
        }

        // 2. Install or upgrade CGEventTap when Accessibility is trusted:
        //    - Active tap (kCGEventTapOptionDefault) when sided key combinations need swallowing
        //    - Passive tap (kCGEventTapOptionListenOnly) when only tap modifiers / Fn are active
        int wantActiveTap = (comboCount > 0) ? 1 : 0;
        if (gEventTap != NULL && gEventTapIsActiveMode != wantActiveTap) {
            teardown_event_tap_on_main();
        }

        if (gEventTap == NULL) {
            if (AXIsProcessTrusted()) {
                CGEventMask mask = CGEventMaskBit(kCGEventKeyDown) |
                                   CGEventMaskBit(kCGEventKeyUp) |
                                   CGEventMaskBit(kCGEventFlagsChanged) |
                                   CGEventMaskBit(kCGEventLeftMouseDown) |
                                   CGEventMaskBit(kCGEventRightMouseDown) |
                                   CGEventMaskBit(kCGEventOtherMouseDown) |
                                   CGEventMaskBit(kCGEventScrollWheel);
                CGEventTapOptions tapOpt = wantActiveTap ? kCGEventTapOptionDefault : kCGEventTapOptionListenOnly;
                CFMachPortRef tap = CGEventTapCreate(
                    kCGSessionEventTap,
                    kCGHeadInsertEventTap,
                    tapOpt,
                    mask,
                    special_event_tap_callback,
                    NULL
                );
                if (tap != NULL) {
                    CFRunLoopSourceRef src = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0);
                    if (src != NULL) {
                        gEventTap = tap;
                        gEventTapSource = src;
                        gEventTapIsActiveMode = wantActiveTap;
                        CFRunLoopAddSource(CFRunLoopGetMain(), src, kCFRunLoopCommonModes);
                        CGEventTapEnable(tap, true);
                    } else {
                        CFMachPortInvalidate(tap);
                        CFRelease(tap);
                    }
                }
            }
        } else if (!CGEventTapIsEnabled(gEventTap)) {
            CGEventTapEnable(gEventTap, true);
        }

        if (gEventTap == NULL) {
            ensure_retry_timer_on_main();
        } else {
            stop_retry_timer_on_main();
        }
    }
}

void cg_sync_special_shortcut_monitors(
    int need_tap_monitor,
    int recording_active,
    const CGSidedComboSpec *combos,
    size_t combo_count
) {
    CGSidedComboSpec *copied = NULL;
    if (combos != NULL && combo_count > 0) {
        copied = (CGSidedComboSpec *)calloc(combo_count, sizeof(CGSidedComboSpec));
        if (copied != NULL) {
            memcpy(copied, combos, combo_count * sizeof(CGSidedComboSpec));
        } else {
            combo_count = 0;
        }
    }

    pthread_mutex_lock(&gSpecialScMu);
    if (gComboSpecs != NULL) {
        free(gComboSpecs);
    }
    gComboSpecs = copied;
    gComboCount = combo_count;
    gNeedTapMonitor = need_tap_monitor ? 1 : 0;
    gRecordingActive = recording_active ? 1 : 0;
    if (!gNeedTapMonitor && !gRecordingActive && gComboCount == 0) {
        gPhysHeldMask = 0;
        gSwallowedKeyCode = -1;
    }
    pthread_mutex_unlock(&gSpecialScMu);

    run_on_main_shortcut_sync(^{
        reconcile_monitors_on_main();
    });
}

void cg_shutdown_special_shortcut_monitors(void) {
    pthread_mutex_lock(&gSpecialScMu);
    if (gComboSpecs != NULL) {
        free(gComboSpecs);
        gComboSpecs = NULL;
    }
    gComboCount = 0;
    gNeedTapMonitor = 0;
    gRecordingActive = 0;
    gPhysHeldMask = 0;
    gSwallowedKeyCode = -1;
    pthread_mutex_unlock(&gSpecialScMu);

    run_on_main_shortcut_sync(^{
        stop_retry_timer_on_main();
        teardown_event_tap_on_main();
        teardown_nsevent_monitors_on_main();
    });
}
