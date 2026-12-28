//go:build darwin

#import "bridge.h"
#import <Cocoa/Cocoa.h>
#import <QuartzCore/QuartzCore.h>
#import <ApplicationServices/ApplicationServices.h>
#import <ImageIO/ImageIO.h>
#import <ServiceManagement/ServiceManagement.h>
#import <Security/Security.h>
#import <objc/runtime.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <math.h>
#include <errno.h>
#include <fcntl.h>
#include <copyfile.h>
#include <sys/stat.h>

static NSRunningApplication *gPreviousExternalApp = nil;
static NSWindow *gSettingsWindow = nil;
static int gSettingsWindowOpen = 0;
static int gPasteTargetIsSettings = 0;
static int gTrayKeepAwakeActive = 0;
static NSString *gTrayKeepAwakeTooltip = nil;
static const char kClipGearRawTrayImageKey = 0;

static void run_on_main_sync(dispatch_block_t block) {
    if ([NSThread isMainThread] || NSApp == nil || ![NSApp isRunning]) {
        block();
    } else {
        dispatch_sync(dispatch_get_main_queue(), block);
    }
}

static char *dup_nsstring(NSString *s) {
    if (!s) return strdup("");
    const char *utf8 = [s UTF8String];
    return strdup(utf8 ? utf8 : "");
}

static BOOL is_external_container_nsstring(NSString *path) {
    if (!path || [path length] == 0) {
        return NO;
    }
    NSString *norm = [[path stringByReplacingOccurrencesOfString:@"\\" withString:@"/"] lowercaseString];
    NSArray<NSString *> *markers = @[@"/library/containers/", @"/library/group containers/"];
    for (NSString *marker in markers) {
        NSRange r = [norm rangeOfString:marker];
        if (r.location == NSNotFound) {
            continue;
        }
        NSString *rest = [norm substringFromIndex:(r.location + r.length)];
        NSRange slash = [rest rangeOfString:@"/"];
        NSString *containerID = (slash.location != NSNotFound) ? [rest substringToIndex:slash.location] : rest;
        containerID = [containerID stringByTrimmingCharactersInSet:[NSCharacterSet whitespaceCharacterSet]];
        if ([containerID length] == 0) {
            continue;
        }
        if ([containerID isEqualToString:@"com.sunshow.clipgear"] ||
            [containerID hasSuffix:@".com.sunshow.clipgear"]) {
            return NO;
        }
        return YES;
    }
    return NO;
}

// 在 NSPasteboard 授予的安全作用域有效期内，将外部沙盒容器文件（如微信 / QQ / Telegram 接收文件）即时克隆或流式暂存到
// ClipGear 自有目录，避免释放 NSURL 后因 macOS App Sandbox / App Data TCC 限制导致后续入库与外部粘贴报 EPERM。
static NSString *stage_pasteboard_file_url(
    NSURL *srcURL,
    NSString *resolvedPath,
    NSString *stagingDir,
    unsigned long long *remainingBudget
) {
    if (!stagingDir || [stagingDir length] == 0 || !remainingBudget) {
        return nil;
    }
    const char *srcCStr = srcURL ? [srcURL fileSystemRepresentation] : NULL;
    if (!srcCStr || srcCStr[0] == '\0') {
        srcCStr = resolvedPath ? [resolvedPath fileSystemRepresentation] : NULL;
    }
    if (!srcCStr || srcCStr[0] == '\0') {
        return nil;
    }

    int srcFD = open(srcCStr, O_RDONLY | O_CLOEXEC);
    if (srcFD < 0) {
        return nil;
    }
    struct stat st;
    if (fstat(srcFD, &st) != 0 || !S_ISREG(st.st_mode) || st.st_size < 0 ||
        (unsigned long long)st.st_size > *remainingBudget) {
        close(srcFD);
        return nil;
    }

    NSError *dirErr = nil;
    if (![[NSFileManager defaultManager] createDirectoryAtPath:stagingDir
                                   withIntermediateDirectories:YES
                                                    attributes:nil
                                                         error:&dirErr]) {
        close(srcFD);
        return nil;
    }

    NSString *dstName = [NSString stringWithFormat:@"stage_%@.tmp", [[NSUUID UUID] UUIDString]];
    NSString *dstPath = [stagingDir stringByAppendingPathComponent:dstName];
    const char *dstCStr = [dstPath fileSystemRepresentation];
    if (!dstCStr || dstCStr[0] == '\0') {
        close(srcFD);
        return nil;
    }

    BOOL copiedOK = NO;
    // 同卷 APFS 优先走 COPYFILE_CLONE 写时复制克隆（零物理块拷贝、亚毫秒完成），仅拷贝数据流不继承源容器受限 ACL/xattr
    if (copyfile(srcCStr, dstCStr, NULL, COPYFILE_DATA | COPYFILE_CLONE | COPYFILE_EXCL) == 0) {
        copiedOK = YES;
    } else {
        unlink(dstCStr);
        if (lseek(srcFD, 0, SEEK_SET) == 0) {
            int dstFD = open(dstCStr, O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, 0644);
            if (dstFD >= 0) {
                const size_t kBufSize = 128 * 1024;
                unsigned char *ioBuf = (unsigned char *)malloc(kBufSize);
                if (ioBuf != NULL) {
                    BOOL streamOK = YES;
                    for (;;) {
                        ssize_t nr = read(srcFD, ioBuf, kBufSize);
                        if (nr == 0) {
                            break;
                        }
                        if (nr < 0) {
                            if (errno == EINTR) continue;
                            streamOK = NO;
                            break;
                        }
                        size_t off = 0;
                        while (off < (size_t)nr) {
                            ssize_t nw = write(dstFD, ioBuf + off, (size_t)nr - off);
                            if (nw < 0) {
                                if (errno == EINTR) continue;
                                streamOK = NO;
                                break;
                            }
                            off += (size_t)nw;
                        }
                        if (!streamOK) break;
                    }
                    free(ioBuf);
                    copiedOK = streamOK;
                }
                close(dstFD);
                if (!copiedOK) {
                    unlink(dstCStr);
                }
            }
        }
    }
    close(srcFD);
    if (!copiedOK) {
        return nil;
    }

    chmod(dstCStr, 0644);
    struct timespec times[2] = { st.st_atimespec, st.st_mtimespec };
    utimensat(AT_FDCWD, dstCStr, times, 0);

    struct stat dstSt;
    if (stat(dstCStr, &dstSt) != 0 || !S_ISREG(dstSt.st_mode) || dstSt.st_size != st.st_size) {
        unlink(dstCStr);
        return nil;
    }
    *remainingBudget -= (unsigned long long)st.st_size;
    return dstPath;
}

long cg_pasteboard_change_count(void) {
    __block long cnt = 0;
    run_on_main_sync(^{
        @autoreleasepool {
            cnt = (long)[[NSPasteboard generalPasteboard] changeCount];
        }
    });
    return cnt;
}

CGPasteboardSnapshot cg_read_pasteboard(const char *self_marker_uti, const char *staging_dir) {
    __block CGPasteboardSnapshot out;
    memset(&out, 0, sizeof(CGPasteboardSnapshot));

    run_on_main_sync(^{
        @autoreleasepool {
            NSPasteboard *pb = [NSPasteboard generalPasteboard];
            out.change_count = (long)[pb changeCount];
            NSArray<NSPasteboardType> *types = [pb types];
            if (!types || [types count] == 0) {
                out.is_empty = 1;
                return;
            }

            NSString *selfMarker = self_marker_uti ? [NSString stringWithUTF8String:self_marker_uti] : @"";
            if (!selfMarker) {
                selfMarker = @"";
            }
            NSString *stagingDirStr = (staging_dir && staging_dir[0] != '\0')
                ? [NSString stringWithUTF8String:staging_dir]
                : nil;
            if (stagingDirStr && [stagingDirStr length] == 0) {
                stagingDirStr = nil;
            }

            NSSet<NSString *> *sensitiveSet = [NSSet setWithArray:@[
                @"org.nspasteboard.ConcealedType",
                @"org.nspasteboard.TransientType",
                @"org.nspasteboard.AutoGeneratedType",
                @"com.agilebits.onepassword"
            ]];

            for (NSString *t in types) {
                if ([selfMarker length] > 0 && [t isEqualToString:selfMarker]) {
                    out.is_self_write = 1;
                }
                if ([sensitiveSet containsObject:t]) {
                    out.is_sensitive = 1;
                }
            }

            NSDictionary *urlOpts = @{NSPasteboardURLReadingFileURLsOnlyKey: @YES};
            NSArray<NSURL *> *urls = [pb readObjectsForClasses:@[[NSURL class]] options:urlOpts];
            NSString *singleFilePath = nil;
            NSString *singleStagedPath = nil;
            if (urls && [urls count] > 0) {
                out.file_paths = (char **)calloc([urls count], sizeof(char *));
                out.staged_file_paths = (char **)calloc([urls count], sizeof(char *));
                unsigned long long remainingStageBudget = 512ULL * 1024ULL * 1024ULL;
                size_t idx = 0;
                for (NSURL *u in urls) {
                    BOOL scoped = NO;
                    if (!out.is_self_write && !out.is_sensitive) {
                        scoped = [u startAccessingSecurityScopedResource];
                    }
                    @try {
                        NSURL *filePathURL = [u isFileReferenceURL] ? [u filePathURL] : u;
                        NSString *resolvedPath = (filePathURL && [filePathURL isFileURL])
                            ? filePathURL.path
                            : ([u isFileURL] ? u.path : nil);
                        if (resolvedPath && [resolvedPath length] > 0) {
                            size_t curIdx = idx++;
                            out.file_paths[curIdx] = dup_nsstring(resolvedPath);
                            NSString *stagedPath = nil;
                            if (!out.is_self_write && !out.is_sensitive && stagingDirStr != nil) {
                                if (scoped || is_external_container_nsstring(resolvedPath)) {
                                    stagedPath = stage_pasteboard_file_url(u, resolvedPath, stagingDirStr, &remainingStageBudget);
                                }
                            }
                            out.staged_file_paths[curIdx] = dup_nsstring(stagedPath ? stagedPath : @"");
                            if (idx == 1) {
                                singleFilePath = resolvedPath;
                                singleStagedPath = stagedPath;
                            } else {
                                singleFilePath = nil;
                                singleStagedPath = nil;
                            }
                        }
                    } @finally {
                        if (scoped) {
                            [u stopAccessingSecurityScopedResource];
                        }
                    }
                }
                out.file_count = idx;
            }

            NSArray<NSString *> *wantedUTIs = @[
                @"public.utf8-plain-text",
                @"public.html",
                @"public.rtf",
                @"public.png",
                @"public.jpeg",
                @"com.compuserve.gif",
                @"org.webmproject.webp",
                @"com.microsoft.bmp",
                @"public.tiff"
            ];
            out.formats = (CGFormatEntry *)calloc([wantedUTIs count] + 1, sizeof(CGFormatEntry));
            size_t fIdx = 0;
            BOOL hasImageFormat = NO;
            for (NSString *uti in wantedUTIs) {
                NSData *data = [pb dataForType:uti];
                if (data && [data length] > 0) {
                    size_t n = (size_t)[data length];
                    unsigned char *buf = (unsigned char *)malloc(n);
                    if (buf) {
                        memcpy(buf, [data bytes], n);
                        out.formats[fIdx].uti = dup_nsstring(uti);
                        out.formats[fIdx].bytes = buf;
                        out.formats[fIdx].len = n;
                        fIdx++;
                        if ([uti isEqualToString:@"public.png"] ||
                            [uti isEqualToString:@"public.jpeg"] ||
                            [uti isEqualToString:@"com.compuserve.gif"] ||
                            [uti isEqualToString:@"org.webmproject.webp"] ||
                            [uti isEqualToString:@"com.microsoft.bmp"] ||
                            [uti isEqualToString:@"public.tiff"]) {
                            hasImageFormat = YES;
                        }
                    }
                }
            }

            // 兼容沙盒化 IM 客户端（如 QQ NT / 微信）仅向剪贴板写入容器内缓存图片 file:// URL 的场景：
            // 复用上方安全作用域内已暂存的可读副本提取图片字节，供分类层直接识别为 TypeImage。
            if (!hasImageFormat && out.file_count == 1 && singleFilePath != nil && singleStagedPath != nil) {
                NSString *lowerPath = [singleFilePath lowercaseString];
                BOOL isContainerImageCache =
                    is_external_container_nsstring(singleFilePath) &&
                    ([lowerPath containsString:@"/nt_data/pic/"] ||
                     [lowerPath containsString:@"/nt_data/emoji/"] ||
                     [lowerPath containsString:@"/nt_temp/"] ||
                     [lowerPath containsString:@"/temp/"] ||
                     [lowerPath containsString:@"/cache/"] ||
                     [lowerPath containsString:@"/caches/"] ||
                     [lowerPath containsString:@"/msg/attach/"]);
                NSString *inferredUTI = nil;
                if (isContainerImageCache) {
                    NSString *ext = [[lowerPath pathExtension] lowercaseString];
                    if ([ext isEqualToString:@"png"]) {
                        inferredUTI = @"public.png";
                    } else if ([ext isEqualToString:@"jpg"] || [ext isEqualToString:@"jpeg"]) {
                        inferredUTI = @"public.jpeg";
                    } else if ([ext isEqualToString:@"gif"]) {
                        inferredUTI = @"com.compuserve.gif";
                    } else if ([ext isEqualToString:@"webp"]) {
                        inferredUTI = @"org.webmproject.webp";
                    } else if ([ext isEqualToString:@"bmp"]) {
                        inferredUTI = @"com.microsoft.bmp";
                    } else if ([ext isEqualToString:@"tif"] || [ext isEqualToString:@"tiff"]) {
                        inferredUTI = @"public.tiff";
                    }
                }
                if (inferredUTI != nil) {
                    NSDictionary *attrs = [[NSFileManager defaultManager] attributesOfItemAtPath:singleStagedPath error:nil];
                    unsigned long long sz = attrs ? [attrs fileSize] : 0;
                    if (sz > 0 && sz <= (50ULL * 1024ULL * 1024ULL)) {
                        NSData *data = [NSData dataWithContentsOfFile:singleStagedPath options:0 error:nil];
                        if (data && [data length] > 0 && [data length] <= (50ULL * 1024ULL * 1024ULL)) {
                            size_t n = (size_t)[data length];
                            unsigned char *buf = (unsigned char *)malloc(n);
                            if (buf) {
                                memcpy(buf, [data bytes], n);
                                out.formats[fIdx].uti = dup_nsstring(inferredUTI);
                                out.formats[fIdx].bytes = buf;
                                out.formats[fIdx].len = n;
                                fIdx++;
                            }
                        }
                    }
                }
            }
            out.format_count = fIdx;
        }
    });
    return out;
}

