//go:build darwin

#import "bridge.h"
#import <Cocoa/Cocoa.h>
#import <Carbon/Carbon.h>
#include <stdlib.h>
#include <string.h>

static void im_run_on_main_sync(dispatch_block_t block) {
    if ([NSThread isMainThread] || NSApp == nil || ![NSApp isRunning]) {
        block();
    } else {
        dispatch_sync(dispatch_get_main_queue(), block);
    }
}

static char *im_dup_nsstring(NSString *s) {
    if (!s) return strdup("");
    const char *utf8 = [s UTF8String];
    return strdup(utf8 ? utf8 : "");
}

static BOOL im_is_selectable_keyboard_type(CFStringRef srcType) {
    if (!srcType) return NO;
    return CFEqual(srcType, kTISTypeKeyboardLayout) ||
           CFEqual(srcType, kTISTypeKeyboardInputMode) ||
           CFEqual(srcType, kTISTypeKeyboardInputMethodWithoutModes);
}

CGInputSourceList cg_list_input_sources(void) {
    __block CGInputSourceList out;
    memset(&out, 0, sizeof(out));

    im_run_on_main_sync(^{
        @autoreleasepool {
            NSDictionary *filter = @{
                (NSString *)kTISPropertyInputSourceCategory: (NSString *)kTISCategoryKeyboardInputSource,
                (NSString *)kTISPropertyInputSourceIsSelectCapable: @YES,
                (NSString *)kTISPropertyInputSourceIsEnabled: @YES,
            };
            CFArrayRef list = TISCreateInputSourceList((CFDictionaryRef)filter, false);
            if (!list) {
                return;
            }
            CFIndex total = CFArrayGetCount(list);
            if (total <= 0) {
                CFRelease(list);
                return;
            }

            CGInputSourceEntry *entries = (CGInputSourceEntry *)calloc((size_t)total, sizeof(CGInputSourceEntry));
            if (!entries) {
                CFRelease(list);
                return;
            }

            NSMutableSet<NSString *> *seen = [NSMutableSet setWithCapacity:(NSUInteger)total];
            size_t idx = 0;
            for (CFIndex i = 0; i < total; i++) {
                TISInputSourceRef src = (TISInputSourceRef)CFArrayGetValueAtIndex(list, i);
                if (!src) continue;

                CFStringRef srcType = (CFStringRef)TISGetInputSourceProperty(src, kTISPropertyInputSourceType);
                if (!im_is_selectable_keyboard_type(srcType)) {
                    continue;
                }

                NSString *srcID = (NSString *)TISGetInputSourceProperty(src, kTISPropertyInputSourceID);
                if (!srcID || [srcID length] == 0 || [seen containsObject:srcID]) {
                    continue;
                }
                [seen addObject:srcID];

                NSString *locName = (NSString *)TISGetInputSourceProperty(src, kTISPropertyLocalizedName);
                if (!locName || [locName length] == 0) {
                    locName = srcID;
                }

                CFBooleanRef asciiRef = (CFBooleanRef)TISGetInputSourceProperty(src, kTISPropertyInputSourceIsASCIICapable);
                BOOL isASCII = (asciiRef != NULL && CFGetTypeID(asciiRef) == CFBooleanGetTypeID() && CFBooleanGetValue(asciiRef));

                entries[idx].source_id = im_dup_nsstring(srcID);
                entries[idx].name = im_dup_nsstring(locName);
                entries[idx].is_ascii = isASCII ? 1 : 0;
                idx++;
            }
            CFRelease(list);

            if (idx == 0) {
                free(entries);
                return;
            }
            out.items = entries;
            out.count = idx;
        }
    });
    return out;
}

void cg_free_input_sources(CGInputSourceList list) {
    if (!list.items) return;
    for (size_t i = 0; i < list.count; i++) {
        free(list.items[i].source_id);
        free(list.items[i].name);
    }
    free(list.items);
}

char *cg_current_input_source(void) {
    __block char *out = NULL;
    im_run_on_main_sync(^{
        @autoreleasepool {
            TISInputSourceRef cur = TISCopyCurrentKeyboardInputSource();
            if (cur) {
                NSString *curID = (NSString *)TISGetInputSourceProperty(cur, kTISPropertyInputSourceID);
                out = im_dup_nsstring(curID);
                CFRelease(cur);
            } else {
                out = strdup("");
            }
        }
    });
    return out ? out : strdup("");
}

static uint64_t gInputSourceSelectSeq = 0;

static BOOL im_select_source_once(NSString *targetID) {
    if (!targetID || [targetID length] == 0) return NO;

    TISInputSourceRef cur = TISCopyCurrentKeyboardInputSource();
    if (cur) {
        NSString *curID = (NSString *)TISGetInputSourceProperty(cur, kTISPropertyInputSourceID);
        BOOL already = (curID && [curID isEqualToString:targetID]);
        CFRelease(cur);
        if (already) {
            return YES;
        }
    }

    NSDictionary *filter = @{
        (NSString *)kTISPropertyInputSourceID: targetID,
        (NSString *)kTISPropertyInputSourceIsEnabled: @YES,
    };
    CFArrayRef list = TISCreateInputSourceList((CFDictionaryRef)filter, false);
    if (!list) {
        return NO;
    }
    BOOL ok = NO;
    if (CFArrayGetCount(list) > 0) {
        TISInputSourceRef target = (TISInputSourceRef)CFArrayGetValueAtIndex(list, 0);
        if (target) {
            OSStatus st = TISSelectInputSource(target);
            ok = (st == noErr);
        }
    }
    CFRelease(list);
    return ok;
}

int cg_select_input_source(const char *source_id) {
    if (!source_id || strlen(source_id) == 0) return 0;
    __block int ok = 0;
    im_run_on_main_sync(^{
        @autoreleasepool {
            NSString *targetID = [NSString stringWithUTF8String:source_id];
            if (!targetID || [targetID length] == 0) {
                return;
            }
            uint64_t seq = ++gInputSourceSelectSeq;
            ok = im_select_source_once(targetID) ? 1 : 0;
            if (ok && NSApp != nil && [NSApp isRunning]) {
                NSString *copiedID = [[targetID copy] autorelease];
                dispatch_async(dispatch_get_main_queue(), ^{
                    @autoreleasepool {
                        if (seq == gInputSourceSelectSeq) {
                            (void)im_select_source_once(copiedID);
                        }
                    }
                });
            }
        }
    });
    return ok;
}
