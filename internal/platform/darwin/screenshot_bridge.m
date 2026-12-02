//go:build darwin

#import "bridge.h"
#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <CoreImage/CoreImage.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <math.h>

static void sc_run_on_main_sync(dispatch_block_t block) {
    if ([NSThread isMainThread] || NSApp == nil || ![NSApp isRunning]) {
        block();
    } else {
        dispatch_sync(dispatch_get_main_queue(), block);
    }
}

static char *sc_dup_nsstring(NSString *s) {
    if (!s) return strdup("");
    const char *utf8 = [s UTF8String];
    return strdup(utf8 ? utf8 : "");
}

int cg_is_screen_capture_trusted(void) {
    @autoreleasepool {
        return CGPreflightScreenCaptureAccess() ? 1 : 0;
    }
}

int cg_request_screen_capture_permission(void) {
    @autoreleasepool {
        if (CGPreflightScreenCaptureAccess()) {
            return 1;
        }
        Boolean ok = CGRequestScreenCaptureAccess();
        if (!ok) {
            NSString *bundlePath = [[NSBundle mainBundle] bundlePath];
            if (bundlePath && [bundlePath hasSuffix:@".app"]) {
                usleep(120 * 1000);
            }
        }
        return ok ? 1 : 0;
    }
}

void cg_open_screen_capture_settings(void) {
    @autoreleasepool {
        NSURL *url = [NSURL URLWithString:@"x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"];
        if (url) {
            [[NSWorkspace sharedWorkspace] openURL:url];
        }
    }
}

@interface CGSingleFrameStreamOutput : NSObject <SCStreamOutput> {
    dispatch_semaphore_t _sem;
    CGImageRef _image;
    BOOL _done;
}
- (instancetype)initWithSemaphore:(dispatch_semaphore_t)sem;
- (CGImageRef)takeImageRef;
@end

@implementation CGSingleFrameStreamOutput

- (instancetype)initWithSemaphore:(dispatch_semaphore_t)sem {
    self = [super init];
    if (self) {
        _sem = sem;
#if OS_OBJECT_USE_OBJC
        [_sem retain];
#else
        dispatch_retain(_sem);
#endif
        _image = NULL;
        _done = NO;
    }
    return self;
}

- (void)dealloc {
    if (_image) {
        CGImageRelease(_image);
        _image = NULL;
    }
    if (_sem) {
#if OS_OBJECT_USE_OBJC
        [_sem release];
#else
        dispatch_release(_sem);
#endif
        _sem = nil;
    }
    [super dealloc];
}

- (CGImageRef)takeImageRef {
    @synchronized (self) {
        CGImageRef out = _image;
        _image = NULL;
        return out;
    }
}

- (void)stream:(SCStream *)stream didOutputSampleBuffer:(CMSampleBufferRef)sampleBuffer ofType:(SCStreamOutputType)type {
    if (type != SCStreamOutputTypeScreen || !sampleBuffer || !CMSampleBufferIsValid(sampleBuffer)) {
        return;
    }
    CFArrayRef attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, false);
    if (attachments && CFArrayGetCount(attachments) > 0) {
        CFDictionaryRef dict = (CFDictionaryRef)CFArrayGetValueAtIndex(attachments, 0);
        if (dict) {
            NSNumber *statusNum = (NSNumber *)CFDictionaryGetValue(dict, (__bridge const void *)SCStreamFrameInfoStatus);
            if (statusNum && [statusNum integerValue] != SCFrameStatusComplete) {
                return;
            }
        }
    }
    CVImageBufferRef pixelBuffer = CMSampleBufferGetImageBuffer(sampleBuffer);
    if (!pixelBuffer) {
        return;
    }

    @synchronized (self) {
        if (_done) {
            return;
        }
        CIImage *ciImg = [CIImage imageWithCVImageBuffer:pixelBuffer];
        if (!ciImg) {
            return;
        }
        CIContext *ciCtx = [CIContext contextWithOptions:nil];
        CGImageRef cgImg = [ciCtx createCGImage:ciImg fromRect:[ciImg extent]];
        if (!cgImg) {
            return;
        }
        _image = cgImg;
        _done = YES;
        dispatch_semaphore_signal(_sem);
    }
}

@end