void cg_free_snapshot(CGPasteboardSnapshot snap) {
    if (snap.formats) {
        for (size_t i = 0; i < snap.format_count; i++) {
            free(snap.formats[i].uti);
            free(snap.formats[i].bytes);
        }
        free(snap.formats);
    }
    if (snap.file_paths) {
        for (size_t i = 0; i < snap.file_count; i++) {
            free(snap.file_paths[i]);
        }
        free(snap.file_paths);
    }
    if (snap.staged_file_paths) {
        for (size_t i = 0; i < snap.file_count; i++) {
            free(snap.staged_file_paths[i]);
        }
        free(snap.staged_file_paths);
    }
}

long cg_write_pasteboard(
    const CGFormatEntry *formats,
    size_t format_count,
    const char **file_paths,
    size_t file_count,
    const char *self_marker_uti,
    long expected_count
) {
    __block long result = -1;
    run_on_main_sync(^{
        @autoreleasepool {
            NSPasteboard *pb = [NSPasteboard generalPasteboard];

            if (file_count > 0) {
                if (file_paths == NULL) {
                    return;
                }
                NSMutableArray<NSURL *> *urls = [NSMutableArray arrayWithCapacity:file_count];
                for (size_t i = 0; i < file_count; i++) {
                    const char *rawPath = file_paths[i];
                    NSString *p = rawPath ? [NSString stringWithUTF8String:rawPath] : nil;
                    if (p && [p length] > 0) {
                        NSURL *u = [NSURL fileURLWithPath:p];
                        if (u) [urls addObject:u];
                    }
                }
                if ([urls count] == 0) {
                    return;
                }
                if (expected_count >= 0 && [pb changeCount] != expected_count) {
                    result = -2;
                    return;
                }
                [pb prepareForNewContentsWithOptions:expected_count >= 0 ? NSPasteboardContentsCurrentHostOnly : 0];
                BOOL ok = [pb writeObjects:urls];
                if (ok && self_marker_uti && strlen(self_marker_uti) > 0) {
                    NSString *marker = [NSString stringWithUTF8String:self_marker_uti];
                    if (marker && [marker length] > 0) {
                        NSPasteboardItem *firstItem = [[pb pasteboardItems] firstObject];
                        if (firstItem) {
                            [firstItem setData:[NSData dataWithBytes:"1" length:1] forType:marker];
                        }
                    }
                }
                if (ok) result = [pb changeCount];
                return;
            }

            if (format_count == 0 || formats == NULL) {
                if (format_count == 0 && expected_count >= 0) {
                    result = [pb changeCount] == expected_count
                        ? [pb prepareForNewContentsWithOptions:NSPasteboardContentsCurrentHostOnly] : -2;
                }
                return;
            }

            NSPasteboardItem *item = [[[NSPasteboardItem alloc] init] autorelease];
            size_t added = 0;
            for (size_t i = 0; i < format_count; i++) {
                if (!formats[i].uti) continue;
                NSString *uti = [NSString stringWithUTF8String:formats[i].uti];
                if (!uti || [uti length] == 0) continue;
                NSData *data = (formats[i].bytes != NULL && formats[i].len > 0)
                    ? [NSData dataWithBytes:formats[i].bytes length:formats[i].len]
                    : [NSData data];
                if (data && [item setData:data forType:uti]) {
                    added++;
                }
            }
            if (added == 0) {
                return;
            }
            if (self_marker_uti && strlen(self_marker_uti) > 0) {
                NSString *marker = [NSString stringWithUTF8String:self_marker_uti];
                if (marker && [marker length] > 0) {
                    [item setData:[NSData dataWithBytes:"1" length:1] forType:marker];
                }
            }
            if (expected_count >= 0 && [pb changeCount] != expected_count) {
                result = -2;
                return;
            }
            [pb prepareForNewContentsWithOptions:expected_count >= 0 ? NSPasteboardContentsCurrentHostOnly : 0];
            if ([pb writeObjects:@[item]]) result = [pb changeCount];
        }
    });
    return result;
}

void cg_frontmost_app(char **out_bundle_id, char **out_name) {
    __block char *bid = NULL;
    __block char *nm = NULL;
    run_on_main_sync(^{
        @autoreleasepool {
            NSRunningApplication *app = [[NSWorkspace sharedWorkspace] frontmostApplication];
            bid = dup_nsstring(app ? app.bundleIdentifier : @"");
            nm = dup_nsstring(app ? app.localizedName : @"");
        }
    });
    *out_bundle_id = bid;
    *out_name = nm;
}

static BOOL is_regular_readable_file(NSString *path) {
    if (!path || [path length] == 0) return NO;
    BOOL isDir = NO;
    if (![[NSFileManager defaultManager] fileExistsAtPath:path isDirectory:&isDir] || isDir) {
        return NO;
    }
    return [[NSFileManager defaultManager] isReadableFileAtPath:path];
}

static NSString *scan_standard_dirs_for_bundle_id(NSString *bid) {
    if (!bid || [bid length] == 0) return nil;
    NSArray<NSString *> *dirs = @[
        @"/System/Library/CoreServices",
        @"/System/Applications",
        @"/System/Applications/Utilities",
        @"/System/Cryptexes/App/System/Applications",
        @"/Applications"
    ];
    NSFileManager *fm = [NSFileManager defaultManager];
    for (NSString *dir in dirs) {
        NSArray<NSString *> *entries = [fm contentsOfDirectoryAtPath:dir error:nil];
        if (!entries) continue;
        for (NSString *entry in entries) {
            if (![entry hasSuffix:@".app"]) continue;
            NSString *appPath = [dir stringByAppendingPathComponent:entry];
            NSString *plistPath = [appPath stringByAppendingPathComponent:@"Contents/Info.plist"];
            NSDictionary *plist = [NSDictionary dictionaryWithContentsOfFile:plistPath];
            if (!plist) continue;
            id foundID = plist[@"CFBundleIdentifier"];
            if ([foundID isKindOfClass:[NSString class]] &&
                [(NSString *)foundID caseInsensitiveCompare:bid] == NSOrderedSame) {
                return appPath;
            }
        }
    }
    return nil;
}

static NSString *resolve_icns_candidate(NSString *resDir, id rawName) {
    if (!resDir || ![rawName isKindOfClass:[NSString class]]) return nil;
    NSString *name = [(NSString *)rawName stringByTrimmingCharactersInSet:[NSCharacterSet whitespaceAndNewlineCharacterSet]];
    if ([name length] == 0) return nil;

    NSString *direct = [resDir stringByAppendingPathComponent:name];
    if (is_regular_readable_file(direct)) {
        return direct;
    }
    if (![[name lowercaseString] hasSuffix:@".icns"]) {
        NSString *withExt = [resDir stringByAppendingPathComponent:[name stringByAppendingString:@".icns"]];
        if (is_regular_readable_file(withExt)) {
            return withExt;
        }
    }
    return nil;
}

