#import <Foundation/Foundation.h>
#import <objc/message.h>
#include <dlfcn.h>
#include <stdio.h>

@interface PeerfoldFSKitState : NSObject {
@public
    dispatch_semaphore_t semaphore;
    BOOL enabled;
    BOOL found;
    NSString *failure;
}
@end
@implementation PeerfoldFSKitState
- (instancetype)init {
    self = [super init];
    if (self) semaphore = dispatch_semaphore_create(0);
    return self;
}
- (void)dealloc {
    if (semaphore) dispatch_release(semaphore);
    [failure release];
    [super dealloc];
}
@end

// Resolve FSKit at runtime so server/share binaries also run on older macOS.
// This is a read-only check. Enabling the extension stays under user control.
int peerfold_fskit_status(char *message, size_t capacity) {
    @autoreleasepool {
        NSOperatingSystemVersion minimum = {15, 4, 0};
        if (![[NSProcessInfo processInfo] isOperatingSystemAtLeastVersion:minimum]) {
            snprintf(message, capacity, "FSKit 挂载需要 macOS 15.4 或更高版本。服务端和共享仍可使用。");
            return 1;
        }
        NSDictionary *info = [NSDictionary dictionaryWithContentsOfFile:@"/Library/Filesystems/macfuse.fs/Contents/Info.plist"];
        NSString *version = [info objectForKey:@"CFBundleShortVersionString"];
        if (!version || [version compare:@"5.2" options:NSNumericSearch] == NSOrderedAscending) {
            snprintf(message, capacity, "FSKit 挂载需要 macFUSE 5.2 或更新版本，请先更新 macFUSE。");
            return 1;
        }
        if (!dlopen("/System/Library/Frameworks/FSKit.framework/FSKit", RTLD_LAZY | RTLD_LOCAL)) {
            snprintf(message, capacity, "系统 FSKit 不可用，请检查 macOS 版本。");
            return 1;
        }
        Class clientClass = NSClassFromString(@"FSClient");
        SEL shared = NSSelectorFromString(@"sharedInstance");
        SEL fetch = NSSelectorFromString(@"fetchInstalledExtensionsWithCompletionHandler:");
        if (!clientClass || ![clientClass respondsToSelector:shared]) {
            snprintf(message, capacity, "系统 FSKit 查询接口不可用。");
            return 1;
        }
        id client = ((id (*)(id, SEL))objc_msgSend)(clientClass, shared);
        if (![client respondsToSelector:fetch]) {
            snprintf(message, capacity, "系统 FSKit 扩展查询接口不可用。");
            return 1;
        }
        // A copied completion block retains this object through late replies.
        PeerfoldFSKitState *state = [[PeerfoldFSKitState alloc] init];
        void (^completion)(NSArray *, NSError *) = ^(NSArray *modules, NSError *error) {
            BOOL enabled = NO;
            BOOL found = NO;
            for (id module in modules) {
                NSString *identifier = [module valueForKey:@"bundleIdentifier"];
                if ([identifier isEqualToString:@"io.macfuse.app.fsmodule.macfuse"]) {
                    found = YES;
                    enabled = [[module valueForKey:@"enabled"] boolValue];
                }
            }
            @synchronized(state) {
                state->found = found;
                state->enabled = enabled;
                if (error) state->failure = [[error localizedDescription] copy];
            }
            dispatch_semaphore_signal(state->semaphore);
        };
        ((void (*)(id, SEL, id))objc_msgSend)(client, fetch, completion);
        long timedOut = dispatch_semaphore_wait(state->semaphore, dispatch_time(DISPATCH_TIME_NOW, 3 * NSEC_PER_SEC));
        int result = 0;
        @synchronized(state) {
            if (timedOut) {
                snprintf(message, capacity, "FSKit 状态查询超时，请重新检查。");
                result = 1;
            } else if (state->failure) {
                snprintf(message, capacity, "FSKit 状态查询失败：%s", [state->failure UTF8String]);
                result = 1;
            } else if (state->found && !state->enabled) {
                snprintf(message, capacity, "macFUSE 文件系统扩展尚未启用。请在系统设置 → 通用 → 登录项与扩展 → 文件系统扩展中启用 macFUSE；若列表中没有 macFUSE，请先打开 macFUSE 应用完成注册。无需进入恢复模式或降低启动安全策略。");
                result = 1;
            }
        }
        // FSKit filters installedExtensions by the querying application's
        // visibility. Absence is unknown, and the mount service decides access.
        [state release];
        return result;
    }
}