static CGImageRef sc_capture_cgimage_with_filter(SCContentFilter *filter, SCStreamConfiguration *cfg, NSString **outErr) {
    if (!filter || !cfg) {
        if (outErr) *outErr = @"invalid capture filter or configuration";
        return NULL;
    }

    if (@available(macOS 14.0, *)) {
        __block CGImageRef captured = NULL;
        __block NSString *errStr = nil;
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        [SCScreenshotManager captureImageWithFilter:filter
                                      configuration:cfg
                                  completionHandler:^(CGImageRef _Nullable image, NSError * _Nullable error) {
            if (image != NULL) {
                captured = CGImageRetain(image);
            } else if (error != nil) {
                errStr = [[error localizedDescription] copy];
            }
            dispatch_semaphore_signal(sem);
        }];
        long timedOut = dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC));
#if !OS_OBJECT_USE_OBJC
        dispatch_release(sem);
#endif
        if (timedOut != 0) {
            if (captured) {
                CGImageRelease(captured);
                captured = NULL;
            }
            if (errStr) [errStr release];
            if (outErr) *outErr = @"screenshot capture timed out";
            return NULL;
        }
        if (!captured) {
            if (outErr) *outErr = errStr ? [errStr autorelease] : @"capture returned empty image";
            return NULL;
        }
        if (errStr) [errStr release];
        return captured;
    }

    // macOS 13.x fallback via single-frame SCStream
    dispatch_semaphore_t frameSem = dispatch_semaphore_create(0);
    CGSingleFrameStreamOutput *output = [[[CGSingleFrameStreamOutput alloc] initWithSemaphore:frameSem] autorelease];
    SCStream *stream = [[[SCStream alloc] initWithFilter:filter configuration:cfg delegate:nil] autorelease];
    dispatch_queue_t sampleQ = dispatch_queue_create("com.sunshow.clipgear.scstream", DISPATCH_QUEUE_SERIAL);
    NSError *addErr = nil;
    BOOL added = [stream addStreamOutput:output type:SCStreamOutputTypeScreen sampleHandlerQueue:sampleQ error:&addErr];
#if !OS_OBJECT_USE_OBJC
    dispatch_release(sampleQ);
#endif
    if (!added) {
#if !OS_OBJECT_USE_OBJC
        dispatch_release(frameSem);
#endif
        if (outErr) *outErr = addErr ? [addErr localizedDescription] : @"failed to attach SCStream output";
        return NULL;
    }

    dispatch_semaphore_t startSem = dispatch_semaphore_create(0);
    __block NSString *startErrStr = nil;
    [stream startCaptureWithCompletionHandler:^(NSError * _Nullable error) {
        if (error) {
            startErrStr = [[error localizedDescription] copy];
        }
        dispatch_semaphore_signal(startSem);
    }];
    long startTimedOut = dispatch_semaphore_wait(startSem, dispatch_time(DISPATCH_TIME_NOW, 3 * NSEC_PER_SEC));
#if !OS_OBJECT_USE_OBJC
    dispatch_release(startSem);
#endif
    if (startTimedOut != 0 || startErrStr != nil) {
#if !OS_OBJECT_USE_OBJC
        dispatch_release(frameSem);
#endif
        if (outErr) *outErr = startErrStr ? [startErrStr autorelease] : @"SCStream start timed out";
        return NULL;
    }

    dispatch_semaphore_wait(frameSem, dispatch_time(DISPATCH_TIME_NOW, 3 * NSEC_PER_SEC));
#if !OS_OBJECT_USE_OBJC
    dispatch_release(frameSem);
#endif

    dispatch_semaphore_t stopSem = dispatch_semaphore_create(0);
    [stream stopCaptureWithCompletionHandler:^(NSError * _Nullable error) {
        (void)error;
        dispatch_semaphore_signal(stopSem);
    }];
    dispatch_semaphore_wait(stopSem, dispatch_time(DISPATCH_TIME_NOW, 1 * NSEC_PER_SEC));
#if !OS_OBJECT_USE_OBJC
    dispatch_release(stopSem);
#endif

    CGImageRef resultImg = [output takeImageRef];
    if (!resultImg && outErr) {
        *outErr = @"SCStream did not produce a frame";
    }
    return resultImg;
}