static NSString *find_bundle_icns_path(NSString *appPath) {
    if (!appPath || [appPath length] == 0) return nil;
    NSString *resDir = [appPath stringByAppendingPathComponent:@"Contents/Resources"];
    NSString *plistPath = [appPath stringByAppendingPathComponent:@"Contents/Info.plist"];
    NSDictionary *plist = [NSDictionary dictionaryWithContentsOfFile:plistPath];
    if (plist) {
        NSString *hit = resolve_icns_candidate(resDir, plist[@"CFBundleIconFile"]);
        if (hit) return hit;
        hit = resolve_icns_candidate(resDir, plist[@"CFBundleIconName"]);
        if (hit) return hit;
        id iconsDict = plist[@"CFBundleIcons"];
        if ([iconsDict isKindOfClass:[NSDictionary class]]) {
            id primary = ((NSDictionary *)iconsDict)[@"CFBundlePrimaryIcon"];
            if ([primary isKindOfClass:[NSDictionary class]]) {
                hit = resolve_icns_candidate(resDir, ((NSDictionary *)primary)[@"CFBundleIconFile"]);
                if (hit) return hit;
                hit = resolve_icns_candidate(resDir, ((NSDictionary *)primary)[@"CFBundleIconName"]);
                if (hit) return hit;
            }
        }
    }

    NSString *defaultIcns = [resDir stringByAppendingPathComponent:@"AppIcon.icns"];
    if (is_regular_readable_file(defaultIcns)) {
        return defaultIcns;
    }
    NSArray<NSString *> *entries = [[NSFileManager defaultManager] contentsOfDirectoryAtPath:resDir error:nil];
    if (entries) {
        for (NSString *entry in entries) {
            if ([[entry lowercaseString] hasSuffix:@".icns"]) {
                NSString *candidate = [resDir stringByAppendingPathComponent:entry];
                if (is_regular_readable_file(candidate)) {
                    return candidate;
                }
            }
        }
    }
    return nil;
}

static unsigned char *extract_icns_png_via_imageio(NSString *icnsPath, size_t *out_len) {
    if (!is_regular_readable_file(icnsPath)) return NULL;
    NSURL *url = [NSURL fileURLWithPath:icnsPath];
    if (!url) return NULL;

    CGImageSourceRef src = CGImageSourceCreateWithURL((CFURLRef)url, NULL);
    if (!src) return NULL;

    size_t count = CGImageSourceGetCount(src);
    if (count == 0) {
        CFRelease(src);
        return NULL;
    }

    const int targetPx = 128;
    size_t bestGeIdx = 0;
    int bestGeWidth = 0;
    BOOL hasGe = NO;
    size_t bestLtIdx = 0;
    int bestLtWidth = 0;
    BOOL hasLt = NO;

    for (size_t i = 0; i < count; i++) {
        CFDictionaryRef props = CGImageSourceCopyPropertiesAtIndex(src, i, NULL);
        int w = 0;
        if (props) {
            CFNumberRef wNum = (CFNumberRef)CFDictionaryGetValue(props, kCGImagePropertyPixelWidth);
            if (wNum && CFGetTypeID(wNum) == CFNumberGetTypeID()) {
                CFNumberGetValue(wNum, kCFNumberIntType, &w);
            }
            CFRelease(props);
        }
        if (w >= targetPx) {
            if (!hasGe || w < bestGeWidth) {
                hasGe = YES;
                bestGeWidth = w;
                bestGeIdx = i;
            }
        } else if (w > 0) {
            if (!hasLt || w > bestLtWidth) {
                hasLt = YES;
                bestLtWidth = w;
                bestLtIdx = i;
            }
        }
    }

    size_t chosenIdx = hasGe ? bestGeIdx : (hasLt ? bestLtIdx : 0);
    CGImageRef cgImg = CGImageSourceCreateImageAtIndex(src, chosenIdx, NULL);
    CFRelease(src);
    if (!cgImg) return NULL;

    const size_t px = 128;
    CGColorSpaceRef cs = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    if (!cs) {
        cs = CGColorSpaceCreateDeviceRGB();
    }
    CGContextRef ctx = cs ? CGBitmapContextCreate(
        NULL,
        px,
        px,
        8,
        px * 4,
        cs,
        (CGBitmapInfo)kCGImageAlphaPremultipliedLast
    ) : NULL;
    if (cs) {
        CGColorSpaceRelease(cs);
    }
    if (!ctx) {
        CGImageRelease(cgImg);
        return NULL;
    }

    CGContextSetInterpolationQuality(ctx, kCGInterpolationHigh);
    CGContextDrawImage(ctx, CGRectMake(0, 0, (CGFloat)px, (CGFloat)px), cgImg);
    CGImageRelease(cgImg);

    CGImageRef scaled = CGBitmapContextCreateImage(ctx);
    CGContextRelease(ctx);
    if (!scaled) return NULL;

    CFMutableDataRef pngData = CFDataCreateMutable(kCFAllocatorDefault, 0);
    if (!pngData) {
        CGImageRelease(scaled);
        return NULL;
    }
    CGImageDestinationRef dest = CGImageDestinationCreateWithData(pngData, CFSTR("public.png"), 1, NULL);
    BOOL finalized = NO;
    if (dest) {
        CGImageDestinationAddImage(dest, scaled, NULL);
        finalized = CGImageDestinationFinalize(dest);
        CFRelease(dest);
    }
    CGImageRelease(scaled);

    unsigned char *buf = NULL;
    CFIndex len = finalized ? CFDataGetLength(pngData) : 0;
    if (len > 0) {
        buf = (unsigned char *)malloc((size_t)len);
        if (buf) {
            memcpy(buf, CFDataGetBytePtr(pngData), (size_t)len);
            if (out_len) *out_len = (size_t)len;
        }
    }
    CFRelease(pngData);
    return buf;
}