static unsigned char *sc_cgimage_to_nrgba(CGImageRef img, int *out_w, int *out_h, size_t *out_len) {
    if (out_w) *out_w = 0;
    if (out_h) *out_h = 0;
    if (out_len) *out_len = 0;
    if (!img) return NULL;

    size_t w = CGImageGetWidth(img);
    size_t h = CGImageGetHeight(img);
    if (w == 0 || h == 0 || w > 32768 || h > 32768) {
        return NULL;
    }

    size_t stride = w * 4;
    size_t total = stride * h;
    unsigned char *buf = (unsigned char *)calloc(total, 1);
    if (!buf) return NULL;

    CGColorSpaceRef cs = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    if (!cs) {
        cs = CGColorSpaceCreateDeviceRGB();
    }
    CGContextRef ctx = CGBitmapContextCreate(
        buf,
        w,
        h,
        8,
        stride,
        cs,
        (CGBitmapInfo)kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big
    );
    if (cs) CGColorSpaceRelease(cs);
    if (!ctx) {
        free(buf);
        return NULL;
    }

    CGContextSetBlendMode(ctx, kCGBlendModeCopy);
    CGContextDrawImage(ctx, CGRectMake(0, 0, (CGFloat)w, (CGFloat)h), img);
    CGContextRelease(ctx);

    for (size_t i = 0; i < total; i += 4) {
        unsigned int a = buf[i + 3];
        if (a > 0 && a < 255) {
            unsigned int r = (buf[i] * 255 + a / 2) / a;
            unsigned int g = (buf[i + 1] * 255 + a / 2) / a;
            unsigned int b = (buf[i + 2] * 255 + a / 2) / a;
            buf[i]     = (unsigned char)(r > 255 ? 255 : r);
            buf[i + 1] = (unsigned char)(g > 255 ? 255 : g);
            buf[i + 2] = (unsigned char)(b > 255 ? 255 : b);
        }
    }

    if (out_w) *out_w = (int)w;
    if (out_h) *out_h = (int)h;
    if (out_len) *out_len = total;
    return buf;
}

static size_t sc_pick_screen_for_mouse(NSArray<NSScreen *> *screens, NSPoint pt) {
    size_t n = [screens count];
    for (size_t i = 0; i < n; i++) {
        if (NSPointInRect(pt, screens[i].frame)) {
            return i;
        }
    }
    for (size_t i = 0; i < n; i++) {
        NSRect sf = screens[i].frame;
        if (pt.x >= sf.origin.x && pt.x <= NSMaxX(sf) && pt.y >= sf.origin.y && pt.y <= NSMaxY(sf)) {
            return i;
        }
    }
    size_t bestIdx = 0;
    double bestDistSq = HUGE_VAL;
    for (size_t i = 0; i < n; i++) {
        NSRect sf = screens[i].frame;
        double dx = 0.0;
        if (pt.x < sf.origin.x) dx = sf.origin.x - pt.x;
        else if (pt.x > NSMaxX(sf)) dx = pt.x - NSMaxX(sf);
        double dy = 0.0;
        if (pt.y < sf.origin.y) dy = sf.origin.y - pt.y;
        else if (pt.y > NSMaxY(sf)) dy = pt.y - NSMaxY(sf);
        double d2 = dx * dx + dy * dy;
        if (d2 < bestDistSq) {
            bestDistSq = d2;
            bestIdx = i;
        }
    }
    return bestIdx;
}

static SCShareableContent *sc_fetch_shareable_content(BOOL onScreenOnly, NSString **outErr) {
    __block SCShareableContent *result = nil;
    __block NSString *errStr = nil;
    dispatch_semaphore_t sem = dispatch_semaphore_create(0);
    [SCShareableContent getShareableContentExcludingDesktopWindows:YES
                                               onScreenWindowsOnly:onScreenOnly
                                                 completionHandler:^(SCShareableContent * _Nullable content, NSError * _Nullable error) {
        if (content != nil) {
            result = [content retain];
        } else if (error != nil) {
            errStr = [[error localizedDescription] copy];
        }
        dispatch_semaphore_signal(sem);
    }];
    long timedOut = dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC));
#if !OS_OBJECT_USE_OBJC
    dispatch_release(sem);