unsigned char *cg_extract_app_icon_png(const char *bundle_id, size_t *out_len) {
    if (out_len) *out_len = 0;
    if (!bundle_id || strlen(bundle_id) == 0) return NULL;

    @autoreleasepool {
        NSString *bid = [NSString stringWithUTF8String:bundle_id];
        if (!bid || [bid length] == 0) return NULL;

        BOOL appLoopRunning = (NSApp != nil && [NSApp isRunning]);
        NSString *appPath = nil;
        if (appLoopRunning) {
            NSURL *appURL = [[NSWorkspace sharedWorkspace] URLForApplicationWithBundleIdentifier:bid];
            if (appURL && appURL.path) {
                appPath = appURL.path;
            }
        }
        if (!appPath || [appPath length] == 0) {
            appPath = scan_standard_dirs_for_bundle_id(bid);
        }
        if (!appPath || [appPath length] == 0) return NULL;

        // 优先使用进程内 ImageIO 直接解码 .icns：线程安全、零 XPC 开销，
        // 且彻底规避无头 / 无 Metal GPU 的 macOS 26 虚拟机中 IconServices 渲染死锁。
        NSString *icnsPath = find_bundle_icns_path(appPath);
        if (icnsPath) {
            unsigned char *directBuf = extract_icns_png_via_imageio(icnsPath, out_len);
            if (directBuf != NULL) {
                return directBuf;
            }
        }

        if (!appLoopRunning) {
            return NULL;
        }

        __block unsigned char *fallbackBuf = NULL;
        __block size_t fallbackLen = 0;
        run_on_main_sync(^{
            @autoreleasepool {
                NSImage *icon = [[NSWorkspace sharedWorkspace] iconForFile:appPath];
                if (!icon) return;

                int px = 128;
                NSBitmapImageRep *rep = [[[NSBitmapImageRep alloc]
                    initWithBitmapDataPlanes:NULL
                                  pixelsWide:px
                                  pixelsHigh:px
                               bitsPerSample:8
                             samplesPerPixel:4
                                    hasAlpha:YES
                                    isPlanar:NO
                              colorSpaceName:NSDeviceRGBColorSpace
                                 bytesPerRow:0
                                bitsPerPixel:0] autorelease];
                if (!rep) return;

                [NSGraphicsContext saveGraphicsState];
                [NSGraphicsContext setCurrentContext:[NSGraphicsContext graphicsContextWithBitmapImageRep:rep]];
                [icon drawInRect:NSMakeRect(0, 0, px, px) fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:1.0];
                [NSGraphicsContext restoreGraphicsState];

                NSData *png = [rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
                if (!png || [png length] == 0) return;

                size_t len = (size_t)[png length];
                unsigned char *buf = (unsigned char *)malloc(len);
                if (!buf) return;
                memcpy(buf, [png bytes], len);
                fallbackBuf = buf;
                fallbackLen = len;
            }
        });
        if (fallbackBuf != NULL && out_len) {
            *out_len = fallbackLen;
        }
        return fallbackBuf;
    }
}

void cg_set_accessory_policy(void) {
    run_on_main_sync(^{
        @autoreleasepool {
            if (NSApp != nil) {
                [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
            }
        }
    });
}

void cg_activate_app_foreground(void) {
    run_on_main_sync(^{
        @autoreleasepool {
            if (NSApp != nil) {
                [NSApp activateIgnoringOtherApps:YES];
            }
        }
    });
}

static NSStatusBarButton *find_status_bar_button_in_view(NSView *root) {
    if (!root) return nil;
    if ([root isKindOfClass:[NSStatusBarButton class]]) {
        return (NSStatusBarButton *)root;
    }
    for (NSView *sub in [root subviews]) {
        NSStatusBarButton *found = find_status_bar_button_in_view(sub);
        if (found != nil) {
            return found;
        }
    }
    return nil;
}

static NSImage *make_keep_awake_amber_image(NSImage *baseImg) {
    if (!baseImg) return nil;
    NSSize sz = [baseImg size];
    if (sz.width <= 0 || sz.height <= 0) {
        sz = NSMakeSize(22.0, 22.0);
    }
    NSImage *srcImg = [[baseImg copy] autorelease];
    [srcImg setTemplate:NO];

    NSImage *amberImg = [NSImage imageWithSize:sz flipped:NO drawingHandler:^BOOL(NSRect dstRect) {
        NSAppearance *app = nil;
        if (@available(macOS 11.0, *)) {
            app = [NSAppearance currentDrawingAppearance];
        }
        NSAppearanceName match = app
            ? [app bestMatchFromAppearancesWithNames:@[NSAppearanceNameAqua, NSAppearanceNameDarkAqua]]
            : nil;
        BOOL isDark = [match isEqualToString:NSAppearanceNameDarkAqua];
        // 深色菜单栏采用明亮金琥珀色 (#FFAD1A)，浅色菜单栏采用高对比焦糖琥珀色 (#D97005)
        NSColor *tint = isDark
            ? [NSColor colorWithSRGBRed:1.00 green:0.68 blue:0.10 alpha:1.0]
            : [NSColor colorWithSRGBRed:0.85 green:0.44 blue:0.02 alpha:1.0];
        [srcImg drawInRect:dstRect fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:1.0];
        [tint set];
        NSRectFillUsingOperation(dstRect, NSCompositingOperationSourceAtop);
        return YES;
    }];
    [amberImg setTemplate:NO];
    objc_setAssociatedObject(amberImg, &kClipGearRawTrayImageKey, baseImg, OBJC_ASSOCIATION_RETAIN_NONATOMIC);
    return amberImg;
}

static void apply_tray_keep_awake_on_main(int retryLeft) {
    @autoreleasepool {
        Class sbWinClass = NSClassFromString(@"NSStatusBarWindow");
        if (sbWinClass == nil || NSApp == nil) {
            return;
        }
        NSArray<NSWindow *> *wins = [NSApp windows];
        NSUInteger found = 0;
        NSString *tip = gTrayKeepAwakeTooltip ?: @"ClipGear";
        for (NSWindow *w in wins) {
            if (![w isKindOfClass:sbWinClass]) {
                continue;
            }
            NSView *root = [[w contentView] superview] ?: [w contentView];
            NSStatusBarButton *btn = find_status_bar_button_in_view(root);
            if (!btn) {
                continue;
            }
            found++;
            [btn setToolTip:tip];
            if (@available(macOS 10.14, *)) {
                [btn setContentTintColor:nil];
            }
            if (gTrayKeepAwakeActive) {
                if (btn.image != nil && [btn.image isTemplate]) {
                    NSImage *amber = make_keep_awake_amber_image(btn.image);
                    if (amber != nil) {
                        btn.image = amber;
                        [btn setNeedsDisplay:YES];
                    }
                }
            } else {
                if (btn.image != nil && ![btn.image isTemplate]) {
                    id raw = objc_getAssociatedObject(btn.image, &kClipGearRawTrayImageKey);
                    if ([raw isKindOfClass:[NSImage class]]) {
                        NSImage *orig = (NSImage *)raw;
                        [orig setTemplate:YES];
                        btn.image = orig;
                    } else {
                        [btn.image setTemplate:YES];
                    }
                    [btn setNeedsDisplay:YES];
                }
            }
        }
        if (found == 0 && gTrayKeepAwakeActive && retryLeft > 0 && [NSApp isRunning]) {
            dispatch_after(
                dispatch_time(DISPATCH_TIME_NOW, (int64_t)(50 * NSEC_PER_MSEC)),
                dispatch_get_main_queue(),
                ^{
                    apply_tray_keep_awake_on_main(retryLeft - 1);
                }
            );
        }
    }
}

void cg_set_tray_keep_awake_state(int active, const char *tooltip) {
    NSString *copiedTip = nil;
    if (tooltip && strlen(tooltip) > 0) {
        copiedTip = [[NSString alloc] initWithUTF8String:tooltip];
    }
    if (!copiedTip) {
        copiedTip = [@"ClipGear" copy];
    }
    // 始终通过主队列异步排队：确保在 Wails systemTraySetIcon 的 dispatch_async 之后按 FIFO 顺序执行，
    // 不会因当前已在主线程（如点击菜单项回调）而提前包裹旧图标或被后续基础模板图标覆盖。
    dispatch_async(dispatch_get_main_queue(), ^{
        gTrayKeepAwakeActive = active ? 1 : 0;
        [gTrayKeepAwakeTooltip release];
        gTrayKeepAwakeTooltip = copiedTip;
        apply_tray_keep_awake_on_main(10);
    });
}

int cg_render_keep_awake_tray_image_sample(
    const unsigned char *png_bytes,
    size_t png_len,
    int dark_mode,
    int *out_is_template,
    int *out_r,
    int *out_g,
    int *out_b,
    int *out_a
) {
    if (!png_bytes || png_len == 0) {
        return 0;
    }
    __block int ok = 0;
    __block int isTmpl = 0;
    __block int sr = 0, sg = 0, sb = 0, sa = 0;
    run_on_main_sync(^{
        @autoreleasepool {
            NSData *data = [NSData dataWithBytes:png_bytes length:png_len];
            NSImage *base = [[[NSImage alloc] initWithData:data] autorelease];
            if (!base) {
                return;
            }
            [base setSize:NSMakeSize(22.0, 22.0)];
            [base setTemplate:YES];

            NSImage *amber = make_keep_awake_amber_image(base);
            if (!amber) {
                return;
            }
            isTmpl = [amber isTemplate] ? 1 : 0;

            int px = 44;
            NSBitmapImageRep *rep = [[[NSBitmapImageRep alloc]
                initWithBitmapDataPlanes:NULL
                              pixelsWide:px
                              pixelsHigh:px
                           bitsPerSample:8
                         samplesPerPixel:4
                                hasAlpha:YES
                                isPlanar:NO
                          colorSpaceName:NSCalibratedRGBColorSpace
                             bytesPerRow:0
                            bitsPerPixel:0] autorelease];
            if (!rep) {
                return;
            }

            NSAppearanceName appName = dark_mode ? NSAppearanceNameDarkAqua : NSAppearanceNameAqua;
            NSAppearance *appearance = [NSAppearance appearanceNamed:appName];
            [NSGraphicsContext saveGraphicsState];
            [NSGraphicsContext setCurrentContext:[NSGraphicsContext graphicsContextWithBitmapImageRep:rep]];
            BOOL drew = NO;
            if (appearance != nil) {
                if (@available(macOS 11.0, *)) {
                    [appearance performAsCurrentDrawingAppearance:^{
                        [amber drawInRect:NSMakeRect(0, 0, px, px)
                                 fromRect:NSZeroRect
                                operation:NSCompositingOperationSourceOver
                                 fraction:1.0];
                    }];
                    drew = YES;
                }
            }
            if (!drew) {
                [amber drawInRect:NSMakeRect(0, 0, px, px)
                         fromRect:NSZeroRect
                        operation:NSCompositingOperationSourceOver
                         fraction:1.0];
            }
            [NSGraphicsContext restoreGraphicsState];

            for (int y = 0; y < px && !ok; y++) {
                for (int x = 0; x < px; x++) {
                    NSColor *c = [[rep colorAtX:x y:y] colorUsingColorSpace:[NSColorSpace sRGBColorSpace]];
                    if (c && [c alphaComponent] > 0.9) {
                        sr = (int)llround([c redComponent] * 255.0);
                        sg = (int)llround([c greenComponent] * 255.0);
                        sb = (int)llround([c blueComponent] * 255.0);
                        sa = (int)llround([c alphaComponent] * 255.0);
                        ok = 1;
                        break;
                    }
                }
            }
        }
    });
    if (out_is_template) *out_is_template = isTmpl;
    if (out_r) *out_r = sr;
    if (out_g) *out_g = sg;
    if (out_b) *out_b = sb;
    if (out_a) *out_a = sa;
    return ok;
}

static NSView *find_first_wkwebview_in_view(NSView *root) {
    if (!root) return nil;
    for (NSView *sub in [root subviews]) {
        NSString *clsName = NSStringFromClass([sub class]);
        if (clsName && [clsName containsString:@"WKWebView"]) {
            return sub;
        }
        NSView *nested = find_first_wkwebview_in_view(sub);
        if (nested != nil) {
            return nested;
        }
    }
    return nil;
}

static void make_subview_webviews_transparent(NSView *root) {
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
        make_subview_webviews_transparent(sub);
    }
}

void cg_configure_floating_panel(uintptr_t ns_window_ptr) {
    if (ns_window_ptr == 0) return;
    run_on_main_sync(^{
        @autoreleasepool {
            NSWindow *win = (NSWindow *)ns_window_ptr;
            NSWindowStyleMask mask = [win styleMask];
            NSWindowStyleMask cleanMask = NSWindowStyleMaskBorderless | (mask & NSWindowStyleMaskNonactivatingPanel);
            if (mask != cleanMask) {
                [win setStyleMask:cleanMask];
            }
            [win setOpaque:NO];
            [win setBackgroundColor:[NSColor clearColor]];
            [win setHasShadow:YES];
            [win setMovableByWindowBackground:NO];
            [win setLevel:NSPopUpMenuWindowLevel];
            [win setCollectionBehavior:
                NSWindowCollectionBehaviorCanJoinAllSpaces |
                NSWindowCollectionBehaviorFullScreenAuxiliary |
                NSWindowCollectionBehaviorTransient];
            if ([win isKindOfClass:[NSPanel class]]) {
                NSPanel *panel = (NSPanel *)win;
                [panel setFloatingPanel:YES];
                [panel setHidesOnDeactivate:NO];
                [panel setBecomesKeyOnlyIfNeeded:NO];
            }

            // Wails v3 windowNew creates initial contentRect at (width-1, height-1);
            // normalize popup (420x760), phrases HUD (420x500), and scratchpad (460x520) without animation so 1px edges are never clipped.
            NSRect f = [win frame];
            if (fabs(f.size.width - 419.0) < 0.5 && fabs(f.size.height - 759.0) < 0.5) {
                NSRect exact = NSMakeRect(f.origin.x, f.origin.y - 1.0, 420.0, 760.0);
                [win setFrame:exact display:NO animate:NO];
            } else if (fabs(f.size.width - 419.0) < 0.5 && fabs(f.size.height - 499.0) < 0.5) {
                NSRect exact = NSMakeRect(f.origin.x, f.origin.y - 1.0, 420.0, 500.0);
                [win setFrame:exact display:NO animate:NO];
            } else if (fabs(f.size.width - 459.0) < 0.5 && fabs(f.size.height - 519.0) < 0.5) {
                NSRect exact = NSMakeRect(f.origin.x, f.origin.y - 1.0, 460.0, 520.0);
                [win setFrame:exact display:NO animate:NO];
            }

            NSView *cv = [win contentView];
            if (cv != nil) {
                [cv setWantsLayer:YES];
                if (cv.layer != nil) {
                    cv.layer.backgroundColor = [[NSColor clearColor] CGColor];
                    cv.layer.cornerRadius = 16.0;
                    cv.layer.masksToBounds = YES;
                    if (@available(macOS 10.15, *)) {
                        cv.layer.cornerCurve = kCACornerCurveContinuous;
                    }
                }
                make_subview_webviews_transparent(cv);
                NSView *wv = nil;
                if ([win respondsToSelector:@selector(webView)]) {
                    id candidate = [win performSelector:@selector(webView)];
                    if ([candidate isKindOfClass:[NSView class]]) {
                        wv = (NSView *)candidate;
                    }
                }
                if (wv == nil) {
                    wv = find_first_wkwebview_in_view(cv);
                }
                if (wv != nil) {
                    [win setInitialFirstResponder:wv];
                    if ([win firstResponder] == nil || [win firstResponder] == win) {
                        [win makeFirstResponder:wv];
                    }
                }
            }
        }
    });
}

static NSView *resolve_window_wkwebview(NSWindow *win) {
    if (!win) return nil;
    if ([win respondsToSelector:@selector(webView)]) {
        id candidate = [win performSelector:@selector(webView)];
        if ([candidate isKindOfClass:[NSView class]]) {
            return (NSView *)candidate;
        }
    }
    NSView *cv = [win contentView];
    return cv ? find_first_wkwebview_in_view(cv) : nil;
}

void cg_focus_floating_panel(uintptr_t ns_window_ptr) {
    if (ns_window_ptr == 0) return;
    run_on_main_sync(^{
        @autoreleasepool {
            NSWindow *win = (NSWindow *)ns_window_ptr;
            [win orderFrontRegardless];
            [win makeKeyAndOrderFront:nil];
            [win makeKeyWindow];
            NSView *wv = resolve_window_wkwebview(win);
            if (wv != nil) {
                [win setInitialFirstResponder:wv];
                if ([win firstResponder] != wv) {
                    [win makeFirstResponder:wv];
                }
            }
        }
    });
}

void cg_start_window_drag(uintptr_t ns_window_ptr) {
    if (ns_window_ptr == 0) return;
    dispatch_block_t block = ^{
        @autoreleasepool {
            if (([NSEvent pressedMouseButtons] & 1) == 0) {
                return;
            }
            NSWindow *win = (NSWindow *)ns_window_ptr;
            if (![win isVisible]) {
                return;
            }
            NSEvent *dragEvent = nil;
            id delegate = [win delegate];
            SEL leftEvSel = NSSelectorFromString(@"leftMouseEvent");
            if (delegate != nil && [delegate respondsToSelector:leftEvSel]) {
                id candidate = [delegate performSelector:leftEvSel];
                if ([candidate isKindOfClass:[NSEvent class]]) {
                    NSEvent *ev = (NSEvent *)candidate;
                    if ([ev window] == win) {
                        dragEvent = ev;
                    }
                }
            }
            if (dragEvent == nil) {
                NSEvent *cur = [NSApp currentEvent];
                if (cur != nil && [cur window] == win &&
                    (cur.type == NSEventTypeLeftMouseDown || cur.type == NSEventTypeLeftMouseDragged)) {
                    dragEvent = cur;
                }
            }
            if (dragEvent == nil) {
                NSPoint locInWin = [win mouseLocationOutsideOfEventStream];
                dragEvent = [NSEvent mouseEventWithType:NSEventTypeLeftMouseDown
                                               location:locInWin
                                          modifierFlags:[NSEvent modifierFlags]
                                              timestamp:[[NSProcessInfo processInfo] systemUptime]
                                           windowNumber:[win windowNumber]
                                                context:nil
                                            eventNumber:0
                                             clickCount:1
                                               pressure:1.0f];
            }
            if (dragEvent != nil) {
                [win performWindowDragWithEvent:dragEvent];
            }
        }
    };
    if ([NSThread isMainThread]) {
        block();
    } else {
        dispatch_async(dispatch_get_main_queue(), block);
    }
}

int cg_is_window_visible(uintptr_t ns_window_ptr) {
    if (ns_window_ptr == 0) return 0;
    __block int vis = 0;
    run_on_main_sync(^{
        @autoreleasepool {
            NSWindow *win = (NSWindow *)ns_window_ptr;
            vis = [win isVisible] ? 1 : 0;
        }
    });
    return vis;
}

uintptr_t cg_get_settings_window_number_if_open(void) {
    __block uintptr_t winNum = 0;
    run_on_main_sync(^{
        @autoreleasepool {
            if (gSettingsWindowOpen && gSettingsWindow != nil && [gSettingsWindow isVisible] && ![gSettingsWindow isMiniaturized]) {
                NSInteger num = [gSettingsWindow windowNumber];
                if (num > 0) {
                    winNum = (uintptr_t)num;
                }
            }
        }
    });
    return winNum;
}

int cg_is_settings_window_key(void) {
    __block int isKey = 0;
    run_on_main_sync(^{
        @autoreleasepool {
            if (gSettingsWindowOpen && gSettingsWindow != nil && [gSettingsWindow isVisible] && ![gSettingsWindow isMiniaturized] && [gSettingsWindow isKeyWindow]) {
                isKey = 1;
            }
        }
    });
    return isKey;
}

int cg_get_settings_window_quartz_rect(int *out_x, int *out_y, int *out_w, int *out_h) {
    __block int ok = 0;
    __block int rx = 0, ry = 0, rw = 0, rh = 0;
    run_on_main_sync(^{
        @autoreleasepool {
            NSArray<NSScreen *> *screens = [NSScreen screens];
            if (!screens || [screens count] == 0 || !gSettingsWindowOpen || gSettingsWindow == nil || ![gSettingsWindow isVisible]) {
                return;
            }
            CGFloat primaryH = screens[0].frame.size.height;
            NSRect f = [gSettingsWindow frame];
            rx = (int)llround(f.origin.x);
            ry = (int)llround(primaryH - (f.origin.y + f.size.height));
            rw = (int)llround(f.size.width);
            rh = (int)llround(f.size.height);
            ok = 1;
        }
    });
    if (ok) {
        if (out_x) *out_x = rx;
        if (out_y) *out_y = ry;
        if (out_w) *out_w = rw;
        if (out_h) *out_h = rh;
    }
    return ok;
}

int cg_set_settings_window_quartz_rect(int x, int y, int w, int h, int *out_actual_w, int *out_actual_h) {
    __block int ok = 0;
    __block int aw = w, ah = h;
    run_on_main_sync(^{
        @autoreleasepool {
            NSArray<NSScreen *> *screens = [NSScreen screens];
            if (!screens || [screens count] == 0 || !gSettingsWindowOpen || gSettingsWindow == nil || ![gSettingsWindow isVisible]) {
                return;
            }
            if ([gSettingsWindow isMiniaturized]) {
                [gSettingsWindow deminiaturize:nil];
            }
            CGFloat primaryH = screens[0].frame.size.height;
            NSRect target = NSMakeRect((CGFloat)x, primaryH - (CGFloat)(y + h), (CGFloat)w, (CGFloat)h);
            [gSettingsWindow setFrame:target display:YES animate:NO];
            NSRect after = [gSettingsWindow frame];
            aw = (int)llround(after.size.width);
            ah = (int)llround(after.size.height);
            ok = 1;
        }
    });
    if (out_actual_w) *out_actual_w = aw;
    if (out_actual_h) *out_actual_h = ah;
    return ok;
}

int cg_is_settings_window_miniaturized(void) {
    __block int mini = 0;
    run_on_main_sync(^{
        @autoreleasepool {
            if (gSettingsWindowOpen && gSettingsWindow != nil && [gSettingsWindow isMiniaturized]) {
                mini = 1;
            }
        }
    });
    return mini;
}

void cg_set_settings_window_miniaturized(int miniaturize) {
    run_on_main_sync(^{
        @autoreleasepool {
            if (!gSettingsWindowOpen || gSettingsWindow == nil) {
                return;
            }
            if (miniaturize) {
                if ([gSettingsWindow isVisible] && ![gSettingsWindow isMiniaturized]) {
                    [gSettingsWindow miniaturize:nil];
                }
            } else {
                if ([gSettingsWindow isMiniaturized]) {
                    [gSettingsWindow deminiaturize:nil];
                }
            }
        }
    });
}

int cg_previous_external_app_pid(void) {
    int pid = 0;
    @synchronized ([NSWorkspace sharedWorkspace]) {
        if (gPreviousExternalApp != nil && ![gPreviousExternalApp isTerminated]) {
            pid = (int)gPreviousExternalApp.processIdentifier;
        }
    }
    return pid;
}

void cg_set_settings_window_open(uintptr_t ns_window_ptr, int is_open) {
    run_on_main_sync(^{
        @autoreleasepool {
            if (ns_window_ptr != 0) {
                gSettingsWindow = (NSWindow *)ns_window_ptr;
            }
            if (is_open) {
                gSettingsWindowOpen = 1;
                if (gSettingsWindow != nil) {
                    [gSettingsWindow setHidesOnDeactivate:NO];
                    [gSettingsWindow setCollectionBehavior:
                        NSWindowCollectionBehaviorMoveToActiveSpace |
                        NSWindowCollectionBehaviorFullScreenAuxiliary];
                }
                if (NSApp != nil) {
                    [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
                    [NSApp activateIgnoringOtherApps:YES];
                }
                if (gSettingsWindow != nil) {
                    if ([gSettingsWindow isMiniaturized]) {
                        [gSettingsWindow deminiaturize:nil];
                    }
                    [gSettingsWindow makeKeyAndOrderFront:nil];
                    [gSettingsWindow makeKeyWindow];
                }
                // ActivationPolicy 从 Accessory 切换至 Regular 后，下一主队列 tick 二次确保窗口置顶获得键盘焦点
                dispatch_async(dispatch_get_main_queue(), ^{
                    @autoreleasepool {
                        if (gSettingsWindowOpen && gSettingsWindow != nil && [gSettingsWindow isVisible]) {
                            if (NSApp != nil) {
                                [NSApp activateIgnoringOtherApps:YES];
                            }
                            [gSettingsWindow makeKeyAndOrderFront:nil];
                            [gSettingsWindow makeKeyWindow];
                        }
                    }
                });
            } else {
                gSettingsWindowOpen = 0;
                @synchronized ([NSWorkspace sharedWorkspace]) {
                    gPasteTargetIsSettings = 0;
                }
                if (NSApp != nil) {
                    [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
                }
            }
        }
    });
}

void cg_capture_previous_app(const char *self_bundle_id) {
    run_on_main_sync(^{
        @autoreleasepool {
            NSString *selfID = self_bundle_id ? [NSString stringWithUTF8String:self_bundle_id] : @"";
            if (!selfID) {
                selfID = @"";
            }
            NSRunningApplication *front = [[NSWorkspace sharedWorkspace] frontmostApplication];
            BOOL isSelfFront = NO;
            if (front != nil) {
                // 优先按 PID 识别自身进程（兼容裸二进制开发/单测模式 bundleIdentifier 为 nil 的情况）
                if (front.processIdentifier == getpid()) {
                    isSelfFront = YES;
                } else if ([selfID length] > 0 && front.bundleIdentifier && [front.bundleIdentifier isEqualToString:selfID]) {
                    isSelfFront = YES;
                }
            } else if (NSApp != nil && [NSApp isActive]) {
                isSelfFront = YES;
            }

            if (isSelfFront) {
                BOOL settingsVisible = (gSettingsWindowOpen && gSettingsWindow != nil && [gSettingsWindow isVisible] && ![gSettingsWindow isMiniaturized]);
                @synchronized ([NSWorkspace sharedWorkspace]) {
                    if (settingsVisible) {
                        gPasteTargetIsSettings = 1;
                    }
                }
                return;
            }

            if (!front) return;
            @synchronized ([NSWorkspace sharedWorkspace]) {
                gPasteTargetIsSettings = 0;
                if (gPreviousExternalApp != front) {
                    [gPreviousExternalApp release];
                    gPreviousExternalApp = [front retain];
                }
            }
        }
    });
}

static size_t select_screen_for_point(const CGScreenGeom *screens, size_t screen_count, NSPoint pt) {
    // 1. 标准半开区间匹配（优先处理内部点与共享边界归属）
    for (size_t i = 0; i < screen_count; i++) {
        NSRect sf = NSMakeRect(screens[i].frame_x, screens[i].frame_y, screens[i].frame_w, screens[i].frame_h);
        if (NSPointInRect(pt, sf)) {
            return i;
        }
    }
    // 2. 闭区间匹配（覆盖鼠标贴在屏幕最顶边 y == NSMaxY 或最右边 x == NSMaxX 的边界情况）
    for (size_t i = 0; i < screen_count; i++) {
        CGFloat minX = screens[i].frame_x;
        CGFloat maxX = screens[i].frame_x + screens[i].frame_w;
        CGFloat minY = screens[i].frame_y;
        CGFloat maxY = screens[i].frame_y + screens[i].frame_h;
        if (pt.x >= minX && pt.x <= maxX && pt.y >= minY && pt.y <= maxY) {
            return i;
        }
    }
    // 3. 最近屏幕欧氏距离兜底
    size_t bestIdx = 0;
    double bestDistSq = HUGE_VAL;
    for (size_t i = 0; i < screen_count; i++) {
        CGFloat minX = screens[i].frame_x;
        CGFloat maxX = screens[i].frame_x + screens[i].frame_w;
        CGFloat minY = screens[i].frame_y;
        CGFloat maxY = screens[i].frame_y + screens[i].frame_h;
        double dx = 0.0;
        if (pt.x < minX) dx = minX - pt.x;
        else if (pt.x > maxX) dx = pt.x - maxX;
        double dy = 0.0;
        if (pt.y < minY) dy = minY - pt.y;
        else if (pt.y > maxY) dy = pt.y - maxY;
        double d2 = dx * dx + dy * dy;
        if (d2 < bestDistSq) {
            bestDistSq = d2;
            bestIdx = i;
        }
    }
    return bestIdx;
}

static size_t select_screen_for_rect(const CGScreenGeom *screens, size_t screen_count, NSRect rect) {
    size_t bestIdx = 0;
    CGFloat bestArea = 0.0;
    for (size_t i = 0; i < screen_count; i++) {
        NSRect sf = NSMakeRect(screens[i].frame_x, screens[i].frame_y, screens[i].frame_w, screens[i].frame_h);
        NSRect inter = NSIntersectionRect(rect, sf);
        if (!NSIsEmptyRect(inter)) {
            CGFloat area = inter.size.width * inter.size.height;
            if (area > bestArea) {
                bestArea = area;
                bestIdx = i;
            }
        }
    }
    if (bestArea > 0.0) {
        return bestIdx;
    }
    return select_screen_for_point(screens, screen_count, NSMakePoint(NSMidX(rect), NSMidY(rect)));
}

void cg_solve_popup_origin(
    const CGScreenGeom *screens,
    size_t screen_count,
    const CGStatusWinGeom *status_wins,
    size_t status_win_count,
    CGPopupLayoutQuery q,
    int *out_x,
    int *out_y
) {
    if (!screens || screen_count == 0) {
        if (out_x) *out_x = 100;
        if (out_y) *out_y = 60;
        return;
    }

    CGFloat primaryH = screens[0].frame_h;
    NSPoint mouse = NSMakePoint(q.mouse_x, q.mouse_y);

    BOOL useMouseScreen = (q.is_tray_origin && q.from_tray_click) || (!q.is_tray_origin && q.mode == 1);
    size_t targetIdx = 0;
    if (!useMouseScreen && q.has_focused_win && q.focused_win_w > 0 && q.focused_win_h > 0) {
        NSRect winRect = NSMakeRect(q.focused_win_x, q.focused_win_y, q.focused_win_w, q.focused_win_h);
        targetIdx = select_screen_for_rect(screens, screen_count, winRect);
    } else {
        targetIdx = select_screen_for_point(screens, screen_count, mouse);
    }

    NSRect tf = NSMakeRect(screens[targetIdx].frame_x, screens[targetIdx].frame_y, screens[targetIdx].frame_w, screens[targetIdx].frame_h);
    NSRect vf = NSMakeRect(screens[targetIdx].vis_x, screens[targetIdx].vis_y, screens[targetIdx].vis_w, screens[targetIdx].vis_h);
    CGFloat minX = vf.origin.x + 8;
    CGFloat maxX = vf.origin.x + vf.size.width - q.win_w - 8;
    CGFloat topScreenY = primaryH - (vf.origin.y + vf.size.height) + 8;
    CGFloat maxScreenY = primaryH - vf.origin.y - q.win_h - 8;

    CGFloat x = 0;
    CGFloat y = 0;
    if (q.is_tray_origin && q.from_tray_click) {
        NSRect statusRect = NSZeroRect;
        BOOL hasVisibleStatusWinOnTarget = NO;
        for (size_t i = 0; i < status_win_count; i++) {
            NSRect wf = NSMakeRect(status_wins[i].x, status_wins[i].y, status_wins[i].w, status_wins[i].h);
            BOOL isVis = status_wins[i].is_visible != 0;
            CGFloat centerX = wf.origin.x + (wf.size.width / 2.0);
            BOOL onTargetX = centerX >= tf.origin.x && centerX <= (tf.origin.x + tf.size.width);
            // macOS 状态栏图标位于屏幕上方右侧区域，排除冷启动未布局的 (0,0) 或被 Bartender 等折叠隐藏到屏幕外的无效坐标
            BOOL inStatusAreaX = wf.size.width > 0 && wf.origin.x >= (tf.origin.x + tf.size.width * 0.25);
            BOOL inMenuBarY = wf.origin.y >= (vf.origin.y + vf.size.height - 8) &&
                              wf.origin.y <= (tf.origin.y + tf.size.height + 8);
            BOOL nearClickX = fabs(centerX - mouse.x) <= 120.0;
            if (isVis && onTargetX && inStatusAreaX && inMenuBarY && nearClickX) {
                statusRect = wf;
                hasVisibleStatusWinOnTarget = YES;
                break;
            }
        }
        if (hasVisibleStatusWinOnTarget) {
            x = statusRect.origin.x + (statusRect.size.width - q.win_w) / 2.0;
        } else {
            // 在副屏点击菜单栏镜像状态图标（NSStatusBarReplicant）或通过菜单栏工具展开栏点击时，以点击处水平居中
            x = mouse.x - (q.win_w / 2.0);
        }
        y = topScreenY;
    } else if (q.is_tray_origin || q.mode == 0) {
        // 快捷键或菜单唤起「菜单栏下方」模式：固定出现在当前窗体所在显示器的右上角
        x = maxX;
        y = topScreenY;
    } else if (q.mode == 1) {
        x = mouse.x + 12;
        y = (primaryH - mouse.y) + 12;
    } else {
        x = vf.origin.x + (vf.size.width - q.win_w) / 2.0;
        y = topScreenY + (vf.size.height - q.win_h) / 2.5;
    }

    // 先夹紧右下界，再夹紧左上界（确保小屏幕下窗口顶部绝不越过菜单栏）
    if (x > maxX) x = maxX;
    if (x < minX) x = minX;
    if (y > maxScreenY) y = maxScreenY;
    if (y < topScreenY) y = topScreenY;

    if (out_x) *out_x = (int)x;
    if (out_y) *out_y = (int)y;
}

static BOOL query_ax_focused_window_quartz_rect(pid_t pid, CGRect *out_rect, BOOL *out_is_desktop) {
    if (out_is_desktop) *out_is_desktop = NO;
    if (pid <= 0 || !out_rect || !AXIsProcessTrusted()) {
        return NO;
    }
    AXUIElementRef appRef = AXUIElementCreateApplication(pid);
    if (!appRef) {
        return NO;
    }
    AXUIElementSetMessagingTimeout(appRef, 0.05f);

    CFTypeRef winRef = NULL;
    AXError err = AXUIElementCopyAttributeValue(appRef, kAXFocusedWindowAttribute, &winRef);
    if (err != kAXErrorSuccess || !winRef) {
        if (winRef) {
            CFRelease(winRef);
            winRef = NULL;
        }
        err = AXUIElementCopyAttributeValue(appRef, kAXMainWindowAttribute, &winRef);
    }
    if (err != kAXErrorSuccess || !winRef || CFGetTypeID(winRef) != AXUIElementGetTypeID()) {
        if (winRef) CFRelease(winRef);
        CFRelease(appRef);
        return NO;
    }

    CFTypeRef subroleVal = NULL;
    if (AXUIElementCopyAttributeValue((AXUIElementRef)winRef, kAXSubroleAttribute, &subroleVal) == kAXErrorSuccess && subroleVal) {
        if (CFGetTypeID(subroleVal) == CFStringGetTypeID() &&
            [(NSString *)subroleVal isEqualToString:@"AXDesktop"]) {
            if (out_is_desktop) *out_is_desktop = YES;
            CFRelease(subroleVal);
            CFRelease(winRef);
            CFRelease(appRef);
            return NO;
        }
        CFRelease(subroleVal);
    }

    CFTypeRef minVal = NULL;
    if (AXUIElementCopyAttributeValue((AXUIElementRef)winRef, kAXMinimizedAttribute, &minVal) == kAXErrorSuccess && minVal) {
        Boolean isMin = (CFGetTypeID(minVal) == CFBooleanGetTypeID()) && CFBooleanGetValue((CFBooleanRef)minVal);
        CFRelease(minVal);
        if (isMin) {
            CFRelease(winRef);
            CFRelease(appRef);
            return NO;
        }
    }

    CFTypeRef posVal = NULL;
    CFTypeRef sizeVal = NULL;
    CGPoint pt = CGPointZero;
    CGSize sz = CGSizeZero;
    BOOL gotPos = (AXUIElementCopyAttributeValue((AXUIElementRef)winRef, kAXPositionAttribute, &posVal) == kAXErrorSuccess &&
                   posVal != NULL && CFGetTypeID(posVal) == AXValueGetTypeID() &&
                   AXValueGetValue((AXValueRef)posVal, kAXValueCGPointType, &pt));
    BOOL gotSize = (AXUIElementCopyAttributeValue((AXUIElementRef)winRef, kAXSizeAttribute, &sizeVal) == kAXErrorSuccess &&
                    sizeVal != NULL && CFGetTypeID(sizeVal) == AXValueGetTypeID() &&
                    AXValueGetValue((AXValueRef)sizeVal, kAXValueCGSizeType, &sz));
    if (posVal) CFRelease(posVal);
    if (sizeVal) CFRelease(sizeVal);
    CFRelease(winRef);
    CFRelease(appRef);

    if (!gotPos || !gotSize || sz.width < 10.0 || sz.height < 10.0) {
        return NO;
    }
    *out_rect = CGRectMake(pt.x, pt.y, sz.width, sz.height);
    return YES;
}

static BOOL match_cg_window_for_pid(CFArrayRef winList, pid_t pid, BOOL normalLayerOnly, CGRect *out_rect) {
    CFIndex count = CFArrayGetCount(winList);
    for (CFIndex i = 0; i < count; i++) {
        CFDictionaryRef dict = (CFDictionaryRef)CFArrayGetValueAtIndex(winList, i);
        if (!dict || CFGetTypeID(dict) != CFDictionaryGetTypeID()) continue;

        CFNumberRef ownerPIDRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowOwnerPID);
        int ownerPID = 0;
        if (!ownerPIDRef || !CFNumberGetValue(ownerPIDRef, kCFNumberIntType, &ownerPID) || ownerPID != (int)pid) {
            continue;
        }

        CFNumberRef layerRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowLayer);
        int layer = -1;
        if (!layerRef || !CFNumberGetValue(layerRef, kCFNumberIntType, &layer)) {
            continue;
        }
        if (normalLayerOnly) {
            if (layer != 0) continue;
        } else {
            if (layer <= 0 || layer >= 20) continue;
        }

        CFNumberRef alphaRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowAlpha);
        double alpha = 1.0;
        if (alphaRef) {
            CFNumberGetValue(alphaRef, kCFNumberDoubleType, &alpha);
        }
        if (alpha <= 0.01) {
            continue;
        }

        CFDictionaryRef boundsDict = (CFDictionaryRef)CFDictionaryGetValue(dict, kCGWindowBounds);
        CGRect bounds = CGRectZero;
        if (!boundsDict || !CGRectMakeWithDictionaryRepresentation(boundsDict, &bounds)) {
            continue;
        }
        CGFloat minW = normalLayerOnly ? 60.0 : 120.0;
        CGFloat minH = normalLayerOnly ? 50.0 : 80.0;
        if (bounds.size.width < minW || bounds.size.height < minH) {
            continue;
        }

        *out_rect = bounds;
        return YES;
    }
    return NO;
}

static BOOL pid_has_onscreen_window_overlapping(CFArrayRef winList, pid_t pid, CGRect targetRect) {
    if (!winList) return NO;
    CFIndex count = CFArrayGetCount(winList);
    for (CFIndex i = 0; i < count; i++) {
        CFDictionaryRef dict = (CFDictionaryRef)CFArrayGetValueAtIndex(winList, i);
        if (!dict || CFGetTypeID(dict) != CFDictionaryGetTypeID()) continue;

        CFNumberRef ownerPIDRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowOwnerPID);
        int ownerPID = 0;
        if (!ownerPIDRef || !CFNumberGetValue(ownerPIDRef, kCFNumberIntType, &ownerPID) || ownerPID != (int)pid) {
            continue;
        }

        CFNumberRef layerRef = (CFNumberRef)CFDictionaryGetValue(dict, kCGWindowLayer);
        int layer = -1;
        if (!layerRef || !CFNumberGetValue(layerRef, kCFNumberIntType, &layer) || layer < 0 || layer >= 20) {
            continue;
        }

        CFDictionaryRef boundsDict = (CFDictionaryRef)CFDictionaryGetValue(dict, kCGWindowBounds);
        CGRect bounds = CGRectZero;
        if (!boundsDict || !CGRectMakeWithDictionaryRepresentation(boundsDict, &bounds)) {
            continue;
        }
        CGRect inter = CGRectIntersection(bounds, targetRect);
        if (!CGRectIsNull(inter) && !CGRectIsEmpty(inter) && inter.size.width >= 8.0 && inter.size.height >= 8.0) {
            return YES;
        }
    }
    return NO;
}