#endif
    if (timedOut != 0) {
        if (result) {
            [result release];
            result = nil;
        }
        if (errStr) [errStr release];
        if (outErr) *outErr = @"enumerating shareable content timed out";
        return nil;
    }
    if (!result) {
        if (outErr) *outErr = errStr ? [errStr autorelease] : @"screen recording permission denied or unavailable";
        return nil;
    }
    if (errStr) [errStr release];
    return [result autorelease];
}

static CGCapturedDisplayResult sc_capture_active_display_off_main(void) {
    CGCapturedDisplayResult out;
    memset(&out, 0, sizeof(out));

    @autoreleasepool {
        if (!CGPreflightScreenCaptureAccess()) {
            out.err_msg = strdup("尚未授予 macOS 屏幕录制权限");
            return out;
        }

        __block CGDirectDisplayID targetDisplayID = 0;
        __block int logicalX = 0, logicalY = 0, logicalW = 0, logicalH = 0;
        __block double scaleFactor = 1.0;
        __block BOOL foundScreen = NO;
        uintptr_t settingsWinNum = cg_get_settings_window_number_if_open();

        sc_run_on_main_sync(^{
            @autoreleasepool {
                NSArray<NSScreen *> *screens = [NSScreen screens];
                if (!screens || [screens count] == 0) {
                    return;
                }
                NSPoint mouse = [NSEvent mouseLocation];
                size_t idx = sc_pick_screen_for_mouse(screens, mouse);
                NSScreen *target = screens[idx];
                CGFloat primaryH = screens[0].frame.size.height;
                NSRect sf = target.frame;

                NSNumber *num = [target.deviceDescription objectForKey:@"NSScreenNumber"];
                if (num) {
                    targetDisplayID = [num unsignedIntValue];
                }
                logicalX = (int)llround(sf.origin.x);
                logicalY = (int)llround(primaryH - (sf.origin.y + sf.size.height));
                logicalW = (int)llround(sf.size.width);
                logicalH = (int)llround(sf.size.height);
                scaleFactor = target.backingScaleFactor > 0.0 ? (double)target.backingScaleFactor : 1.0;
                foundScreen = (logicalW > 0 && logicalH > 0);
            }
        });

        if (!foundScreen) {
            out.err_msg = strdup("无法获取当前显示器信息");
            return out;
        }

        NSString *scErr = nil;
        SCShareableContent *content = sc_fetch_shareable_content(YES, &scErr);
        if (!content) {
            out.err_msg = sc_dup_nsstring(scErr ?: @"获取屏幕内容失败");
            return out;
        }

        SCDisplay *scDisplay = nil;
        for (SCDisplay *d in content.displays) {
            if (d.displayID == targetDisplayID) {
                scDisplay = d;
                break;
            }
        }
        if (!scDisplay && [content.displays count] > 0) {
            scDisplay = content.displays[0];
        }
        if (!scDisplay) {
            out.err_msg = strdup("未找到可捕获的显示器");
            return out;
        }

        pid_t selfPID = getpid();
        NSMutableArray<SCWindow *> *excluded = [NSMutableArray array];
        NSMutableDictionary<NSNumber *, SCWindow *> *scWinMap = [NSMutableDictionary dictionary];
        for (SCWindow *w in content.windows) {
            scWinMap[@(w.windowID)] = w;
            if (w.owningApplication && w.owningApplication.processID == selfPID) {
                if (settingsWinNum != 0 && (uintptr_t)w.windowID == settingsWinNum) {
                    continue;
                }
                [excluded addObject:w];
            }
        }

        SCContentFilter *filter = [[[SCContentFilter alloc] initWithDisplay:scDisplay excludingWindows:excluded] autorelease];
        SCStreamConfiguration *cfg = [[[SCStreamConfiguration alloc] init] autorelease];
        double effectiveScale = scaleFactor;
        if (@available(macOS 14.0, *)) {
            if (filter.pointPixelScale > 0.0f) {
                effectiveScale = (double)filter.pointPixelScale;
            }
        }
        cfg.width = (size_t)llround((double)logicalW * effectiveScale);
        cfg.height = (size_t)llround((double)logicalH * effectiveScale);
        cfg.showsCursor = NO;
        cfg.scalesToFit = NO;
        cfg.pixelFormat = kCVPixelFormatType_32BGRA;

        NSString *capErr = nil;
        CGImageRef cgImg = sc_capture_cgimage_with_filter(filter, cfg, &capErr);
        if (!cgImg) {
            out.err_msg = sc_dup_nsstring(capErr ?: @"抓取屏幕画面失败");
            return out;
        }

        int pixW = 0, pixH = 0;
        size_t nrgbaLen = 0;
        unsigned char *nrgbaBuf = sc_cgimage_to_nrgba(cgImg, &pixW, &pixH, &nrgbaLen);
        CGImageRelease(cgImg);
        if (!nrgbaBuf || pixW <= 0 || pixH <= 0) {
            if (nrgbaBuf) free(nrgbaBuf);
            out.err_msg = strdup("转换屏幕图像缓冲区失败");
            return out;
        }

        double sx = (double)pixW / (double)logicalW;
        double sy = (double)pixH / (double)logicalH;
        CGRect dispQuartzRect = CGRectMake((CGFloat)logicalX, (CGFloat)logicalY, (CGFloat)logicalW, (CGFloat)logicalH);

        CFArrayRef winList = CGWindowListCopyWindowInfo(
            kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements,
            kCGNullWindowID
        );
        if (winList) {
            CFIndex cnt = CFArrayGetCount(winList);
            if (cnt > 0) {
                CGScreenshotWinEntry *entries = (CGScreenshotWinEntry *)calloc((size_t)cnt, sizeof(CGScreenshotWinEntry));
                size_t outIdx = 0;
                if (entries) {
                    for (CFIndex i = 0; i < cnt; i++) {
                        CFDictionaryRef dict = (CFDictionaryRef)CFArrayGetValueAtIndex(winList, i);
                        if (!dict || CFGetTypeID(dict) != CFDictionaryGetTypeID()) continue;

                        CFNumberRef winIDRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowNumber);
                        uint32_t winID = 0;
                        if (!winIDRef || !CFNumberGetValue(winIDRef, kCFNumberSInt32Type, &winID) || winID == 0) {
                            continue;
                        }

                        CFNumberRef pidRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowOwnerPID);
                        int ownerPID = 0;
                        if (!pidRef || !CFNumberGetValue(pidRef, kCFNumberIntType, &ownerPID)) {
                            continue;
                        }
                        if (ownerPID == (int)selfPID && (settingsWinNum == 0 || (uintptr_t)winID != settingsWinNum)) {
                            continue;
                        }

                        CFNumberRef layerRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowLayer);
                        int layer = -1;
                        if (!layerRef || !CFNumberGetValue(layerRef, kCFNumberIntType, &layer) || layer < 0 || layer >= 20) {
                            continue;
                        }

                        CFNumberRef alphaRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowAlpha);
                        double alpha = 1.0;
                        if (alphaRef) {
                            CFNumberGetValue(alphaRef, kCFNumberDoubleType, &alpha);
                        }
                        if (alpha <= 0.05) {
                            continue;
                        }

                        CFDictionaryRef boundsDict = (CFDictionaryRef)CFDictionaryGetValue(dict, kCGWindowBounds);
                        CGRect bounds = CGRectZero;
                        if (!boundsDict || !CGRectMakeWithDictionaryRepresentation(boundsDict, &bounds)) {
                            continue;
                        }
                        if (bounds.size.width < 40.0 || bounds.size.height < 30.0) {
                            continue;
                        }

                        CGRect inter = CGRectIntersection(bounds, dispQuartzRect);
                        if (CGRectIsNull(inter) || CGRectIsEmpty(inter) || inter.size.width < 8.0 || inter.size.height < 8.0) {
                            continue;
                        }

                        SCWindow *scWin = scWinMap[@(winID)];
                        NSString *ownerName = (NSString *)CFDictionaryGetValue(dict, kCGWindowOwnerName);
                        if ((!ownerName || [ownerName length] == 0) && scWin && scWin.owningApplication) {
                            ownerName = scWin.owningApplication.applicationName;
                        }
                        NSString *winTitle = scWin ? scWin.title : @"";

                        entries[outIdx].window_id = (uint64_t)winID;
                        entries[outIdx].app_name = sc_dup_nsstring(ownerName ?: @"");
                        entries[outIdx].title = sc_dup_nsstring(winTitle ?: @"");
                        entries[outIdx].x = (int)llround((bounds.origin.x - (double)logicalX) * sx);
                        entries[outIdx].y = (int)llround((bounds.origin.y - (double)logicalY) * sy);
                        entries[outIdx].w = (int)llround(bounds.size.width * sx);
                        entries[outIdx].h = (int)llround(bounds.size.height * sy);
                        outIdx++;
                    }
                    if (outIdx > 0) {
                        out.windows = entries;
                        out.window_count = outIdx;
                    } else {
                        free(entries);
                    }
                }
            }
            CFRelease(winList);
        }

        out.ok = 1;
        out.logical_x = logicalX;
        out.logical_y = logicalY;
        out.logical_w = logicalW;
        out.logical_h = logicalH;
        out.scale_factor = effectiveScale;
        out.pixel_w = pixW;
        out.pixel_h = pixH;
        out.nrgba_bytes = nrgbaBuf;
        out.nrgba_len = nrgbaLen;
        return out;
    }
}