static BOOL resolve_active_window_cocoa_rect(CGFloat primaryH, NSRect *out_rect) {
    if (!out_rect) return NO;

    NSRunningApplication *front = [[NSWorkspace sharedWorkspace] frontmostApplication];
    pid_t selfPID = getpid();
    BOOL isSelfFront = (front != nil && front.processIdentifier == selfPID);
    if (!front && NSApp != nil && [NSApp isActive]) {
        isSelfFront = YES;
    }

    if (isSelfFront) {
        if (gSettingsWindowOpen && gSettingsWindow != nil && [gSettingsWindow isVisible] && ![gSettingsWindow isMiniaturized]) {
            *out_rect = [gSettingsWindow frame];
            return YES;
        }
        NSRunningApplication *prev = nil;
        @synchronized ([NSWorkspace sharedWorkspace]) {
            if (gPreviousExternalApp != nil && ![gPreviousExternalApp isTerminated]) {
                prev = [[gPreviousExternalApp retain] autorelease];
            }
        }
        front = prev;
    }

    if (!front || [front isTerminated]) {
        return NO;
    }

    pid_t pid = front.processIdentifier;
    CFArrayRef winList = CGWindowListCopyWindowInfo(
        kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements,
        kCGNullWindowID
    );

    CGRect qRect = CGRectZero;
    BOOL isDesktop = NO;
    BOOL gotQuartz = query_ax_focused_window_quartz_rect(pid, &qRect, &isDesktop);
    if (isDesktop) {
        if (winList) CFRelease(winList);
        return NO;
    }
    // 校验 AX 返回的焦点窗口确实位于当前活跃桌面 Space 上（排除切到空白桌面后停留在其他 Space 的窗口）
    if (gotQuartz && winList && !pid_has_onscreen_window_overlapping(winList, pid, qRect)) {
        gotQuartz = NO;
    }
    if (!gotQuartz && winList) {
        gotQuartz = match_cg_window_for_pid(winList, pid, YES, &qRect);
        if (!gotQuartz) {
            gotQuartz = match_cg_window_for_pid(winList, pid, NO, &qRect);
        }
    }
    if (winList) {
        CFRelease(winList);
    }
    if (!gotQuartz) {
        return NO;
    }

    *out_rect = NSMakeRect(
        qRect.origin.x,
        primaryH - (qRect.origin.y + qRect.size.height),
        qRect.size.width,
        qRect.size.height
    );
    return YES;
}

static size_t collect_screens(CGScreenGeom **out_screens) {
    *out_screens = NULL;
    NSArray<NSScreen *> *screens = [NSScreen screens];
    if (!screens || [screens count] == 0) {
        return 0;
    }
    size_t n = (size_t)[screens count];
    CGScreenGeom *buf = (CGScreenGeom *)calloc(n, sizeof(CGScreenGeom));
    if (!buf) return 0;
    for (size_t i = 0; i < n; i++) {
        NSRect f = screens[i].frame;
        NSRect v = screens[i].visibleFrame;
        buf[i].frame_x = f.origin.x;
        buf[i].frame_y = f.origin.y;
        buf[i].frame_w = f.size.width;
        buf[i].frame_h = f.size.height;
        buf[i].vis_x = v.origin.x;
        buf[i].vis_y = v.origin.y;
        buf[i].vis_w = v.size.width;
        buf[i].vis_h = v.size.height;
    }
    *out_screens = buf;
    return n;
}

static size_t collect_status_bar_windows(CGStatusWinGeom **out_wins) {
    *out_wins = NULL;
    Class sbWinClass = NSClassFromString(@"NSStatusBarWindow");
    if (sbWinClass == nil || NSApp == nil) {
        return 0;
    }
    NSArray<NSWindow *> *wins = [NSApp windows];
    if (!wins || [wins count] == 0) {
        return 0;
    }
    CGStatusWinGeom *buf = (CGStatusWinGeom *)calloc([wins count], sizeof(CGStatusWinGeom));
    if (!buf) return 0;
    size_t idx = 0;
    for (NSWindow *w in wins) {
        if ([w isKindOfClass:sbWinClass]) {
            NSRect wf = [w frame];
            buf[idx].x = wf.origin.x;
            buf[idx].y = wf.origin.y;
            buf[idx].w = wf.size.width;
            buf[idx].h = wf.size.height;
            buf[idx].is_visible = [w isVisible] ? 1 : 0;
            buf[idx].is_occlusion_visible = (([w occlusionState] & NSWindowOcclusionStateVisible) != 0) ? 1 : 0;
            idx++;
        }
    }
    if (idx == 0) {
        free(buf);
        return 0;
    }
    *out_wins = buf;
    return idx;
}

void cg_compute_popup_origin(int mode, int win_w, int win_h, int *out_x, int *out_y) {
    __block int rx = 100;
    __block int ry = 60;
    run_on_main_sync(^{
        @autoreleasepool {
            CGScreenGeom *screens = NULL;
            size_t screenCount = collect_screens(&screens);
            if (screenCount == 0) {
                return;
            }
            NSPoint mouse = [NSEvent mouseLocation];
            CGPopupLayoutQuery q;
            memset(&q, 0, sizeof(q));
            q.is_tray_origin = 0;
            q.from_tray_click = 0;
            q.mode = mode;
            q.win_w = win_w;
            q.win_h = win_h;
            q.mouse_x = mouse.x;
            q.mouse_y = mouse.y;
            if (screenCount > 1 && mode != 1) {
                NSRect focusedRect = NSZeroRect;
                if (resolve_active_window_cocoa_rect(screens[0].frame_h, &focusedRect)) {
                    q.has_focused_win = 1;
                    q.focused_win_x = focusedRect.origin.x;
                    q.focused_win_y = focusedRect.origin.y;
                    q.focused_win_w = focusedRect.size.width;
                    q.focused_win_h = focusedRect.size.height;
                }
            }
            cg_solve_popup_origin(screens, screenCount, NULL, 0, q, &rx, &ry);
            free(screens);
        }
    });
    *out_x = rx;
    *out_y = ry;
}

void cg_compute_tray_popup_origin(int from_tray_click, int win_w, int win_h, int *out_x, int *out_y) {
    __block int rx = 100;
    __block int ry = 60;
    run_on_main_sync(^{
        @autoreleasepool {
            CGScreenGeom *screens = NULL;
            size_t screenCount = collect_screens(&screens);
            if (screenCount == 0) {
                return;
            }
            CGStatusWinGeom *statusWins = NULL;
            size_t statusCount = from_tray_click ? collect_status_bar_windows(&statusWins) : 0;
            NSPoint mouse = [NSEvent mouseLocation];
            CGPopupLayoutQuery q;
            memset(&q, 0, sizeof(q));
            q.is_tray_origin = 1;
            q.from_tray_click = from_tray_click;
            q.mode = 0;
            q.win_w = win_w;
            q.win_h = win_h;
            q.mouse_x = mouse.x;
            q.mouse_y = mouse.y;
            if (screenCount > 1 && !from_tray_click) {
                NSRect focusedRect = NSZeroRect;
                if (resolve_active_window_cocoa_rect(screens[0].frame_h, &focusedRect)) {
                    q.has_focused_win = 1;
                    q.focused_win_x = focusedRect.origin.x;
                    q.focused_win_y = focusedRect.origin.y;
                    q.focused_win_w = focusedRect.size.width;
                    q.focused_win_h = focusedRect.size.height;
                }
            }
            cg_solve_popup_origin(screens, screenCount, statusWins, statusCount, q, &rx, &ry);
            if (statusWins) free(statusWins);
            free(screens);
        }
    });
    *out_x = rx;
    *out_y = ry;
}

int cg_is_accessibility_trusted(int prompt_user) {
    @autoreleasepool {
        NSDictionary *opts = @{(NSString *)kAXTrustedCheckOptionPrompt: @(prompt_user ? YES : NO)};
        Boolean trusted = AXIsProcessTrustedWithOptions((CFDictionaryRef)opts);
        if (!trusted && prompt_user) {
            NSString *bundlePath = [[NSBundle mainBundle] bundlePath];
            if (bundlePath && [bundlePath hasSuffix:@".app"]) {
                // 等待 tccd / UniversalAccessAuthWarn 完成新签名条目的异步入库，随后再唤起系统设置面板
                usleep(120 * 1000);
            }
        }
        return trusted ? 1 : 0;
    }
}

void cg_open_accessibility_settings(void) {
    @autoreleasepool {
        NSURL *url = [NSURL URLWithString:@"x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"];
        if (url) {
            [[NSWorkspace sharedWorkspace] openURL:url];
        }
    }
}

void cg_current_app_bundle(char **out_bundle_id, char **out_bundle_path) {
    if (out_bundle_id) *out_bundle_id = NULL;
    if (out_bundle_path) *out_bundle_path = NULL;
    @autoreleasepool {
        NSBundle *bundle = [NSBundle mainBundle];
        if (!bundle) {
            if (out_bundle_id) *out_bundle_id = strdup("");
            if (out_bundle_path) *out_bundle_path = strdup("");
            return;
        }
        NSString *path = [bundle bundlePath];
        if (!path || ![path hasSuffix:@".app"]) {
            if (out_bundle_id) *out_bundle_id = strdup("");
            if (out_bundle_path) *out_bundle_path = strdup("");
            return;
        }
        if (out_bundle_id) *out_bundle_id = dup_nsstring([bundle bundleIdentifier]);
        if (out_bundle_path) *out_bundle_path = dup_nsstring(path);
    }
}