CGCapturedDisplayResult cg_capture_active_display(void) {
    if ([NSThread isMainThread]) {
        __block CGCapturedDisplayResult res;
        dispatch_sync(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
            res = sc_capture_active_display_off_main();
        });
        return res;
    }
    return sc_capture_active_display_off_main();
}

void cg_free_captured_display(CGCapturedDisplayResult res) {
    if (res.err_msg) free(res.err_msg);
    if (res.nrgba_bytes) free(res.nrgba_bytes);
    if (res.windows) {
        for (size_t i = 0; i < res.window_count; i++) {
            free(res.windows[i].app_name);
            free(res.windows[i].title);
        }
        free(res.windows);
    }
}

static CGCapturedWindowResult sc_capture_window_off_main(uint64_t window_id) {
    CGCapturedWindowResult out;
    memset(&out, 0, sizeof(out));
    out.window_id = window_id;

    @autoreleasepool {
        if (!CGPreflightScreenCaptureAccess()) {
            out.err_msg = strdup("尚未授予 macOS 屏幕录制权限");
            return out;
        }

        NSString *scErr = nil;
        SCShareableContent *content = sc_fetch_shareable_content(NO, &scErr);
        if (!content) {
            out.err_msg = sc_dup_nsstring(scErr ?: @"获取窗口列表失败");
            return out;
        }

        SCWindow *targetWin = nil;
        for (SCWindow *w in content.windows) {
            if ((uint64_t)w.windowID == window_id) {
                targetWin = w;
                break;
            }
        }
        if (!targetWin) {
            out.err_msg = strdup("目标窗口已关闭或不可捕获");
            return out;
        }

        SCContentFilter *filter = [[[SCContentFilter alloc] initWithDesktopIndependentWindow:targetWin] autorelease];
        double scale = 2.0;
        CGRect rectPts = targetWin.frame;
        if (@available(macOS 14.0, *)) {
            if (filter.pointPixelScale > 0.0f) {
                scale = (double)filter.pointPixelScale;
            }
            if (filter.contentRect.size.width > 1.0 && filter.contentRect.size.height > 1.0) {
                rectPts = filter.contentRect;
            }
        }

        size_t targetW = (size_t)llround(rectPts.size.width * scale);
        size_t targetH = (size_t)llround(rectPts.size.height * scale);
        if (targetW < 1) targetW = 1;
        if (targetH < 1) targetH = 1;

        SCStreamConfiguration *cfg = [[[SCStreamConfiguration alloc] init] autorelease];
        cfg.width = targetW;
        cfg.height = targetH;
        cfg.showsCursor = NO;
        cfg.scalesToFit = NO;
        cfg.pixelFormat = kCVPixelFormatType_32BGRA;
        cfg.backgroundColor = CGColorGetConstantColor(kCGColorClear);
        if (@available(macOS 14.0, *)) {
            cfg.ignoreShadowsSingleWindow = YES;
            cfg.shouldBeOpaque = NO;
        }

        NSString *capErr = nil;
        CGImageRef cgImg = sc_capture_cgimage_with_filter(filter, cfg, &capErr);
        if (!cgImg) {
            out.err_msg = sc_dup_nsstring(capErr ?: @"抓取独立窗口图层失败");
            return out;
        }

        int pixW = 0, pixH = 0;
        size_t nrgbaLen = 0;
        unsigned char *nrgbaBuf = sc_cgimage_to_nrgba(cgImg, &pixW, &pixH, &nrgbaLen);
        CGImageRelease(cgImg);
        if (!nrgbaBuf || pixW <= 0 || pixH <= 0) {
            if (nrgbaBuf) free(nrgbaBuf);
            out.err_msg = strdup("转换窗口图像缓冲区失败");
            return out;
        }

        out.ok = 1;
        out.scale_factor = scale;
        out.pixel_w = pixW;
        out.pixel_h = pixH;
        out.nrgba_bytes = nrgbaBuf;
        out.nrgba_len = nrgbaLen;
        return out;
    }
}