int cg_set_launch_at_login(int enabled) {
    @autoreleasepool {
        if (@available(macOS 13.0, *)) {
            SMAppService *svc = [SMAppService mainAppService];
            NSError *err = nil;
            BOOL ok = enabled ? [svc registerAndReturnError:&err] : [svc unregisterAndReturnError:&err];
            return ok ? 1 : 0;
        }
        return 0;
    }
}

int cg_is_control_pressed(void) {
    CGEventFlags flags = CGEventSourceFlagsState(kCGEventSourceStateCombinedSessionState);
    return (flags & kCGEventFlagMaskControl) != 0 ? 1 : 0;
}

static NSRunningApplication *captured_target(BOOL *settings) {
    @synchronized ([NSWorkspace sharedWorkspace]) {
        *settings = gPasteTargetIsSettings;
        return *settings ? nil : [[gPreviousExternalApp retain] autorelease];
    }
}

static BOOL target_is_frontmost(NSRunningApplication *target) {
    return target && !target.terminated &&
        [NSWorkspace sharedWorkspace].frontmostApplication.processIdentifier == target.processIdentifier;
}

static BOOL restore_external_focus(NSRunningApplication *target) {
    if (!target || target.terminated) return NO;
    if (target_is_frontmost(target)) return YES;
    run_on_main_sync(^{
        if (@available(macOS 14.0, *)) {
            [NSApp yieldActivationToApplication:target];
        }
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
        [target activateWithOptions:NSApplicationActivateIgnoringOtherApps];
#pragma clang diagnostic pop
    });
    for (int i = 0; i < 30 && !target_is_frontmost(target); i++) {
        usleep(5000);
    }
    return target_is_frontmost(target);
}

// Post directly to the captured process. Event flags apply to this pair only;
// a fast physical Cmd+V or the next panel shortcut stays in the user's event stream.
static BOOL post_key_pair(pid_t pid, CGEventSourceRef source, CGKeyCode key, CGEventFlags flags,
                          const UniChar *chars, size_t length) {
    CGEventRef down = CGEventCreateKeyboardEvent(source, key, true);
    CGEventRef up = CGEventCreateKeyboardEvent(source, key, false);
    if (down && up) {
        CGEventSetIntegerValueField(down, kCGEventSourceUserData, CG_SYNTHETIC_EVENT_TAG);
        CGEventSetIntegerValueField(up, kCGEventSourceUserData, CG_SYNTHETIC_EVENT_TAG);
        CGEventSetFlags(down, flags);
        CGEventSetFlags(up, flags);
        if (length > 0) {
            CGEventKeyboardSetUnicodeString(down, length, chars);
            CGEventKeyboardSetUnicodeString(up, length, chars);
        }
        CGEventPostToPid(pid, down);
        CGEventPostToPid(pid, up);
    }
    BOOL posted = down && up;
    if (down) CFRelease(down);
    if (up) CFRelease(up);
    return posted;
}

int cg_type_phrase(const UniChar *chars, size_t length, int auto_submit) {
    @autoreleasepool {
        BOOL settings;
        NSRunningApplication *target = captured_target(&settings);
        if (settings) return CG_INPUT_UNSUPPORTED;
        if (!restore_external_focus(target)) return CG_INPUT_NO_FOCUS;

        CGEventSourceRef source = CGEventSourceCreate(kCGEventSourceStatePrivate);
        if (!source) return CG_INPUT_FAILED;
        CGEventSourceSetLocalEventsSuppressionInterval(source, 0);
        pid_t pid = target.processIdentifier;
        int result = CG_INPUT_OK;
        unsigned int pairs = 0;
        for (size_t i = 0; i < length;) {
            // Some editors use only the first character in a key event. Keep surrogate pairs together.
            size_t count = CFStringIsSurrogateHighCharacter(chars[i]) && i + 1 < length ? 2 : 1;
            if (!post_key_pair(pid, source, 0, 0, chars + i, count)) {
                result = CG_INPUT_FAILED;
                break;
            }
            i += count;
            // WindowServer can drop events (including Return) if its per-process
            // queue fills. Short phrases fit in one burst.
            if (++pairs % 16 == 0 && i < length) usleep(2000);
        }
        if (result == CG_INPUT_OK && auto_submit) {
            if (!target_is_frontmost(target)) result = CG_INPUT_NO_FOCUS;
            else if (!post_key_pair(pid, source, 36, 0, NULL, 0)) result = CG_INPUT_FAILED;
        }
        CFRelease(source);
        return result;
    }
}

static int paste_to_settings(BOOL submit) {
    __block BOOL pasted = NO;
    run_on_main_sync(^{
        if (!gSettingsWindowOpen || !gSettingsWindow.visible) return;
        [NSApp activateIgnoringOtherApps:YES];
        if (gSettingsWindow.miniaturized) [gSettingsWindow deminiaturize:nil];
        [gSettingsWindow makeKeyAndOrderFront:nil];
        if (!gSettingsWindow.firstResponder || gSettingsWindow.firstResponder == gSettingsWindow) {
            NSView *webview = find_first_wkwebview_in_view(gSettingsWindow.contentView);
            if (webview) [gSettingsWindow makeFirstResponder:webview];
        }
        pasted = [NSApp sendAction:@selector(paste:) to:nil from:nil];
    });
    if (!pasted) return CG_INPUT_FAILED;
    if (submit) {
        usleep(55000);
        __block BOOL posted = NO;
        run_on_main_sync(^{
            if (gSettingsWindow.keyWindow) posted = post_key_pair(getpid(), NULL, 36, 0, NULL, 0);
        });
        if (!posted) return CG_INPUT_FAILED;
    }
    return CG_INPUT_OK;
}

int cg_restore_focus_and_paste_ex(int simulate_cmd_v, int auto_submit) {
    @autoreleasepool {
        BOOL settings;
        NSRunningApplication *target = captured_target(&settings);
        if (settings) return paste_to_settings(simulate_cmd_v && auto_submit);
        if (!restore_external_focus(target)) return simulate_cmd_v ? CG_INPUT_NO_FOCUS : CG_INPUT_OK;
        if (!simulate_cmd_v) return CG_INPUT_OK;

        CGEventSourceRef source = CGEventSourceCreate(kCGEventSourceStatePrivate);
        if (!source) return CG_INPUT_FAILED;
        CGEventSourceSetLocalEventsSuppressionInterval(source, 0);
        pid_t pid = target.processIdentifier;
        int result = post_key_pair(pid, source, 9, kCGEventFlagMaskCommand, NULL, 0) ? CG_INPUT_OK : CG_INPUT_FAILED;
        if (result == CG_INPUT_OK && auto_submit) {
            // Electron and WebView targets can run their paste handler asynchronously.
            usleep(105000);
            if (!target_is_frontmost(target)) result = CG_INPUT_NO_FOCUS;
            else if (!post_key_pair(pid, source, 36, 0, NULL, 0)) result = CG_INPUT_FAILED;
        }
        CFRelease(source);
        return result;
    }
}

int cg_keychain_set(const char *service, const char *account, const unsigned char *data, size_t data_len) {
    if (!service || !account) return (int)errSecParam;
    @autoreleasepool {
        NSString *nsService = [NSString stringWithUTF8String:service];
        NSString *nsAccount = [NSString stringWithUTF8String:account];
        if (!nsService || [nsService length] == 0 || !nsAccount || [nsAccount length] == 0) {
            return (int)errSecParam;
        }
        NSData *nsData = (data != NULL && data_len > 0)
            ? [NSData dataWithBytes:data length:data_len]
            : [NSData data];

        // 传统 macOS 登录钥匙串：严禁设置 kSecUseDataProtectionKeychain 或 kSecAttrAccessible，
        // 兼容未签名 go test 二进制与 Ad-hoc 签名的 .app（避免 -34018 / -50）
        NSDictionary *query = @{
            (id)kSecClass: (id)kSecClassGenericPassword,
            (id)kSecAttrService: nsService,
            (id)kSecAttrAccount: nsAccount,
        };
        NSMutableDictionary *addAttrs = [NSMutableDictionary dictionaryWithDictionary:query];
        addAttrs[(id)kSecValueData] = nsData;

        OSStatus status = SecItemAdd((CFDictionaryRef)addAttrs, NULL);
        if (status == errSecDuplicateItem) {
            NSDictionary *updateAttrs = @{
                (id)kSecValueData: nsData,
            };
            status = SecItemUpdate((CFDictionaryRef)query, (CFDictionaryRef)updateAttrs);
            if (status != errSecSuccess) {
                // 若因重新编译测试二进制导致旧条目 ACL 不匹配，先删除后重建
                if (SecItemDelete((CFDictionaryRef)query) == errSecSuccess) {
                    status = SecItemAdd((CFDictionaryRef)addAttrs, NULL);
                }
            }
        }
        return (int)status;
    }
}

int cg_keychain_get(const char *service, const char *account, unsigned char **out_data, size_t *out_len) {
    if (out_data) *out_data = NULL;
    if (out_len) *out_len = 0;
    if (!service || !account || !out_data || !out_len) return (int)errSecParam;

    @autoreleasepool {
        NSString *nsService = [NSString stringWithUTF8String:service];
        NSString *nsAccount = [NSString stringWithUTF8String:account];
        if (!nsService || [nsService length] == 0 || !nsAccount || [nsAccount length] == 0) {
            return (int)errSecParam;
        }
        NSDictionary *query = @{
            (id)kSecClass: (id)kSecClassGenericPassword,
            (id)kSecAttrService: nsService,
            (id)kSecAttrAccount: nsAccount,
            (id)kSecReturnData: (id)kCFBooleanTrue,
            (id)kSecMatchLimit: (id)kSecMatchLimitOne,
        };
        CFTypeRef result = NULL;
        OSStatus status = SecItemCopyMatching((CFDictionaryRef)query, &result);
        if (status != errSecSuccess) {
            if (result != NULL) {
                CFRelease(result);
            }
            return (int)status;
        }
        if (result == NULL || CFGetTypeID(result) != CFDataGetTypeID()) {
            if (result != NULL) {
                CFRelease(result);
            }
            return (int)errSecInternalError;
        }

        CFDataRef dataRef = (CFDataRef)result;
        CFIndex len = CFDataGetLength(dataRef);
        if (len > 0) {
            unsigned char *buf = (unsigned char *)malloc((size_t)len);
            if (!buf) {
                CFRelease(result);
                return (int)errSecAllocate;
            }
            memcpy(buf, CFDataGetBytePtr(dataRef), (size_t)len);
            *out_data = buf;
            *out_len = (size_t)len;
        }
        CFRelease(result);
        return (int)errSecSuccess;
    }
}

int cg_keychain_delete(const char *service, const char *account) {
    if (!service || !account) return (int)errSecParam;
    @autoreleasepool {
        NSString *nsService = [NSString stringWithUTF8String:service];
        NSString *nsAccount = [NSString stringWithUTF8String:account];
        if (!nsService || [nsService length] == 0 || !nsAccount || [nsAccount length] == 0) {
            return (int)errSecParam;
        }
        NSDictionary *query = @{
            (id)kSecClass: (id)kSecClassGenericPassword,
            (id)kSecAttrService: nsService,
            (id)kSecAttrAccount: nsAccount,
        };
        OSStatus status = SecItemDelete((CFDictionaryRef)query);
        if (status == errSecItemNotFound) {
            return (int)errSecSuccess;
        }
        return (int)status;
    }
}