CGCapturedWindowResult cg_capture_window(uint64_t window_id) {
    if ([NSThread isMainThread]) {
        __block CGCapturedWindowResult res;
        dispatch_sync(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
            res = sc_capture_window_off_main(window_id);
        });
        return res;
    }
    return sc_capture_window_off_main(window_id);
}

void cg_free_captured_window(CGCapturedWindowResult res) {
    if (res.err_msg) free(res.err_msg);
    if (res.nrgba_bytes) free(res.nrgba_bytes);
}

static void sc_make_subview_webviews_transparent(NSView *root) {
    if (!root) return;
    NSColor *clear = [NSColor clearColor];
    SEL underBgSel = NSSelectorFromString(@"setUnderPageBackgroundColor:");
    for (NSView *sub in [root subviews]) {
        NSString *clsName = NSStringFromClass([sub class]);
        if (clsName && [clsName containsString:@"WKWebView"]) {
            @try {
                [sub setValue:@NO forKey:@"drawsBackground"];
            } @catch (NSException *_) {
            }
            if ([sub respondsToSelector:underBgSel]) {
                [sub performSelector:underBgSel withObject:clear];
            }
            [sub setFrame:root.bounds];
        }
        sc_make_subview_webviews_transparent(sub);
    }
}

void cg_configure_screenshot_window(uintptr_t ns_window_ptr, int logical_x, int logical_y, int logical_w, int logical_h) {
    if (ns_window_ptr == 0 || logical_w <= 0 || logical_h <= 0) return;
    sc_run_on_main_sync(^{
        @autoreleasepool {
            NSWindow *win = (NSWindow *)ns_window_ptr;
            NSArray<NSScreen *> *screens = [NSScreen screens];
            CGFloat primaryH = (screens && [screens count] > 0) ? screens[0].frame.size.height : (CGFloat)(logical_y + logical_h);
            NSRect cocoaRect = NSMakeRect(
                (CGFloat)logical_x,
                primaryH - ((CGFloat)logical_y + (CGFloat)logical_h),
                (CGFloat)logical_w,
                (CGFloat)logical_h
            );

            NSWindowStyleMask mask = [win styleMask];
            NSWindowStyleMask cleanMask = NSWindowStyleMaskBorderless | (mask & NSWindowStyleMaskNonactivatingPanel);
            if (mask != cleanMask) {
                [win setStyleMask:cleanMask];
            }
            [win setOpaque:NO];
            [win setBackgroundColor:[NSColor clearColor]];
            [win setHasShadow:NO];
            [win setMovableByWindowBackground:NO];
            [win setLevel:NSScreenSaverWindowLevel];
            [win setCollectionBehavior:
                NSWindowCollectionBehaviorCanJoinAllSpaces |
                NSWindowCollectionBehaviorFullScreenAuxiliary |
                NSWindowCollectionBehaviorTransient |
                NSWindowCollectionBehaviorIgnoresCycle];
            if ([win isKindOfClass:[NSPanel class]]) {
                NSPanel *panel = (NSPanel *)win;
                [panel setFloatingPanel:YES];
                [panel setHidesOnDeactivate:NO];
            }
            [win setFrame:cocoaRect display:YES animate:NO];
            if ([win contentView] != nil) {
                sc_make_subview_webviews_transparent([win contentView]);
            }
            [win orderFrontRegardless];
            [win makeKeyWindow];
        }
    });
}
