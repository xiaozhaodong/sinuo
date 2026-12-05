//go:build darwin && !server

#import <Cocoa/Cocoa.h>
#import <objc/runtime.h>
#include <stdatomic.h>
#include <stdlib.h>
#include <string.h>
#include "tray_panel_darwin.h"

static const CGFloat kPanelWidth = 344.0;
static const CGFloat kSidePad = 12.0;
static const CGFloat kRoutePillPadX = 7.0;
static const CGFloat kRoutePillHeight = 18.5;
static const CGFloat kRoutePillRadius = 6.0;

// ============================================================
// 全局状态与线程安全锁
// ============================================================

static atomic_bool gTrayPowerOff = false;
static atomic_bool gPermanentMenuAttached = false;
static id gTrayPowerObserver = nil;
static id gTrayMenuBeginObserver = nil;
static id gTrayMenuEndObserver = nil;
static IMP gOrigSetCachedMenuIMP = NULL;
static __weak id gPendingAttachController = nil;
static NSMutableDictionary<NSString *, NSData *> *gIconPNGs = nil;
static NSDictionary *gLatestModel = nil;
static NSDictionary *gLastRenderedModel = nil;
static __weak NSMenu *gLastRenderedMenu = nil;
static BOOL gLastRenderedDark = NO;
static BOOL gIsTrackingMenu = NO;
static __weak NSMenu *gLastTrayMenu = nil;
static __weak NSStatusItem *gStatusItem = nil;
static NSMutableArray<id> *gActiveProxies = nil;
static NSPointerArray *gActiveRevealViews = nil;
static id<NSMenuDelegate> gMenuDelegate = nil;
static BOOL gCaptureActionForTest = NO;
static NSString *gCapturedActionForTest = nil;

// 避免在 AppKit 主循环尚未启动前调用 dispatch_sync(main_queue) 死锁
static NSObject *sStateLock(void) {
    static NSObject *lock = nil;
    static dispatch_once_t onceToken;
    dispatch_once(&onceToken, ^{ lock = [[NSObject alloc] init]; });
    return lock;
}

// ============================================================
// JSON 读取、语义色与图标工具
// ============================================================

static NSString *sStr(NSDictionary *d, NSString *key) {
    id v = d[key];
    return [v isKindOfClass:[NSString class]] ? (NSString *)v : @"";
}

static BOOL sBool(NSDictionary *d, NSString *key) {
    id v = d[key];
    return [v respondsToSelector:@selector(boolValue)] ? [v boolValue] : NO;
}

static NSInteger sInt(NSDictionary *d, NSString *key) {
    id v = d[key];
    return [v respondsToSelector:@selector(integerValue)] ? [v integerValue] : 0;
}

static NSDictionary *sDict(NSDictionary *d, NSString *key) {
    id v = d[key];
    return [v isKindOfClass:[NSDictionary class]] ? (NSDictionary *)v : nil;
}

static NSArray *sArr(NSDictionary *d, NSString *key) {
    id v = d[key];
    return [v isKindOfClass:[NSArray class]] ? (NSArray *)v : nil;
}

static NSString *sActionJSON(NSDictionary *action) {
    if (!action || ![action isKindOfClass:[NSDictionary class]] || sStr(action, @"Kind").length == 0) return nil;
    NSData *data = [NSJSONSerialization dataWithJSONObject:action options:0 error:nil];
    return data ? [[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding] : nil;
}

static void sDispatchGoAction(NSString *actionJSON) {
    if (actionJSON.length == 0) return;
    if (gCaptureActionForTest) {
        gCapturedActionForTest = [actionJSON copy];
        return;
    }
    NSString *copyStr = [actionJSON copy];
    dispatch_async(dispatch_get_main_queue(), ^{
        const char *utf8 = [copyStr UTF8String];
        if (utf8 != NULL) {
            char *dup = strdup(utf8);
            goTrayPanelAction(dup);
            free(dup);
        }
    });
}

static void sTriggerAndClose(NSView *view, NSDictionary *actionDict) {
    NSString *json = sActionJSON(actionDict);
    if (json.length == 0) return;
    NSMenu *menu = view.enclosingMenuItem.menu;
    if (menu) [menu cancelTracking];
    sDispatchGoAction(json);
}

static BOOL sIsDark(NSView *view) {
    NSAppearance *app = view ? view.effectiveAppearance : NSApp.effectiveAppearance;
    NSAppearanceName best = [app bestMatchFromAppearancesWithNames:@[NSAppearanceNameAqua, NSAppearanceNameDarkAqua]];
    return [best isEqualToString:NSAppearanceNameDarkAqua];
}

static CGFloat sAlignHalf(CGFloat v) {
    return round(v * 2.0) / 2.0;
}

static NSColor *sTileBG(BOOL dark, BOOL hovered) {
    return dark ? [NSColor colorWithWhite:1.0 alpha:(hovered ? 0.135 : 0.08)]
                : [NSColor colorWithWhite:1.0 alpha:(hovered ? 0.90 : 0.72)];
}

static NSColor *sTileBorder(BOOL dark) {
    return dark ? [NSColor colorWithWhite:1.0 alpha:0.11] : [NSColor colorWithWhite:0.0 alpha:0.085];
}

static NSColor *sPillBG(BOOL dark) {
    return dark ? [NSColor colorWithWhite:1.0 alpha:0.095] : [NSColor colorWithWhite:0.0 alpha:0.06];
}

static NSColor *sRoutePillBG(BOOL dark) {
    return dark ? [NSColor colorWithWhite:1.0 alpha:0.11] : [NSColor colorWithWhite:0.0 alpha:0.068];
}

static NSColor *sRoutePillDefaultFG(BOOL dark) {
    return dark ? [NSColor colorWithWhite:1.0 alpha:0.78] : [NSColor colorWithWhite:0.0 alpha:0.68];
}

static NSColor *sTrackBG(BOOL dark) {
    return dark ? [NSColor colorWithWhite:1.0 alpha:0.12] : [NSColor colorWithWhite:0.0 alpha:0.085];
}

static NSColor *sGreenColor(BOOL dark) {
    return dark ? [NSColor colorWithSRGBRed:0.204 green:0.827 blue:0.600 alpha:1.0]
                : [NSColor colorWithSRGBRed:0.086 green:0.639 blue:0.290 alpha:1.0];
}

static NSColor *sGreenSoftColor(BOOL dark) {
    return dark ? [NSColor colorWithSRGBRed:0.204 green:0.827 blue:0.600 alpha:0.16]
                : [NSColor colorWithSRGBRed:0.086 green:0.639 blue:0.290 alpha:0.13];
}

static NSColor *sAmberColor(BOOL dark) {
    return dark ? [NSColor colorWithSRGBRed:0.984 green:0.749 blue:0.141 alpha:1.0]
                : [NSColor colorWithSRGBRed:0.851 green:0.467 blue:0.024 alpha:1.0];
}

static NSColor *sAmberSoftColor(BOOL dark) {
    return dark ? [NSColor colorWithSRGBRed:0.984 green:0.749 blue:0.141 alpha:0.16]
                : [NSColor colorWithSRGBRed:0.851 green:0.467 blue:0.024 alpha:0.13];
}

static NSColor *sRedColor(BOOL dark) {
    return dark ? [NSColor colorWithSRGBRed:0.984 green:0.443 blue:0.522 alpha:1.0]
                : [NSColor colorWithSRGBRed:0.863 green:0.149 blue:0.149 alpha:1.0];
}

static NSColor *sRedSoftColor(BOOL dark) {
    return dark ? [NSColor colorWithSRGBRed:0.984 green:0.443 blue:0.522 alpha:0.18]
                : [NSColor colorWithSRGBRed:0.863 green:0.149 blue:0.149 alpha:0.12];
}

static NSColor *sIndigoColor(BOOL dark) {
    return dark ? [NSColor colorWithSRGBRed:0.506 green:0.549 blue:0.973 alpha:1.0]
                : [NSColor colorWithSRGBRed:0.310 green:0.275 blue:0.898 alpha:1.0];
}

static NSColor *sIndigoSoftColor(BOOL dark) {
    return dark ? [NSColor colorWithSRGBRed:0.506 green:0.549 blue:0.973 alpha:0.18]
                : [NSColor colorWithSRGBRed:0.310 green:0.275 blue:0.898 alpha:0.12];
}

static void sDrawTileCard(NSRect rect, CGFloat radius, BOOL dark, BOOL hovered, NSColor *customBG, NSColor *customBorder) {
    NSBezierPath *path = [NSBezierPath bezierPathWithRoundedRect:rect xRadius:radius yRadius:radius];
    NSColor *fill = customBG ?: sTileBG(dark, hovered);
    if (!dark && customBG == nil) {
        [NSGraphicsContext saveGraphicsState];
        NSShadow *shadow = [[NSShadow alloc] init];
        shadow.shadowOffset = NSMakeSize(0.0, -0.5);
        shadow.shadowBlurRadius = 1.2;
        shadow.shadowColor = [NSColor colorWithSRGBRed:0.059 green:0.090 blue:0.165 alpha:0.055];
        [shadow set];
        [fill setFill];
        [path fill];
        [NSGraphicsContext restoreGraphicsState];
    } else {
        [fill setFill];
        [path fill];
    }
    NSColor *border = customBorder ?: sTileBorder(dark);
    if (border != nil && border != [NSColor clearColor]) {
        [border setStroke];
        path.lineWidth = 0.5;
        [path stroke];
    }
}

static NSColor *sQuotaColor(NSString *tone, BOOL dark) {
    if ([tone isEqualToString:@"danger"]) return sRedColor(dark);
    if ([tone isEqualToString:@"warn"]) return sAmberColor(dark);
    if ([tone isEqualToString:@"ok"]) return sGreenColor(dark);
    return [NSColor tertiaryLabelColor];
}

static NSImage *sTemplateIcon(NSString *name, CGFloat ptSize) {
    if (name.length == 0) return nil;
    NSData *data = nil;
    @synchronized (sStateLock()) { data = gIconPNGs[name]; }
    if (!data) return nil;
    NSImage *img = [[NSImage alloc] initWithData:data];
    if (!img) return nil;
    img.size = NSMakeSize(ptSize, ptSize);
    img.template = YES;
    return img;
}

static NSImage *sTintedIcon(NSString *name, CGFloat ptSize, NSColor *tint) {
    NSImage *base = sTemplateIcon(name, ptSize);
    if (!base) return nil;
    NSImage *out = [NSImage imageWithSize:NSMakeSize(ptSize, ptSize) flipped:NO drawingHandler:^BOOL(NSRect dstRect) {
        [base drawInRect:dstRect fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:1.0];
        [tint setFill];
        NSRectFillUsingOperation(dstRect, NSCompositingOperationSourceIn);
        return YES;
    }];
    out.template = NO;
    return out;
}

// 统一 20×20pt 菜单图标（无底色时保持居中模板图），确保顶层整列文字左边缘严丝合缝对齐
static NSImage *sBadgeGlyphIcon(NSString *iconName, NSString *tintKind, BOOL dark) {
    if (iconName.length == 0) return nil;
    if (tintKind.length == 0) {
        NSImage *base = sTemplateIcon(iconName, 15.0);
        if (!base) return nil;
        NSImage *padded = [NSImage imageWithSize:NSMakeSize(20.0, 20.0) flipped:NO drawingHandler:^BOOL(NSRect dstRect) {
            (void)dstRect;
            [base drawInRect:NSMakeRect(2.5, 2.5, 15.0, 15.0) fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:1.0];
            return YES;
        }];
        padded.template = YES;
        return padded;
    }
    NSColor *bg = nil, *fg = nil;
    if ([tintKind isEqualToString:@"claude"]) {
        bg = dark ? [NSColor colorWithSRGBRed:0.98 green:0.57 blue:0.24 alpha:0.17] : [NSColor colorWithSRGBRed:0.85 green:0.47 blue:0.02 alpha:0.12];
        fg = dark ? [NSColor colorWithSRGBRed:0.98 green:0.57 blue:0.24 alpha:1.0] : [NSColor colorWithSRGBRed:0.76 green:0.38 blue:0.05 alpha:1.0];
    } else if ([tintKind isEqualToString:@"codex"]) {
        bg = dark ? [NSColor colorWithSRGBRed:0.20 green:0.83 blue:0.60 alpha:0.17] : [NSColor colorWithSRGBRed:0.06 green:0.73 blue:0.51 alpha:0.13];
        fg = dark ? [NSColor colorWithSRGBRed:0.20 green:0.83 blue:0.60 alpha:1.0] : [NSColor colorWithSRGBRed:0.02 green:0.59 blue:0.41 alpha:1.0];
    } else if ([tintKind isEqualToString:@"warn"]) {
        bg = sAmberSoftColor(dark);
        fg = sAmberColor(dark);
    } else if ([tintKind isEqualToString:@"accent"]) {
        bg = [[NSColor controlAccentColor] colorWithAlphaComponent:(dark ? 0.22 : 0.14)];
        fg = [NSColor controlAccentColor];
    } else {
        return sTemplateIcon(iconName, 16.0);
    }
    NSImage *glyph = sTintedIcon(iconName, 12.0, fg);
    NSImage *out = [NSImage imageWithSize:NSMakeSize(20.0, 20.0) flipped:NO drawingHandler:^BOOL(NSRect dstRect) {
        NSBezierPath *path = [NSBezierPath bezierPathWithRoundedRect:dstRect xRadius:6.0 yRadius:6.0];
        [bg setFill];
        [path fill];
        if (glyph) [glyph drawInRect:NSMakeRect(4.0, 4.0, 12.0, 12.0) fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:1.0];
        return YES;
    }];
    out.template = NO;
    return out;
}

static void sApplyMenuItemVisibility(NSMenuItem *item) {
    if (item.image != nil && [item respondsToSelector:@selector(setPreferredImageVisibility:)]) {
        [item setValue:@1 forKey:@"preferredImageVisibility"];
    }
}

static void sSetMenuItemSubtitle(NSMenuItem *item, NSString *subtitle) {
    if (subtitle.length > 0 && [item respondsToSelector:@selector(setSubtitle:)]) {
        [item setValue:subtitle forKey:@"subtitle"];
    }
}

static void sSetMenuItemBadge(NSMenuItem *item, NSString *badgeText) {
    if (badgeText.length == 0) return;
    Class badgeCls = NSClassFromString(@"NSMenuItemBadge");
    SEL initSel = NSSelectorFromString(@"initWithString:");
    if (badgeCls == nil || ![item respondsToSelector:@selector(setBadge:)] || ![badgeCls instancesRespondToSelector:initSel]) return;
    #pragma clang diagnostic push
    #pragma clang diagnostic ignored "-Warc-performSelector-leaks"
    id badge = [[badgeCls alloc] performSelector:initSel withObject:badgeText];
    #pragma clang diagnostic pop
    if (badge != nil) [item setValue:badge forKey:@"badge"];
}

static NSMenuItem *sMakeSectionHeaderItem(NSString *title) {
    SEL secSel = NSSelectorFromString(@"sectionHeaderWithTitle:");
    if ([NSMenuItem respondsToSelector:secSel]) {
        #pragma clang diagnostic push
        #pragma clang diagnostic ignored "-Warc-performSelector-leaks"
        NSMenuItem *hdr = [NSMenuItem performSelector:secSel withObject:title];
        #pragma clang diagnostic pop
        if (hdr != nil) return hdr;
    }
    NSMenuItem *fallback = [[NSMenuItem alloc] initWithTitle:title action:nil keyEquivalent:@""];
    fallback.enabled = NO;
    fallback.attributedTitle = [[NSAttributedString alloc] initWithString:title attributes:@{
        NSFontAttributeName: [NSFont systemFontOfSize:11.0 weight:NSFontWeightSemibold],
        NSForegroundColorAttributeName: [NSColor tertiaryLabelColor],
    }];
    return fallback;
}

static NSString *sTruncateToWidth(NSString *text, NSFont *font, CGFloat maxWidth) {
    if (text.length == 0) return @"";
    NSDictionary *attrs = @{NSFontAttributeName: font};
    if ([text sizeWithAttributes:attrs].width <= maxWidth) return text;
    if ([@"…" sizeWithAttributes:attrs].width > maxWidth) return @"";
    NSUInteger lo = 0, hi = text.length;
    while (lo < hi) {
        NSUInteger mid = (lo + hi + 1) / 2;
        NSRange cluster = [text rangeOfComposedCharacterSequenceAtIndex:mid - 1];
        NSString *cand = [[text substringToIndex:NSMaxRange(cluster)] stringByAppendingString:@"…"];
        if ([cand sizeWithAttributes:attrs].width <= maxWidth) lo = mid;
        else hi = mid - 1;
    }
    NSUInteger end = lo ? NSMaxRange([text rangeOfComposedCharacterSequenceAtIndex:lo - 1]) : 0;
    return [[text substringToIndex:end] stringByAppendingString:@"…"];
}

static NSString *sMenuLine(NSString *text) {
    NSString *singleLine = [[text componentsSeparatedByCharactersInSet:[NSCharacterSet newlineCharacterSet]] componentsJoinedByString:@" "];
    return [singleLine stringByReplacingOccurrencesOfString:@"\t" withString:@" "];
}

// ============================================================
// 原生菜单项动作代理
// ============================================================

@interface SinuoControlProxy : NSObject
@property (nonatomic, copy) NSString *actionJSON;
@end

@implementation SinuoControlProxy

- (void)handleMenuItem:(id)sender {
    (void)sender;
    sDispatchGoAction(self.actionJSON);
}

@end

static SinuoControlProxy *sRegisterProxy(SinuoControlProxy *proxy) {
    if (!gActiveProxies) gActiveProxies = [NSMutableArray array];
    [gActiveProxies addObject:proxy];
    return proxy;
}

static void sAttachActionToMenuItem(NSMenuItem *item, NSDictionary *actionDict) {
    NSString *json = sActionJSON(actionDict);
    if (json.length == 0) return;
    SinuoControlProxy *proxy = sRegisterProxy([[SinuoControlProxy alloc] init]);
    proxy.actionJSON = json;
    item.target = proxy;
    item.action = @selector(handleMenuItem:);
}

// ============================================================
// 无边框原生 NSButton 基类（完整 AXButton 语义 + 键盘焦点 + 拖拽松手兼容）
// ============================================================

@interface SinuoActionButton : NSButton
@property (nonatomic, assign) BOOL hovered;
@property (nonatomic, copy) void (^onPress)(SinuoActionButton *sender);
@property (nonatomic, strong) NSTrackingArea *hoverArea;
@end

@implementation SinuoActionButton

- (instancetype)initWithFrame:(NSRect)frameRect {
    if ((self = [super initWithFrame:frameRect])) {
        self.bordered = NO;
        self.title = @"";
        self.focusRingType = NSFocusRingTypeExterior;
        self.refusesFirstResponder = NO;
        self.target = self;
        self.action = @selector(handlePress:);
    }
    return self;
}

- (BOOL)isFlipped { return YES; }
- (BOOL)acceptsFirstMouse:(NSEvent *)event { (void)event; return YES; }
- (BOOL)acceptsFirstResponder { return self.enabled; }
- (NSAccessibilityRole)accessibilityRole { return NSAccessibilityButtonRole; }

- (BOOL)accessibilityPerformPress {
    if (!self.enabled) return NO;
    [self handlePress:self];
    return YES;
}

- (void)handlePress:(id)sender {
    (void)sender;
    if (self.enabled && self.onPress) self.onPress(self);
}

- (void)updateTrackingAreas {
    [super updateTrackingAreas];
    if (self.hoverArea) [self removeTrackingArea:self.hoverArea];
    self.hoverArea = [[NSTrackingArea alloc] initWithRect:self.bounds
                                                  options:(NSTrackingMouseEnteredAndExited | NSTrackingActiveAlways | NSTrackingInVisibleRect)
                                                    owner:self
                                                 userInfo:nil];
    [self addTrackingArea:self.hoverArea];
}

- (void)mouseEntered:(NSEvent *)event {
    (void)event;
    if (!self.enabled) return;
    self.hovered = YES;
    [self setNeedsDisplay:YES];
}

- (void)mouseExited:(NSEvent *)event {
    (void)event;
    self.hovered = NO;
    [self setNeedsDisplay:YES];
}

// 兼容从菜单栏按住拖拽到按钮上松手的 macOS 传统手势（常规点击由 NSButton mouseDown 内部消费，不会重复触发）
- (void)mouseUp:(NSEvent *)event {
    if (!self.enabled) return;
    NSPoint p = [self convertPoint:event.locationInWindow fromView:nil];
    if (NSPointInRect(p, self.bounds)) [self handlePress:self];
}

- (void)viewDidChangeEffectiveAppearance {
    [super viewDidChangeEffectiveAppearance];
    [self setNeedsDisplay:YES];
}

@end

// ============================================================
// 1. 顶部融合仪表头（状态灯 + 端口同步复制 + 3 栏 KPI）
// ============================================================

@interface SinuoPillButton : SinuoActionButton
@property (nonatomic, copy) NSString *pillText;
@property (nonatomic, copy) NSString *iconName;
@property (nonatomic, assign) BOOL monoFont;
@property (nonatomic, assign) BOOL greenFeedback;
@end

@implementation SinuoPillButton

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;
    BOOL dark = sIsDark(self);
    NSBezierPath *bgPath = [NSBezierPath bezierPathWithRoundedRect:self.bounds xRadius:6.0 yRadius:6.0];
    NSColor *fill = nil;
    NSColor *fg = nil;
    if (self.greenFeedback) {
        fill = sGreenSoftColor(dark);
        fg = sGreenColor(dark);
    } else {
        fill = self.hovered ? sTileBG(dark, YES) : sPillBG(dark);
        fg = self.hovered ? [NSColor labelColor] : [NSColor secondaryLabelColor];
    }
    [fill setFill];
    [bgPath fill];

    NSFont *font = (self.monoFont && !self.greenFeedback)
        ? [NSFont monospacedSystemFontOfSize:11.0 weight:NSFontWeightRegular]
        : [NSFont systemFontOfSize:11.5 weight:NSFontWeightMedium];
    NSDictionary *attrs = @{NSFontAttributeName: font, NSForegroundColorAttributeName: fg};
    NSSize textSize = [self.pillText sizeWithAttributes:attrs];
    NSImage *img = self.iconName.length ? sTintedIcon(self.iconName, 11.0, fg) : nil;
    CGFloat gap = img ? 4.0 : 0.0;
    CGFloat totalW = textSize.width + (img ? 11.0 + gap : 0.0);
    CGFloat x = sAlignHalf((self.bounds.size.width - totalW) / 2.0);
    CGFloat textY = sAlignHalf((self.bounds.size.height - textSize.height) / 2.0);
    [self.pillText drawAtPoint:NSMakePoint(x, textY) withAttributes:attrs];
    if (img) {
        [img drawInRect:NSMakeRect(x + textSize.width + gap, sAlignHalf((self.bounds.size.height - 11.0) / 2.0), 11.0, 11.0)
               fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:1.0 respectFlipped:YES hints:nil];
    }
}

@end

@interface SinuoKPITile : SinuoActionButton
@property (nonatomic, copy) NSString *labelText;
@property (nonatomic, copy) NSString *valueText;
@property (nonatomic, copy) NSString *failInlineText; // 例如 "-3"
@property (nonatomic, copy) NSString *failBadgeText;  // 超宽回退时放在右上角，如 "-3"
@property (nonatomic, assign) BOOL liveDot;
@end

@implementation SinuoKPITile

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;
    BOOL dark = sIsDark(self);
    NSRect rect = NSInsetRect(self.bounds, 0.5, 0.75);
    sDrawTileCard(rect, 10.0, dark, self.hovered, nil, nil);

    NSDictionary *kAttrs = @{
        NSFontAttributeName: [NSFont systemFontOfSize:11.0 weight:NSFontWeightRegular],
        NSForegroundColorAttributeName: [NSColor secondaryLabelColor],
    };
    [self.labelText drawAtPoint:NSMakePoint(9.0, 7.0) withAttributes:kAttrs];

    if (self.liveDot) {
        NSBezierPath *dot = [NSBezierPath bezierPathWithOvalInRect:NSMakeRect(self.bounds.size.width - 13.5, 10.0, 5.5, 5.5)];
        [sGreenColor(dark) setFill];
        [dot fill];
    }

    NSDictionary *vAttrs = @{
        NSFontAttributeName: [NSFont monospacedDigitSystemFontOfSize:16.0 weight:NSFontWeightBold],
        NSForegroundColorAttributeName: [NSColor labelColor],
    };
    NSSize vSize = [self.valueText sizeWithAttributes:vAttrs];
    [self.valueText drawAtPoint:NSMakePoint(9.0, 22.0) withAttributes:vAttrs];

    if (self.failInlineText.length > 0) {
        NSDictionary *fAttrs = @{
            NSFontAttributeName: [NSFont monospacedDigitSystemFontOfSize:10.5 weight:NSFontWeightSemibold],
            NSForegroundColorAttributeName: sRedColor(dark),
        };
        NSSize fSize = [self.failInlineText sizeWithAttributes:fAttrs];
        if (9.0 + vSize.width + 4.0 + fSize.width <= self.bounds.size.width - 7.0) {
            [self.failInlineText drawAtPoint:NSMakePoint(9.0 + vSize.width + 4.0, 26.0) withAttributes:fAttrs];
        } else if (self.failBadgeText.length > 0) {
            NSSize bSize = [self.failBadgeText sizeWithAttributes:fAttrs];
            [self.failBadgeText drawAtPoint:NSMakePoint(self.bounds.size.width - 9.0 - bSize.width, 7.0) withAttributes:fAttrs];
        }
    }
}

@end

@interface SinuoHeaderView : NSView
@property (nonatomic, assign) BOOL running;
@property (nonatomic, assign) BOOL degraded;
@property (nonatomic, copy) NSString *statusText;
@property (nonatomic, strong) NSArray<SinuoKPITile *> *kpiTiles;
@end

@implementation SinuoHeaderView

- (BOOL)isFlipped { return YES; }
- (void)resizeSubviewsWithOldSize:(NSSize)oldSize { (void)oldSize; [self layout]; }

- (void)layout {
    [super layout];
    if (self.kpiTiles.count == 3) {
        CGFloat innerW = MAX(180.0, self.bounds.size.width - kSidePad * 2.0);
        CGFloat gap = 6.0;
        CGFloat tileW = floor((innerW - gap * 2.0) / 3.0);
        CGFloat y = 37.0, tileH = 49.0;
        for (NSUInteger i = 0; i < 3; i++) {
            CGFloat x = kSidePad + i * (tileW + gap);
            CGFloat w = (i == 2) ? (innerW - (tileW + gap) * 2.0) : tileW;
            self.kpiTiles[i].frame = NSMakeRect(x, y, w, tileH);
        }
    }
    [self setNeedsDisplay:YES];
}

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;
    BOOL dark = sIsDark(self);
    NSColor *dotColor = !self.running ? [NSColor tertiaryLabelColor]
        : (self.degraded ? sAmberColor(dark) : sGreenColor(dark));
    if (self.running) {
        NSBezierPath *halo = [NSBezierPath bezierPathWithOvalInRect:NSMakeRect(kSidePad, 12.0, 13.0, 13.0)];
        [(self.degraded ? sAmberSoftColor(dark) : sGreenSoftColor(dark)) setFill];
        [halo fill];
    }
    NSBezierPath *dot = [NSBezierPath bezierPathWithOvalInRect:NSMakeRect(kSidePad + 3.0, 15.0, 7.0, 7.0)];
    [dotColor setFill];
    [dot fill];

    [@"Sinuo" drawAtPoint:NSMakePoint(kSidePad + 18.0, 10.0) withAttributes:@{
        NSFontAttributeName: [NSFont systemFontOfSize:14.0 weight:NSFontWeightSemibold],
        NSForegroundColorAttributeName: [NSColor labelColor],
    }];

    if (!self.running || [self.statusText hasPrefix:@"退出中"]) {
        [self.statusText drawAtPoint:NSMakePoint(kSidePad + 64.0, 12.0) withAttributes:@{
            NSFontAttributeName: [NSFont systemFontOfSize:11.5 weight:NSFontWeightRegular],
            NSForegroundColorAttributeName: [NSColor secondaryLabelColor],
        }];
    } else {
        NSString *stateWord = self.degraded ? @"降级" : @"运行中";
        NSDictionary *rAttrs = @{
            NSFontAttributeName: [NSFont systemFontOfSize:11.0 weight:(self.degraded ? NSFontWeightSemibold : NSFontWeightMedium)],
            NSForegroundColorAttributeName: self.degraded ? sAmberColor(dark) : [NSColor secondaryLabelColor],
        };
        NSSize rs = [stateWord sizeWithAttributes:rAttrs];
        CGFloat pillW = ceil(rs.width) + 14.0;
        CGFloat pillH = 20.0;
        NSRect pillRect = NSMakeRect(self.bounds.size.width - kSidePad - pillW, 8.5, pillW, pillH);
        [(self.degraded ? sAmberSoftColor(dark) : sPillBG(dark)) setFill];
        [[NSBezierPath bezierPathWithRoundedRect:pillRect xRadius:6.0 yRadius:6.0] fill];
        [stateWord drawAtPoint:NSMakePoint(pillRect.origin.x + sAlignHalf((pillW - rs.width) / 2.0),
                                           pillRect.origin.y + sAlignHalf((pillH - rs.height) / 2.0))
                withAttributes:rAttrs];
    }
}

+ (instancetype)viewWithModel:(NSDictionary *)model {
    BOOL running = sBool(model, @"running");
    BOOL degraded = sBool(model, @"degraded");
    BOOL waiting = sBool(model, @"waiting");
    SinuoHeaderView *view = [[SinuoHeaderView alloc] initWithFrame:NSMakeRect(0, 0, kPanelWidth, running ? 92.0 : 38.0)];
    view.running = running;
    view.degraded = degraded;
    view.statusText = sStr(model, @"status_text");

    if (!running) return view;

    NSString *portBadge = sStr(model, @"port_badge");
    NSString *copyURL = sStr(model, @"copy_main_url");
    if (portBadge.length > 0 && !waiting) {
        CGFloat pillW = MAX(62.0, [portBadge sizeWithAttributes:@{NSFontAttributeName: [NSFont monospacedSystemFontOfSize:11.0 weight:NSFontWeightRegular]}].width + 26.0);
        SinuoPillButton *copyBtn = [[SinuoPillButton alloc] initWithFrame:NSMakeRect(kSidePad + 64.0, 8.0, MIN(pillW, 150.0), 21.0)];
        copyBtn.pillText = portBadge;
        copyBtn.iconName = copyURL.length ? @"copy" : @"";
        copyBtn.monoFont = YES;
        copyBtn.enabled = copyURL.length > 0;
        copyBtn.toolTip = copyURL.length ? [NSString stringWithFormat:@"复制接入地址 %@", copyURL] : portBadge;
        copyBtn.accessibilityLabel = copyURL.length ? [NSString stringWithFormat:@"复制主端口地址 %@", portBadge] : portBadge;
        __weak SinuoPillButton *weakBtn = copyBtn;
        copyBtn.onPress = ^(SinuoActionButton *sender) {
            if (copyURL.length == 0) return;
            const char *utf8 = [copyURL UTF8String];
            if (utf8 == NULL) return;
            char *dup = strdup(utf8);
            int copied = goTrayPanelCopyText(dup);
            free(dup);
            if (!copied) {
                // 剪贴板写入失败时不展示成功态，收起菜单以便显示错误提示
                NSMenu *menu = sender.enclosingMenuItem.menu;
                if (menu) [menu cancelTracking];
                return;
            }
            SinuoPillButton *b = weakBtn;
            if (!b) return;
            b.pillText = @"已复制";
            b.iconName = @"";
            b.greenFeedback = YES;
            b.accessibilityLabel = @"已复制主端口地址";
            [b setNeedsDisplay:YES];
            dispatch_after(dispatch_time(DISPATCH_TIME_NOW, (int64_t)(1.1 * NSEC_PER_SEC)), dispatch_get_main_queue(), ^{
                if (!weakBtn) return;
                weakBtn.pillText = portBadge;
                weakBtn.iconName = @"copy";
                weakBtn.greenFeedback = NO;
                weakBtn.accessibilityLabel = [NSString stringWithFormat:@"复制主端口地址 %@", portBadge];
                [weakBtn setNeedsDisplay:YES];
            });
        };
        [view addSubview:copyBtn];
    }

    CGFloat innerW = kPanelWidth - kSidePad * 2.0;
    CGFloat gap = 6.0;
    CGFloat tileW = floor((innerW - gap * 2.0) / 3.0);
    CGFloat y = 37.0, tileH = 49.0;
    NSInteger active = sInt(model, @"active");
    NSInteger reqs = sInt(model, @"today_requests");
    NSInteger failed = sInt(model, @"today_failed");
    BOOL statsErr = sBool(model, @"stats_error");
    NSString *cost = statsErr ? @"--" : sStr(model, @"today_cost");
    NSString *statsTarget = sStr(model, @"stats_target");
    if (statsTarget.length == 0) statsTarget = @"requests";

    SinuoKPITile *t1 = [[SinuoKPITile alloc] initWithFrame:NSMakeRect(kSidePad, y, tileW, tileH)];
    t1.labelText = @"进行中";
    t1.valueText = [NSString stringWithFormat:@"%ld", (long)active];
    t1.liveDot = active > 0;
    t1.accessibilityLabel = [NSString stringWithFormat:@"进行中 %ld 个请求，打开请求追踪", (long)active];
    t1.onPress = ^(SinuoActionButton *sender) { sTriggerAndClose(sender, @{@"Kind": @"navigate", @"Target": @"requests"}); };
    [view addSubview:t1];

    SinuoKPITile *t2 = [[SinuoKPITile alloc] initWithFrame:NSMakeRect(kSidePad + tileW + gap, y, tileW, tileH)];
    t2.labelText = @"今日请求";
    t2.valueText = statsErr ? @"--" : [NSString stringWithFormat:@"%ld", (long)reqs];
    if (!statsErr && failed > 0) {
        t2.failInlineText = [NSString stringWithFormat:@"-%ld", (long)failed];
        t2.failBadgeText = [NSString stringWithFormat:@"-%ld", (long)failed];
        t2.toolTip = [NSString stringWithFormat:@"今日请求 %ld 次，失败 %ld 次（点击查看）", (long)reqs, (long)failed];
        t2.accessibilityLabel = [NSString stringWithFormat:@"今日请求 %ld 次，失败 %ld 次，打开今日失败请求", (long)reqs, (long)failed];
    } else {
        t2.accessibilityLabel = statsErr ? @"今日统计读取失败，打开请求追踪"
                                         : [NSString stringWithFormat:@"今日请求 %ld 次，打开请求追踪", (long)reqs];
    }
    t2.onPress = ^(SinuoActionButton *sender) { sTriggerAndClose(sender, @{@"Kind": @"navigate", @"Target": statsTarget}); };
    [view addSubview:t2];

    SinuoKPITile *t3 = [[SinuoKPITile alloc] initWithFrame:NSMakeRect(kSidePad + (tileW + gap) * 2.0, y, innerW - (tileW + gap) * 2.0, tileH)];
    t3.labelText = @"今日花费";
    t3.valueText = cost;
    t3.accessibilityLabel = statsErr ? @"今日花费读取失败，打开请求追踪"
                                     : [NSString stringWithFormat:@"今日花费 %@，打开请求追踪", cost];
    t3.onPress = ^(SinuoActionButton *sender) { sTriggerAndClose(sender, @{@"Kind": @"navigate", @"Target": @"requests"}); };
    [view addSubview:t3];

    view.kpiTiles = @[t1, t2, t3];
    [view layout];
    return view;
}

@end

// ============================================================
// 2. 双列并排额度模块（5h / d7 细进度条）
// ============================================================

@interface SinuoQuotaView : NSView
@property (nonatomic, strong) NSArray<NSDictionary *> *cards;
@end

@implementation SinuoQuotaView

- (BOOL)isFlipped { return YES; }

- (void)setFrameSize:(NSSize)newSize {
    [super setFrameSize:newSize];
    [self setNeedsDisplay:YES];
}

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;
    if (self.cards.count == 0) return;
    BOOL dark = sIsDark(self);
    CGFloat innerW = MAX(180.0, self.bounds.size.width - kSidePad * 2.0), gap = 6.0;
    NSUInteger count = MIN(self.cards.count, (NSUInteger)2);
    CGFloat cardW = count == 1 ? innerW : floor((innerW - gap) / 2.0);
    CGFloat cardH = self.bounds.size.height - 4.0;

    for (NSUInteger i = 0; i < count; i++) {
        NSDictionary *card = self.cards[i];
        CGFloat x = kSidePad + i * (cardW + gap);
        CGFloat w = (i == count - 1 && count == 2) ? (innerW - cardW - gap) : cardW;
        NSRect rect = NSMakeRect(x + 0.5, 0.5, w - 1.0, cardH - 0.5);
        sDrawTileCard(rect, 10.0, dark, NO, nil, nil);

        NSFont *titleFont = [NSFont systemFontOfSize:11.5 weight:NSFontWeightSemibold];
        [sTruncateToWidth(sStr(card, @"title"), titleFont, w - 18.0) drawAtPoint:NSMakePoint(x + 9.0, 6.5) withAttributes:@{
            NSFontAttributeName: titleFont,
            NSForegroundColorAttributeName: [NSColor labelColor],
        }];

        NSString *note = sStr(card, @"note");
        NSArray *bars = sArr(card, @"bars");
        if (note.length > 0 || bars.count == 0) {
            [(note.length > 0 ? note : @"尚无额度数据") drawAtPoint:NSMakePoint(x + 9.0, 25.0) withAttributes:@{
                NSFontAttributeName: [NSFont systemFontOfSize:11.0 weight:NSFontWeightRegular],
                NSForegroundColorAttributeName: [NSColor secondaryLabelColor],
            }];
            continue;
        }

        CGFloat rowY = 24.5;
        for (NSDictionary *bar in bars) {
            NSString *lbl = sStr(bar, @"label"), *txt = sStr(bar, @"text"), *tone = sStr(bar, @"tone");
            id pctVal = bar[@"percent"];
            BOOL hasPct = [pctVal respondsToSelector:@selector(doubleValue)];
            CGFloat pct = hasPct ? MAX(0.0, MIN(100.0, [pctVal doubleValue])) : 0.0;

            [lbl drawAtPoint:NSMakePoint(x + 9.0, rowY) withAttributes:@{
                NSFontAttributeName: [NSFont monospacedDigitSystemFontOfSize:10.5 weight:NSFontWeightRegular],
                NSForegroundColorAttributeName: [NSColor secondaryLabelColor],
            }];

            NSColor *pctColor = [tone isEqualToString:@"danger"] ? sRedColor(dark)
                : ([tone isEqualToString:@"muted"] ? [NSColor tertiaryLabelColor] : [NSColor labelColor]);
            NSDictionary *pctAttrs = @{
                NSFontAttributeName: [NSFont monospacedDigitSystemFontOfSize:10.5 weight:NSFontWeightSemibold],
                NSForegroundColorAttributeName: pctColor,
            };
            CGFloat pctX = x + w - 9.0 - [txt sizeWithAttributes:pctAttrs].width;
            [txt drawAtPoint:NSMakePoint(pctX, rowY) withAttributes:pctAttrs];

            CGFloat trackX = x + 28.0, trackW = MAX(20.0, pctX - trackX - 6.0);
            NSBezierPath *track = [NSBezierPath bezierPathWithRoundedRect:NSMakeRect(trackX, rowY + 4.5, trackW, 5.0) xRadius:2.5 yRadius:2.5];
            [sTrackBG(dark) setFill];
            [track fill];
            if (hasPct && pct > 0.0) {
                NSBezierPath *fill = [NSBezierPath bezierPathWithRoundedRect:NSMakeRect(trackX, rowY + 4.5, MAX(5.0, trackW * (pct / 100.0)), 5.0) xRadius:2.5 yRadius:2.5];
                [sQuotaColor(tone, dark) setFill];
                [fill fill];
            }
            rowY += 16.0;
        }
    }
}

+ (instancetype)viewWithCards:(NSArray<NSDictionary *> *)cards {
    NSUInteger maxBars = 1;
    NSMutableArray<NSString *> *summary = [NSMutableArray array];
    for (NSDictionary *c in cards) {
        NSArray *bars = sArr(c, @"bars");
        if (bars.count > maxBars) maxBars = bars.count;
        NSMutableArray<NSString *> *parts = [NSMutableArray array];
        for (NSDictionary *b in bars) [parts addObject:[NSString stringWithFormat:@"%@ %@", sStr(b, @"label"), sStr(b, @"text")]];
        NSString *desc = parts.count ? [parts componentsJoinedByString:@"，"] : sStr(c, @"note");
        [summary addObject:[NSString stringWithFormat:@"%@ %@", sStr(c, @"title"), desc]];
    }
    SinuoQuotaView *v = [[SinuoQuotaView alloc] initWithFrame:NSMakeRect(0, 0, kPanelWidth, maxBars >= 2 ? 62.0 : 48.0)];
    v.cards = cards;
    v.accessibilityElement = YES;
    v.accessibilityRole = NSAccessibilityStaticTextRole;
    v.accessibilityLabel = [summary componentsJoinedByString:@"；"];
    return v;
}

@end

// ============================================================
// 3. 分组标题 + 强调色开关（按模型路由）
//    原生 NSSwitch 在非 key 的 NSMenu 窗口中会退化为失焦灰，
//    因此基于 NSButton 保留完整 AXSwitch 语义并始终以系统强调色渲染开启态。
//    键盘方向键 + 回车/空格路径由「偏好、复制与更多 → 路由与入口」的原生菜单项提供。
// ============================================================

@interface SinuoSwitchButton : SinuoActionButton
@property (nonatomic, assign) BOOL on;
@end

@implementation SinuoSwitchButton

- (NSAccessibilityRole)accessibilityRole { return NSAccessibilityCheckBoxRole; }
- (NSAccessibilitySubrole)accessibilitySubrole { return NSAccessibilitySwitchSubrole; }
- (id)accessibilityValue { return @(self.on ? 1 : 0); }

- (NSRect)trackRect {
    CGFloat h = 15.0;
    return NSMakeRect(0.0, sAlignHalf((self.bounds.size.height - h) / 2.0), self.bounds.size.width, h);
}

- (void)drawFocusRingMask {
    NSRect track = [self trackRect];
    [[NSBezierPath bezierPathWithRoundedRect:track xRadius:track.size.height / 2.0 yRadius:track.size.height / 2.0] fill];
}

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;
    BOOL dark = sIsDark(self);
    NSRect track = [self trackRect];
    CGFloat radius = track.size.height / 2.0;
    CGFloat alpha = self.enabled ? 1.0 : 0.42;

    NSColor *trackFill = nil;
    if (self.on) {
        CGFloat activeAlpha = self.enabled ? (self.hovered ? 0.86 : 1.0) : 0.42;
        trackFill = [[NSColor controlAccentColor] colorWithAlphaComponent:activeAlpha];
    } else if (dark) {
        trackFill = [NSColor colorWithWhite:1.0 alpha:(self.hovered && self.enabled ? 0.24 : 0.16) * alpha];
    } else {
        trackFill = [NSColor colorWithWhite:0.0 alpha:(self.hovered && self.enabled ? 0.18 : 0.12) * alpha];
    }

    NSBezierPath *trackPath = [NSBezierPath bezierPathWithRoundedRect:track xRadius:radius yRadius:radius];
    [trackFill setFill];
    [trackPath fill];

    NSColor *stroke = [NSColor colorWithWhite:(dark ? 1.0 : 0.0) alpha:(self.on ? 0.07 : 0.08) * alpha];
    [stroke setStroke];
    NSBezierPath *borderPath = [NSBezierPath bezierPathWithRoundedRect:NSInsetRect(track, 0.25, 0.25)
                                                               xRadius:MAX(0.0, radius - 0.25)
                                                               yRadius:MAX(0.0, radius - 0.25)];
    borderPath.lineWidth = 0.5;
    [borderPath stroke];

    CGFloat inset = 1.5;
    CGFloat knobD = track.size.height - inset * 2.0;
    CGFloat knobX = self.on ? (NSMaxX(track) - inset - knobD) : (track.origin.x + inset);
    NSRect knobRect = NSMakeRect(knobX, track.origin.y + inset, knobD, knobD);
    NSBezierPath *knobPath = [NSBezierPath bezierPathWithOvalInRect:knobRect];

    [NSGraphicsContext saveGraphicsState];
    NSShadow *shadow = [[NSShadow alloc] init];
    shadow.shadowOffset = NSMakeSize(0.0, -0.7);
    shadow.shadowBlurRadius = 1.8;
    shadow.shadowColor = [NSColor colorWithWhite:0.0 alpha:(self.enabled ? 0.22 : 0.10)];
    [shadow set];
    [[NSColor colorWithWhite:1.0 alpha:(self.enabled ? 1.0 : 0.85)] setFill];
    [knobPath fill];
    [NSGraphicsContext restoreGraphicsState];
}

@end

@interface SinuoSectionHeaderView : NSView
@property (nonatomic, copy) NSString *title;
@property (nonatomic, copy) NSString *disabledNote;
@property (nonatomic, assign) BOOL showToggle;
@property (nonatomic, assign) BOOL toggleAvailable;
@property (nonatomic, assign) CGFloat switchX;
@property (nonatomic, strong) SinuoSwitchButton *toggleSwitch;
@end

@implementation SinuoSectionHeaderView

- (BOOL)isFlipped { return YES; }
- (void)resizeSubviewsWithOldSize:(NSSize)oldSize { (void)oldSize; [self layout]; }

- (void)layout {
    [super layout];
    if (self.toggleSwitch) {
        NSSize swSize = self.toggleSwitch.frame.size;
        CGFloat swX = self.bounds.size.width - kSidePad - swSize.width;
        self.toggleSwitch.frame = NSMakeRect(swX, sAlignHalf((self.bounds.size.height - swSize.height) / 2.0), swSize.width, swSize.height);
        self.switchX = swX;
    }
    [self setNeedsDisplay:YES];
}

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;
    NSDictionary *tAttrs = @{
        NSFontAttributeName: [NSFont systemFontOfSize:11.5 weight:NSFontWeightSemibold],
        NSForegroundColorAttributeName: [NSColor secondaryLabelColor],
    };
    NSSize ts = [self.title sizeWithAttributes:tAttrs];
    CGFloat titleY = sAlignHalf((self.bounds.size.height - ts.height) / 2.0);
    [self.title drawAtPoint:NSMakePoint(kSidePad + 2.0, titleY) withAttributes:tAttrs];

    if (self.disabledNote.length > 0) {
        NSDictionary *nAttrs = @{
            NSFontAttributeName: [NSFont systemFontOfSize:10.5 weight:NSFontWeightRegular],
            NSForegroundColorAttributeName: [NSColor tertiaryLabelColor],
        };
        NSString *note = [@"· " stringByAppendingString:self.disabledNote];
        NSSize ns = [note sizeWithAttributes:nAttrs];
        [note drawAtPoint:NSMakePoint(kSidePad + 8.0 + ts.width, sAlignHalf((self.bounds.size.height - ns.height) / 2.0)) withAttributes:nAttrs];
    }

    if (self.showToggle) {
        NSString *lbl = @"按模型路由";
        NSDictionary *lAttrs = @{
            NSFontAttributeName: [NSFont systemFontOfSize:11.0 weight:NSFontWeightRegular],
            NSForegroundColorAttributeName: self.toggleAvailable ? [NSColor secondaryLabelColor] : [NSColor disabledControlTextColor],
        };
        NSSize ls = [lbl sizeWithAttributes:lAttrs];
        [lbl drawAtPoint:NSMakePoint(self.switchX - ls.width - 6.0, sAlignHalf((self.bounds.size.height - ls.height) / 2.0)) withAttributes:lAttrs];
    }
}

+ (instancetype)viewWithSection:(NSDictionary *)sec {
    SinuoSectionHeaderView *v = [[SinuoSectionHeaderView alloc] initWithFrame:NSMakeRect(0, 0, kPanelWidth, 27.0)];
    v.title = sStr(sec, @"title");
    v.disabledNote = sStr(sec, @"disabled_note");
    v.showToggle = sBool(sec, @"show_toggle");
    v.toggleAvailable = sBool(sec, @"toggle_available");

    if (v.showToggle) {
        CGFloat swW = 26.0, swH = 22.0;
        CGFloat swX = kPanelWidth - kSidePad - swW;
        SinuoSwitchButton *sw = [[SinuoSwitchButton alloc] initWithFrame:NSMakeRect(swX, sAlignHalf((v.bounds.size.height - swH) / 2.0), swW, swH)];
        sw.on = sBool(sec, @"toggle_enabled");
        NSDictionary *act = sDict(sec, @"toggle_action");
        sw.enabled = v.toggleAvailable && act != nil;
        sw.accessibilityLabel = [NSString stringWithFormat:@"%@ 按模型路由", v.title];
        v.switchX = swX;

        if (act != nil) {
            sw.onPress = ^(SinuoActionButton *sender) { sTriggerAndClose(sender, act); };
        }
        v.toggleSwitch = sw;
        [v addSubview:sw];
    }
    [v layout];
    return v;
}

@end

// ============================================================
// 5. 独立入口行（运行态 B1 控制中心风胶囊分段滑块）
// ============================================================

@interface SinuoSegmentButton : SinuoActionButton
@property (nonatomic, copy) NSString *segmentTitle;
@property (nonatomic, assign) BOOL selected;
@property (nonatomic, assign) BOOL segmentDisabled;
@end

@implementation SinuoSegmentButton

- (NSAccessibilityRole)accessibilityRole { return NSAccessibilityRadioButtonRole; }
- (id)accessibilityValue { return @(self.selected ? 1 : 0); }

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;
    BOOL dark = sIsDark(self);
    NSRect rect = NSInsetRect(self.bounds, 0.25, 0.25);
    NSBezierPath *path = [NSBezierPath bezierPathWithRoundedRect:rect xRadius:5.5 yRadius:5.5];

    NSColor *fg = nil;
    if (self.selected) {
        if (!dark) {
            [NSGraphicsContext saveGraphicsState];
            NSShadow *shadow = [[NSShadow alloc] init];
            shadow.shadowOffset = NSMakeSize(0.0, -0.7);
            shadow.shadowBlurRadius = 2.2;
            shadow.shadowColor = [NSColor colorWithWhite:0.0 alpha:0.12];
            [shadow set];
            [[NSColor whiteColor] setFill];
            [path fill];
            [NSGraphicsContext restoreGraphicsState];
            [[NSColor colorWithWhite:0.0 alpha:0.05] setStroke];
        } else {
            [[NSColor colorWithWhite:1.0 alpha:0.19] setFill];
            [path fill];
            [[NSColor colorWithWhite:1.0 alpha:0.10] setStroke];
        }
        path.lineWidth = 0.5;
        [path stroke];
        fg = [NSColor labelColor];
    } else {
        if (self.hovered && self.enabled && !self.segmentDisabled) {
            [[NSColor colorWithWhite:(dark ? 1.0 : 0.0) alpha:(dark ? 0.08 : 0.045)] setFill];
            [path fill];
            fg = [NSColor labelColor];
        } else {
            fg = self.segmentDisabled ? [NSColor disabledControlTextColor] : [NSColor secondaryLabelColor];
        }
    }

    NSFont *font = [NSFont systemFontOfSize:11.0 weight:(self.selected ? NSFontWeightSemibold : NSFontWeightMedium)];
    NSDictionary *attrs = @{NSFontAttributeName: font, NSForegroundColorAttributeName: fg};
    NSSize ts = [self.segmentTitle sizeWithAttributes:attrs];
    [self.segmentTitle drawAtPoint:NSMakePoint(sAlignHalf((self.bounds.size.width - ts.width) / 2.0),
                                               sAlignHalf((self.bounds.size.height - ts.height) / 2.0))
                    withAttributes:attrs];
}

@end

@interface SinuoSegmentedControl : NSView
@property (nonatomic, strong) NSArray<SinuoSegmentButton *> *buttons;
@end

@implementation SinuoSegmentedControl

- (BOOL)isFlipped { return YES; }
- (NSAccessibilityRole)accessibilityRole { return NSAccessibilityRadioGroupRole; }

- (void)viewDidChangeEffectiveAppearance {
    [super viewDidChangeEffectiveAppearance];
    [self setNeedsDisplay:YES];
}

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;
    BOOL dark = sIsDark(self);
    NSRect rect = NSInsetRect(self.bounds, 0.25, 0.25);
    NSBezierPath *track = [NSBezierPath bezierPathWithRoundedRect:rect xRadius:7.0 yRadius:7.0];
    [sPillBG(dark) setFill];
    [track fill];
    [[NSColor colorWithWhite:(dark ? 1.0 : 0.0) alpha:(dark ? 0.06 : 0.045)] setStroke];
    track.lineWidth = 0.5;
    [track stroke];
}

+ (instancetype)controlWithSegments:(NSArray<NSDictionary *> *)segments label:(NSString *)a11yLabel {
    NSFont *measureFont = [NSFont systemFontOfSize:11.0 weight:NSFontWeightSemibold];
    CGFloat pad = 2.0, gap = 1.0, segH = 18.0, totalH = segH + pad * 2.0;
    CGFloat x = pad;
    NSMutableArray<SinuoSegmentButton *> *btns = [NSMutableArray arrayWithCapacity:segments.count];
    for (NSUInteger i = 0; i < segments.count; i++) {
        NSDictionary *seg = segments[i];
        NSString *title = sStr(seg, @"label");
        BOOL selected = sBool(seg, @"selected");
        BOOL disabled = sBool(seg, @"disabled");
        NSDictionary *act = sDict(seg, @"action");

        CGFloat w = MAX(42.0, ceil([title sizeWithAttributes:@{NSFontAttributeName: measureFont}].width) + 16.0);
        SinuoSegmentButton *btn = [[SinuoSegmentButton alloc] initWithFrame:NSMakeRect(x, pad, w, segH)];
        btn.segmentTitle = title;
        btn.selected = selected;
        btn.segmentDisabled = disabled && !selected;
        btn.enabled = !btn.segmentDisabled && (selected || act != nil);
        btn.accessibilityLabel = [NSString stringWithFormat:@"%@：%@", a11yLabel, title];
        if (!selected && !disabled && act != nil) {
            btn.onPress = ^(SinuoActionButton *sender) { sTriggerAndClose(sender, act); };
        }
        [btns addObject:btn];
        x += w + (i + 1 < segments.count ? gap : 0.0);
    }
    SinuoSegmentedControl *ctrl = [[SinuoSegmentedControl alloc] initWithFrame:NSMakeRect(0, 0, x + pad, totalH)];
    ctrl.accessibilityLabel = a11yLabel;
    ctrl.buttons = btns;
    for (SinuoSegmentButton *btn in btns) [ctrl addSubview:btn];
    return ctrl;
}

@end

@interface SinuoEntryView : NSView
@property (nonatomic, copy) NSString *title;
@property (nonatomic, copy) NSString *port;
@property (nonatomic, strong) NSView *trailingControl;
@end

@implementation SinuoEntryView

- (BOOL)isFlipped { return YES; }
- (void)resizeSubviewsWithOldSize:(NSSize)oldSize { (void)oldSize; [self layout]; }

- (void)layout {
    [super layout];
    if (self.trailingControl) {
        NSSize sz = self.trailingControl.frame.size;
        self.trailingControl.frame = NSMakeRect(self.bounds.size.width - kSidePad - sz.width, sAlignHalf((self.bounds.size.height - sz.height) / 2.0), sz.width, sz.height);
    }
    [self setNeedsDisplay:YES];
}

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;
    CGFloat h = self.bounds.size.height;
    NSImage *plug = sTintedIcon(@"plug", 13.0, [NSColor secondaryLabelColor]);
    if (plug) {
        [plug drawInRect:NSMakeRect(kSidePad + 5.5, sAlignHalf((h - 13.0) / 2.0), 13.0, 13.0)
                fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:1.0 respectFlipped:YES hints:nil];
    }
    NSDictionary *tAttrs = @{
        NSFontAttributeName: [NSFont systemFontOfSize:12.5 weight:NSFontWeightMedium],
        NSForegroundColorAttributeName: [NSColor labelColor],
    };
    NSSize ts = [self.title sizeWithAttributes:tAttrs];
    [self.title drawAtPoint:NSMakePoint(kSidePad + 26.0, sAlignHalf((h - ts.height) / 2.0)) withAttributes:tAttrs];
    CGFloat nextX = kSidePad + 26.0 + ts.width + 6.0;

    if (self.port.length > 0) {
        NSDictionary *pAttrs = @{
            NSFontAttributeName: [NSFont monospacedSystemFontOfSize:11.0 weight:NSFontWeightRegular],
            NSForegroundColorAttributeName: [NSColor tertiaryLabelColor],
        };
        NSSize ps = [self.port sizeWithAttributes:pAttrs];
        [self.port drawAtPoint:NSMakePoint(nextX, sAlignHalf((h - ps.height) / 2.0) + 0.5) withAttributes:pAttrs];
    }
}

+ (instancetype)viewWithEntry:(NSDictionary *)entry {
    SinuoEntryView *v = [[SinuoEntryView alloc] initWithFrame:NSMakeRect(0, 0, kPanelWidth, 31.0)];
    v.title = sStr(entry, @"title");
    v.port = sStr(entry, @"port");
    NSArray *segs = sArr(entry, @"segments");
    if (segs.count >= 2) {
        SinuoSegmentedControl *ctrl = [SinuoSegmentedControl controlWithSegments:segs
                                                                           label:[NSString stringWithFormat:@"%@ 模式切换", v.title]];
        v.trailingControl = ctrl;
        [v addSubview:ctrl];
    }
    [v layout];
    return v;
}

@end

// ============================================================
// 5.5 隐私保护模式行与按需展开原值卡片（原值仅在点击后读取，关闭菜单立即清空）
// ============================================================

@interface SinuoPrivacyModeView : NSView
@property (nonatomic, copy) NSString *title;
@property (nonatomic, copy) NSString *iconName;
@property (nonatomic, copy) NSString *tintKind;
@property (nonatomic, copy) NSString *statusNote;
@property (nonatomic, strong) NSView *trailingControl;
@end

@implementation SinuoPrivacyModeView

- (BOOL)isFlipped { return YES; }
- (void)resizeSubviewsWithOldSize:(NSSize)oldSize { (void)oldSize; [self layout]; }

- (void)layout {
    [super layout];
    if (self.trailingControl) {
        NSSize sz = self.trailingControl.frame.size;
        self.trailingControl.frame = NSMakeRect(self.bounds.size.width - kSidePad - sz.width, sAlignHalf((self.bounds.size.height - sz.height) / 2.0), sz.width, sz.height);
    }
    [self setNeedsDisplay:YES];
}

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;
    BOOL dark = sIsDark(self);
    CGFloat h = self.bounds.size.height;
    NSImage *badge = sBadgeGlyphIcon(self.iconName.length ? self.iconName : @"shield-check", self.tintKind, dark);
    if (badge) {
        [badge drawInRect:NSMakeRect(kSidePad + 2.0, sAlignHalf((h - 20.0) / 2.0), 20.0, 20.0)
                 fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:1.0 respectFlipped:YES hints:nil];
    }
    NSDictionary *tAttrs = @{
        NSFontAttributeName: [NSFont systemFontOfSize:12.5 weight:NSFontWeightMedium],
        NSForegroundColorAttributeName: [NSColor labelColor],
    };
    NSSize ts = [self.title sizeWithAttributes:tAttrs];
    CGFloat titleX = kSidePad + 28.0;
    [self.title drawAtPoint:NSMakePoint(titleX, sAlignHalf((h - ts.height) / 2.0)) withAttributes:tAttrs];

    if (self.statusNote.length > 0) {
        NSDictionary *nAttrs = @{
            NSFontAttributeName: [NSFont systemFontOfSize:10.0 weight:NSFontWeightSemibold],
            NSForegroundColorAttributeName: sAmberColor(dark),
        };
        NSSize ns = [self.statusNote sizeWithAttributes:nAttrs];
        CGFloat pillW = ceil(ns.width) + 10.0;
        CGFloat pillH = 16.0;
        NSRect pillRect = NSMakeRect(titleX + ts.width + 6.0, sAlignHalf((h - pillH) / 2.0), pillW, pillH);
        [sAmberSoftColor(dark) setFill];
        [[NSBezierPath bezierPathWithRoundedRect:pillRect xRadius:5.0 yRadius:5.0] fill];
        [self.statusNote drawAtPoint:NSMakePoint(pillRect.origin.x + sAlignHalf((pillW - ns.width) / 2.0),
                                                 pillRect.origin.y + sAlignHalf((pillH - ns.height) / 2.0))
                      withAttributes:nAttrs];
    }
}

+ (instancetype)viewWithPrivacy:(NSDictionary *)privacy {
    SinuoPrivacyModeView *v = [[SinuoPrivacyModeView alloc] initWithFrame:NSMakeRect(0, 0, kPanelWidth, 31.0)];
    v.title = sStr(privacy, @"title");
    v.iconName = sStr(privacy, @"icon");
    v.tintKind = sStr(privacy, @"tint");
    v.statusNote = sStr(privacy, @"status_note");
    NSArray *segs = sArr(privacy, @"segments");
    if (segs.count >= 2) {
        SinuoSegmentedControl *ctrl = [SinuoSegmentedControl controlWithSegments:segs label:@"隐私保护模式切换"];
        v.trailingControl = ctrl;
        [v addSubview:ctrl];
    }
    [v layout];
    return v;
}

@end

@interface SinuoPrivacyRevealView : NSView
@property (nonatomic, copy) NSString *token;
@property (nonatomic, copy) NSString *entryID;
@property (nonatomic, copy) NSString *maskedValue;
@property (nonatomic, copy) NSString *revealedValue;
@property (nonatomic, copy) NSString *revealError;
@property (nonatomic, assign) BOOL revealed;
@property (nonatomic, strong) SinuoPillButton *revealBtn;
@property (nonatomic, strong) SinuoPillButton *valueCopyBtn;
@property (nonatomic, strong) SinuoPillButton *hideBtn;
- (void)clearRevealedValue;
@end

static void sRegisterRevealView(SinuoPrivacyRevealView *view) {
    if (!view) return;
    if (!gActiveRevealViews) gActiveRevealViews = [NSPointerArray weakObjectsPointerArray];
    [gActiveRevealViews addPointer:(__bridge void *)view];
}

static void sClearAllRevealedPrivacyValues(void) {
    if (!gActiveRevealViews) return;
    [gActiveRevealViews compact];
    for (NSUInteger i = 0; i < gActiveRevealViews.count; i++) {
        id obj = [gActiveRevealViews pointerAtIndex:i];
        if ([obj isKindOfClass:[SinuoPrivacyRevealView class]]) {
            [(SinuoPrivacyRevealView *)obj clearRevealedValue];
        }
    }
}

@implementation SinuoPrivacyRevealView

- (BOOL)isFlipped { return YES; }
- (void)resizeSubviewsWithOldSize:(NSSize)oldSize { (void)oldSize; [self layout]; }

- (void)updateControls {
    self.revealBtn.hidden = self.revealed;
    self.revealBtn.hovered = NO;
    self.valueCopyBtn.hidden = !self.revealed;
    self.valueCopyBtn.hovered = NO;
    self.hideBtn.hidden = !self.revealed;
    self.hideBtn.hovered = NO;
    [self layout];
    [self setNeedsDisplay:YES];
}

- (void)clearRevealedValue {
    self.revealedValue = nil;
    self.revealError = nil;
    self.revealed = NO;
    self.toolTip = nil;
    self.valueCopyBtn.pillText = @"复制";
    self.valueCopyBtn.iconName = @"copy";
    self.valueCopyBtn.greenFeedback = NO;
    [self updateControls];
}

- (void)layout {
    [super layout];
    CGFloat rightEdge = self.bounds.size.width - 18.0;
    CGFloat btnY = 8.0, btnH = 19.0;
    if (self.revealBtn) {
        CGFloat w = 62.0;
        self.revealBtn.frame = NSMakeRect(rightEdge - w, btnY, w, btnH);
    }
    if (self.hideBtn && self.valueCopyBtn) {
        CGFloat hideW = 40.0, copyW = 54.0, gap = 4.0;
        self.hideBtn.frame = NSMakeRect(rightEdge - hideW, btnY, hideW, btnH);
        self.valueCopyBtn.frame = NSMakeRect(rightEdge - hideW - gap - copyW, btnY, copyW, btnH);
    }
    [self setNeedsDisplay:YES];
}

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;
    BOOL dark = sIsDark(self);
    NSRect cardRect = NSMakeRect(10.0, 3.0, MAX(120.0, self.bounds.size.width - 20.0), MAX(40.0, self.bounds.size.height - 6.0));
    sDrawTileCard(cardRect, 8.0, dark, NO, nil, nil);

    NSString *header = self.revealed ? @"内存原值" : (self.revealError.length > 0 ? @"读取失败" : @"掩码预览");
    NSColor *headerColor = self.revealed
        ? [NSColor controlAccentColor]
        : (self.revealError.length > 0 ? sRedColor(dark) : [NSColor secondaryLabelColor]);
    [header drawAtPoint:NSMakePoint(18.0, 10.5) withAttributes:@{
        NSFontAttributeName: [NSFont systemFontOfSize:10.5 weight:(self.revealed || self.revealError.length > 0 ? NSFontWeightSemibold : NSFontWeightMedium)],
        NSForegroundColorAttributeName: headerColor,
    }];

    NSString *body = nil;
    NSColor *bodyColor = nil;
    if (self.revealed) {
        NSString *sanitized = [[self.revealedValue stringByReplacingOccurrencesOfString:@"\r\n" withString:@" ↵ "]
            stringByReplacingOccurrencesOfString:@"\n" withString:@" ↵ "];
        body = sanitized.length > 0 ? sanitized : @"（空值）";
        bodyColor = [NSColor labelColor];
    } else if (self.revealError.length > 0) {
        body = self.revealError;
        bodyColor = sRedColor(dark);
    } else {
        body = self.maskedValue.length > 0 ? self.maskedValue : @"••••••••";
        bodyColor = [NSColor secondaryLabelColor];
    }

    NSMutableParagraphStyle *ps = [[NSMutableParagraphStyle alloc] init];
    ps.lineBreakMode = NSLineBreakByCharWrapping;
    NSDictionary *bAttrs = @{
        NSFontAttributeName: [NSFont monospacedSystemFontOfSize:11.0 weight:NSFontWeightRegular],
        NSForegroundColorAttributeName: bodyColor,
        NSParagraphStyleAttributeName: ps,
    };
    NSRect textRect = NSMakeRect(18.0, 31.0, MAX(80.0, self.bounds.size.width - 36.0), 28.0);
    [body drawWithRect:textRect options:(NSStringDrawingUsesLineFragmentOrigin | NSStringDrawingTruncatesLastVisibleLine) attributes:bAttrs context:nil];
}

+ (instancetype)viewWithToken:(NSString *)token entryID:(NSString *)entryID masked:(NSString *)masked {
    SinuoPrivacyRevealView *v = [[SinuoPrivacyRevealView alloc] initWithFrame:NSMakeRect(0, 0, 296.0, 66.0)];
    v.token = token;
    v.entryID = entryID;
    v.maskedValue = masked;

    SinuoPillButton *revealBtn = [[SinuoPillButton alloc] initWithFrame:NSZeroRect];
    revealBtn.pillText = @"查看原值";
    revealBtn.accessibilityLabel = @"按需查看内存中的隐私原值";
    __weak SinuoPrivacyRevealView *weakSelf = v;
    revealBtn.onPress = ^(SinuoActionButton *sender) {
        (void)sender;
        SinuoPrivacyRevealView *strong = weakSelf;
        if (!strong) return;
        const char *tokUTF8 = [strong.token UTF8String];
        const char *idUTF8 = [strong.entryID UTF8String];
        if (tokUTF8 == NULL || idUTF8 == NULL) return;
        char *tokDup = strdup(tokUTF8);
        char *idDup = strdup(idUTF8);
        char *resp = goTrayPanelRevealPrivacyValue(tokDup, idDup);
        free(tokDup);
        free(idDup);
        if (resp == NULL) {
            strong.revealError = @"原值读取失败";
            strong.revealed = NO;
            [strong updateControls];
            return;
        }
        NSData *data = [NSData dataWithBytes:resp length:strlen(resp)];
        memset(resp, 0, strlen(resp));
        free(resp);
        id parsed = data ? [NSJSONSerialization JSONObjectWithData:data options:0 error:nil] : nil;
        if (![parsed isKindOfClass:[NSDictionary class]]) {
            strong.revealError = @"原值解析失败";
            strong.revealed = NO;
            [strong updateControls];
            return;
        }
        NSString *errText = sStr((NSDictionary *)parsed, @"error");
        if (errText.length > 0) {
            strong.revealError = errText;
            strong.revealedValue = nil;
            strong.revealed = NO;
            strong.toolTip = nil;
        } else {
            strong.revealError = nil;
            strong.revealedValue = sStr((NSDictionary *)parsed, @"value");
            strong.revealed = YES;
            strong.toolTip = strong.revealedValue;
        }
        [strong updateControls];
    };

    SinuoPillButton *copyBtn = [[SinuoPillButton alloc] initWithFrame:NSZeroRect];
    copyBtn.pillText = @"复制";
    copyBtn.iconName = @"copy";
    copyBtn.accessibilityLabel = @"复制隐私原值";
    __weak SinuoPillButton *weakCopy = copyBtn;
    copyBtn.onPress = ^(SinuoActionButton *sender) {
        SinuoPrivacyRevealView *strong = weakSelf;
        if (!strong || !strong.revealed) return;
        const char *tokUTF8 = [strong.token UTF8String];
        const char *idUTF8 = [strong.entryID UTF8String];
        if (tokUTF8 == NULL || idUTF8 == NULL) return;
        char *tokDup = strdup(tokUTF8);
        char *idDup = strdup(idUTF8);
        // 每次复制都经 Go 侧重新校验当前内存字典中的条目有效性，不直接复制视图旧缓存。
        char *resp = goTrayPanelCopyPrivacyValue(tokDup, idDup);
        free(tokDup);
        free(idDup);
        if (resp == NULL) {
            strong.revealedValue = nil;
            strong.revealed = NO;
            strong.toolTip = nil;
            strong.revealError = @"原值复制失败";
            [strong updateControls];
            return;
        }
        NSData *data = [NSData dataWithBytes:resp length:strlen(resp)];
        memset(resp, 0, strlen(resp));
        free(resp);
        id parsed = data ? [NSJSONSerialization JSONObjectWithData:data options:0 error:nil] : nil;
        if (![parsed isKindOfClass:[NSDictionary class]]) {
            strong.revealedValue = nil;
            strong.revealed = NO;
            strong.toolTip = nil;
            strong.revealError = @"原值复制失败";
            [strong updateControls];
            return;
        }
        if (sBool((NSDictionary *)parsed, @"copy_failed")) {
            NSMenu *menu = sender.enclosingMenuItem.menu;
            if (menu) [menu cancelTracking];
            return;
        }
        NSString *errText = sStr((NSDictionary *)parsed, @"error");
        if (errText.length > 0 || !sBool((NSDictionary *)parsed, @"ok")) {
            strong.revealedValue = nil;
            strong.revealed = NO;
            strong.toolTip = nil;
            strong.revealError = errText.length > 0 ? errText : @"这条映射已失效，请刷新字典";
            [strong updateControls];
            return;
        }
        SinuoPillButton *b = weakCopy;
        if (!b) return;
        b.pillText = @"已复制";
        b.iconName = @"";
        b.greenFeedback = YES;
        [b setNeedsDisplay:YES];
        dispatch_after(dispatch_time(DISPATCH_TIME_NOW, (int64_t)(1.1 * NSEC_PER_SEC)), dispatch_get_main_queue(), ^{
            if (!weakCopy) return;
            weakCopy.pillText = @"复制";
            weakCopy.iconName = @"copy";
            weakCopy.greenFeedback = NO;
            [weakCopy setNeedsDisplay:YES];
        });
    };

    SinuoPillButton *hideBtn = [[SinuoPillButton alloc] initWithFrame:NSZeroRect];
    hideBtn.pillText = @"收起";
    hideBtn.accessibilityLabel = @"收起隐私原值";
    hideBtn.onPress = ^(SinuoActionButton *sender) {
        (void)sender;
        [weakSelf clearRevealedValue];
    };

    v.revealBtn = revealBtn;
    v.valueCopyBtn = copyBtn;
    v.hideBtn = hideBtn;
    [v addSubview:revealBtn];
    [v addSubview:copyBtn];
    [v addSubview:hideBtn];
    [v updateControls];
    sRegisterRevealView(v);
    return v;
}

@end

// ============================================================
// 6. 底部 4 格动作坞（运行态：请求 / 日志 / 主窗口 / 退出）
//    均继承原生 NSButton（AXButton 语义），⌘O / ⌘Q 由原生 NSMenuItem 快捷键承载
// ============================================================

@interface SinuoDockButton : SinuoActionButton
@property (nonatomic, copy) NSString *iconName;
@property (nonatomic, copy) NSString *labelText;
@property (nonatomic, assign) BOOL destructive;
@end

@implementation SinuoDockButton

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;
    BOOL dark = sIsDark(self);
    NSRect rect = NSInsetRect(self.bounds, 0.5, 0.75);

    NSColor *customBG = nil;
    NSColor *customBorder = nil;
    NSColor *fg = nil;
    if (self.destructive && self.hovered) {
        customBG = sRedSoftColor(dark);
        customBorder = [NSColor clearColor];
        fg = sRedColor(dark);
    } else {
        fg = self.hovered ? [NSColor labelColor] : [NSColor secondaryLabelColor];
    }
    sDrawTileCard(rect, 9.0, dark, self.hovered, customBG, customBorder);

    NSImage *ic = sTintedIcon(self.iconName, 14.0, fg);
    if (ic) {
        [ic drawInRect:NSMakeRect(sAlignHalf((self.bounds.size.width - 14.0) / 2.0), 6.5, 14.0, 14.0)
              fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:1.0 respectFlipped:YES hints:nil];
    }

    NSDictionary *attrs = @{
        NSFontAttributeName: [NSFont systemFontOfSize:10.5 weight:NSFontWeightMedium],
        NSForegroundColorAttributeName: fg,
    };
    NSSize ts = [self.labelText sizeWithAttributes:attrs];
    [self.labelText drawAtPoint:NSMakePoint(sAlignHalf((self.bounds.size.width - ts.width) / 2.0), 23.0) withAttributes:attrs];
}

@end

@interface SinuoDockView : NSView
@property (nonatomic, strong) NSArray<SinuoDockButton *> *dockButtons;
@end

@implementation SinuoDockView

- (BOOL)isFlipped { return YES; }
- (void)resizeSubviewsWithOldSize:(NSSize)oldSize { (void)oldSize; [self layout]; }

- (void)layout {
    [super layout];
    NSUInteger n = self.dockButtons.count;
    if (n == 0) return;
    CGFloat innerW = MAX(180.0, self.bounds.size.width - kSidePad * 2.0);
    CGFloat gap = 5.0;
    CGFloat btnW = floor((innerW - gap * (n - 1)) / n);
    for (NSUInteger i = 0; i < n; i++) {
        CGFloat x = kSidePad + i * (btnW + gap);
        CGFloat w = (i == n - 1) ? (innerW - i * (btnW + gap)) : btnW;
        self.dockButtons[i].frame = NSMakeRect(x, 2.0, w, 39.0);
    }
}

+ (instancetype)viewWithWaiting:(BOOL)waiting {
    SinuoDockView *v = [[SinuoDockView alloc] initWithFrame:NSMakeRect(0, 0, kPanelWidth, 44.0)];
    NSString *shortQuit = waiting ? @"退出中…" : @"退出";
    NSArray<NSDictionary *> *specs = @[
        @{@"icon": @"waypoints", @"label": @"请求", @"tip": @"打开请求追踪", @"a11y": @"打开请求追踪", @"act": @{@"Kind": @"navigate", @"Target": @"requests"}},
        @{@"icon": @"scroll-text", @"label": @"日志", @"tip": @"打开日志", @"a11y": @"打开日志", @"act": @{@"Kind": @"navigate", @"Target": @"logs"}},
        @{@"icon": @"brand", @"label": @"主窗口", @"tip": @"打开 Sinuo (⌘O)", @"a11y": @"打开 Sinuo，快捷键 Command O", @"act": @{@"Kind": @"navigate", @"Target": @""}},
        @{@"icon": @"power", @"label": shortQuit, @"tip": @"退出 Sinuo (⌘Q)", @"a11y": @"退出 Sinuo，快捷键 Command Q", @"danger": @YES, @"act": @{@"Kind": @"quit"}},
    ];

    NSMutableArray<SinuoDockButton *> *buttons = [NSMutableArray arrayWithCapacity:specs.count];
    for (NSDictionary *sp in specs) {
        SinuoDockButton *btn = [[SinuoDockButton alloc] initWithFrame:NSZeroRect];
        btn.iconName = sp[@"icon"];
        btn.labelText = sp[@"label"];
        btn.destructive = [sp[@"danger"] boolValue];
        btn.toolTip = sp[@"tip"];
        btn.accessibilityLabel = sp[@"a11y"];
        NSDictionary *act = sp[@"act"];
        btn.onPress = ^(SinuoActionButton *sender) { sTriggerAndClose(sender, act); };
        [buttons addObject:btn];
        [v addSubview:btn];
    }
    v.dockButtons = buttons;
    [v layout];
    return v;
}

@end

// ============================================================
// 原生子菜单与右对齐路由行构建器
// ============================================================

@interface SinuoPortTagCell : NSTextAttachmentCell
@property (nonatomic, copy) NSString *portText;
@property (nonatomic, strong) NSFont *portFont;
@property (nonatomic, assign) BOOL itemDisabled;
@property (nonatomic, weak) NSMenuItem *menuItem;
@property (nonatomic, assign) CGFloat leadingGap;
@property (nonatomic, assign) CGFloat lineHeight;
@property (nonatomic, assign) CGFloat mainCapHeight;
@property (nonatomic, assign) CGFloat mainDescender;
@end

@implementation SinuoPortTagCell

- (NSSize)measurePort {
    if (self.portText.length == 0 || !self.portFont) return NSZeroSize;
    return [self.portText sizeWithAttributes:@{NSFontAttributeName: self.portFont}];
}

- (NSSize)cellSize {
    NSSize ps = [self measurePort];
    CGFloat w = ps.width > 0.0 ? self.leadingGap + ceil(ps.width) : 0.0;
    CGFloat h = self.lineHeight > 0.0 ? self.lineHeight : 16.0;
    return NSMakeSize(MAX(1.0, w), h);
}

- (NSPoint)cellBaselineOffset {
    return NSMakePoint(0.0, self.mainDescender);
}

- (BOOL)wantsToTrackMouse { return NO; }

- (void)drawWithFrame:(NSRect)frame inView:(NSView *)view {
    (void)view;
    if (self.portText.length == 0 || !self.portFont) return;
    BOOL highlighted = self.menuItem.highlighted;
    NSSize ps = [self measurePort];
    CGFloat baselineY = NSMaxY(frame) + self.mainDescender;
    CGFloat opticalCenterY = baselineY - self.mainCapHeight / 2.0;
    CGFloat textY = sAlignHalf(opticalCenterY - ps.height / 2.0);
    NSColor *color = highlighted
        ? [[NSColor selectedMenuItemTextColor] colorWithAlphaComponent:0.80]
        : (self.itemDisabled ? [NSColor disabledControlTextColor] : [NSColor tertiaryLabelColor]);
    [self.portText drawAtPoint:NSMakePoint(frame.origin.x + self.leadingGap, textY) withAttributes:@{
        NSFontAttributeName: self.portFont,
        NSForegroundColorAttributeName: color,
    }];
}

@end

@interface SinuoRouteValueCell : NSTextAttachmentCell
@property (nonatomic, copy) NSString *modeText;
@property (nonatomic, strong) NSFont *modeFont;
@property (nonatomic, copy) NSString *valueText;
@property (nonatomic, strong) NSFont *valueFont;
@property (nonatomic, copy) NSString *valueTone;
@property (nonatomic, assign) BOOL usePill;
@property (nonatomic, assign) BOOL itemDisabled;
@property (nonatomic, weak) NSMenuItem *menuItem;
@property (nonatomic, assign) CGFloat trailingSpace;
@property (nonatomic, assign) CGFloat lineHeight;
@property (nonatomic, assign) CGFloat mainCapHeight;
@property (nonatomic, assign) CGFloat mainDescender;
@end

@implementation SinuoRouteValueCell

- (BOOL)drawsPill {
    return self.usePill && self.valueText.length > 0;
}

- (NSSize)measureMode {
    if (self.modeText.length == 0 || !self.modeFont) return NSZeroSize;
    return [self.modeText sizeWithAttributes:@{NSFontAttributeName: self.modeFont}];
}

- (NSSize)measureValue {
    if (self.valueText.length == 0 || !self.valueFont) return NSZeroSize;
    return [self.valueText sizeWithAttributes:@{NSFontAttributeName: self.valueFont}];
}

- (CGFloat)pillHeightForValueSize:(NSSize)vs {
    return MAX(kRoutePillHeight, ceil(vs.height) + 2.5);
}

- (CGFloat)totalWidth {
    NSSize ms = [self measureMode];
    NSSize vs = [self measureValue];
    CGFloat modeW = ms.width > 0.0 ? ceil(ms.width) : 0.0;
    CGFloat valW = vs.width > 0.0 ? ceil(vs.width) : 0.0;
    BOOL pill = [self drawsPill];
    CGFloat pillW = pill ? (valW + kRoutePillPadX * 2.0) : valW;
    CGFloat gap = (modeW > 0.0 && pillW > 0.0) ? (pill ? 5.0 : 6.0) : 0.0;
    return modeW + gap + pillW;
}

// 严格保持原生 13pt 菜单行的自然高度与基线，避免撑偏 macOS 原生级联箭头位置。
- (NSSize)cellSize {
    CGFloat w = [self totalWidth];
    CGFloat h = self.lineHeight > 0.0 ? self.lineHeight : 16.0;
    return NSMakeSize(MAX(1.0, ceil(w) - self.trailingSpace), h);
}

- (NSPoint)cellBaselineOffset {
    return NSMakePoint(0.0, self.mainDescender);
}

- (BOOL)wantsToTrackMouse { return NO; }

- (void)drawWithFrame:(NSRect)frame inView:(NSView *)view {
    BOOL dark = sIsDark(view);
    BOOL highlighted = self.menuItem.highlighted;
    BOOL pill = [self drawsPill];

    NSSize ms = [self measureMode];
    NSSize vs = [self measureValue];
    CGFloat modeW = ms.width > 0.0 ? ceil(ms.width) : 0.0;
    CGFloat valW = vs.width > 0.0 ? ceil(vs.width) : 0.0;
    CGFloat pillW = pill ? (valW + kRoutePillPadX * 2.0) : valW;
    CGFloat gap = (modeW > 0.0 && pillW > 0.0) ? (pill ? 5.0 : 6.0) : 0.0;
    CGFloat totalW = modeW + gap + pillW;

    CGFloat rightEdge = NSMaxX(frame) + self.trailingSpace;
    CGFloat startX = rightEdge - totalW;
    CGFloat baselineY = NSMaxY(frame) + self.mainDescender;
    CGFloat opticalCenterY = baselineY - self.mainCapHeight / 2.0;

    if (self.modeText.length > 0 && self.modeFont) {
        NSColor *modeColor = highlighted
            ? [[NSColor selectedMenuItemTextColor] colorWithAlphaComponent:0.84]
            : (self.itemDisabled ? [NSColor disabledControlTextColor] : [NSColor tertiaryLabelColor]);
        CGFloat modeY = sAlignHalf(opticalCenterY - ms.height / 2.0);
        [self.modeText drawAtPoint:NSMakePoint(startX, modeY) withAttributes:@{
            NSFontAttributeName: self.modeFont,
            NSForegroundColorAttributeName: modeColor,
        }];
    }

    if (self.valueText.length > 0 && self.valueFont) {
        BOOL warning = [self.valueTone isEqualToString:@"warn"];
        BOOL fixed = [self.valueTone isEqualToString:@"fixed"];
        CGFloat valStartX = startX + modeW + gap;

        if (pill) {
            CGFloat pillH = [self pillHeightForValueSize:vs];
            NSRect pillRect = NSMakeRect(valStartX, sAlignHalf(opticalCenterY - pillH / 2.0), pillW, pillH);
            NSColor *pillBG = nil;
            NSColor *pillFG = nil;
            if (highlighted) {
                pillBG = [NSColor colorWithWhite:1.0 alpha:0.22];
                pillFG = [NSColor selectedMenuItemTextColor];
            } else if (warning) {
                pillBG = sAmberSoftColor(dark);
                pillFG = sAmberColor(dark);
            } else if (fixed) {
                pillBG = sIndigoSoftColor(dark);
                pillFG = sIndigoColor(dark);
            } else {
                pillBG = sRoutePillBG(dark);
                pillFG = self.itemDisabled ? [NSColor disabledControlTextColor] : sRoutePillDefaultFG(dark);
            }
            [pillBG setFill];
            [[NSBezierPath bezierPathWithRoundedRect:pillRect xRadius:kRoutePillRadius yRadius:kRoutePillRadius] fill];

            CGFloat textX = pillRect.origin.x + sAlignHalf((pillRect.size.width - vs.width) / 2.0);
            CGFloat textY = pillRect.origin.y + sAlignHalf((pillRect.size.height - vs.height) / 2.0);
            [self.valueText drawAtPoint:NSMakePoint(textX, textY) withAttributes:@{
                NSFontAttributeName: self.valueFont,
                NSForegroundColorAttributeName: pillFG,
            }];
        } else {
            NSColor *valFG = highlighted
                ? [NSColor selectedMenuItemTextColor]
                : (warning ? sAmberColor(dark)
                           : (fixed ? sIndigoColor(dark)
                                    : (self.itemDisabled ? [NSColor disabledControlTextColor] : [NSColor secondaryLabelColor])));
            CGFloat textY = sAlignHalf(opticalCenterY - vs.height / 2.0);
            [self.valueText drawAtPoint:NSMakePoint(valStartX, textY) withAttributes:@{
                NSFontAttributeName: self.valueFont,
                NSForegroundColorAttributeName: valFG,
            }];
        }
    }
}

@end

static NSMenu *sBuildSubmenu(NSArray<NSDictionary *> *items, BOOL dark) {
    NSMenu *sub = [[NSMenu alloc] initWithTitle:@""];
    sub.autoenablesItems = NO;

    for (NSDictionary *spec in items) {
        if (sBool(spec, @"separator")) {
            [sub addItem:[NSMenuItem separatorItem]];
            continue;
        }
        NSString *secHdr = sStr(spec, @"section_header");
        if (secHdr.length > 0) {
            [sub addItem:sMakeSectionHeaderItem(secHdr)];
            continue;
        }
        NSString *revealToken = sStr(spec, @"reveal_token");
        NSString *revealEntryID = sStr(spec, @"reveal_entry_id");
        if (revealToken.length > 0 && revealEntryID.length > 0) {
            SinuoPrivacyRevealView *rv = [SinuoPrivacyRevealView viewWithToken:revealToken
                                                                       entryID:revealEntryID
                                                                        masked:sStr(spec, @"reveal_masked")];
            rv.autoresizingMask = NSViewWidthSizable;
            NSMenuItem *revealItem = [[NSMenuItem alloc] initWithTitle:@"" action:nil keyEquivalent:@""];
            revealItem.enabled = YES;
            revealItem.view = rv;
            [sub addItem:revealItem];
            continue;
        }
        NSString *title = sStr(spec, @"title"), *subtitle = sStr(spec, @"subtitle"), *subTone = sStr(spec, @"sub_tone");
        NSString *badge = sStr(spec, @"badge"), *iconName = sStr(spec, @"icon"), *keyEq = sStr(spec, @"key_equivalent");
        BOOL checked = sBool(spec, @"checked"), disabled = sBool(spec, @"disabled");
        NSDictionary *act = sDict(spec, @"action");
        NSArray *children = sArr(spec, @"children");

        NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:title action:nil keyEquivalent:keyEq];
        if (keyEq.length > 0) item.keyEquivalentModifierMask = NSEventModifierFlagCommand;
        item.enabled = !disabled;
        item.state = checked ? NSControlStateValueOn : NSControlStateValueOff;

        if (subtitle.length > 0) {
            if ([item respondsToSelector:@selector(setSubtitle:)]) {
                sSetMenuItemSubtitle(item, subtitle);
            } else {
                NSMutableAttributedString *attr = [[NSMutableAttributedString alloc] initWithString:title attributes:@{
                    NSFontAttributeName: [NSFont menuFontOfSize:13.0],
                    NSForegroundColorAttributeName: disabled ? [NSColor disabledControlTextColor] : [NSColor labelColor],
                }];
                NSColor *sc = [subTone isEqualToString:@"warn"] ? sAmberColor(dark)
                    : ([subTone isEqualToString:@"danger"] ? sRedColor(dark) : [NSColor secondaryLabelColor]);
                [attr appendAttributedString:[[NSAttributedString alloc] initWithString:[@"  " stringByAppendingString:subtitle] attributes:@{
                    NSFontAttributeName: [NSFont monospacedDigitSystemFontOfSize:12.0 weight:NSFontWeightRegular],
                    NSForegroundColorAttributeName: sc,
                }]];
                item.attributedTitle = attr;
            }
        }
        if (badge.length > 0) sSetMenuItemBadge(item, badge);
        if (iconName.length > 0) {
            item.image = sTemplateIcon(iconName, 16.0);
            sApplyMenuItemVisibility(item);
        }
        if (children.count > 0) item.submenu = sBuildSubmenu(children, dark);
        else if (!disabled && act != nil) sAttachActionToMenuItem(item, act);
        [sub addItem:item];
    }
    return sub;
}

static NSMenuItem *sBuildRouteMenuItem(NSDictionary *row, BOOL dark, CGFloat badgeColumnWidth, BOOL usePill) {
    NSString *name = sStr(row, @"name"), *port = sStr(row, @"port"), *mode = sStr(row, @"mode"), *value = sStr(row, @"value");
    NSString *valueTone = sStr(row, @"value_tone"), *badge = sStr(row, @"badge");
    NSString *iconName = sStr(row, @"icon"), *tint = sStr(row, @"tint");
    BOOL disabled = sBool(row, @"disabled");
    NSDictionary *act = sDict(row, @"action");
    NSArray *subItems = sArr(row, @"sub_items");
    BOOL cascade = subItems.count > 0;

    NSString *lineName = sMenuLine(name);
    NSString *linePort = sMenuLine(port);
    NSString *fullName = linePort.length > 0 ? [NSString stringWithFormat:@"%@ %@", name, port] : name;

    NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:fullName action:nil keyEquivalent:@""];
    item.enabled = !disabled;
    item.image = sBadgeGlyphIcon(iconName, tint, dark);
    sApplyMenuItemVisibility(item);

    NSFont *mainFont = [NSFont systemFontOfSize:13.0 weight:NSFontWeightRegular];
    NSFont *portFont = [NSFont monospacedSystemFontOfSize:11.0 weight:NSFontWeightRegular];
    NSFont *modeFont = [NSFont systemFontOfSize:11.5 weight:NSFontWeightRegular];
    BOOL warning = [valueTone isEqualToString:@"warn"];
    BOOL fixed = [valueTone isEqualToString:@"fixed"];
    BOOL pill = usePill && value.length > 0;
    NSFont *valFont = pill
        ? [NSFont monospacedDigitSystemFontOfSize:11.5 weight:(warning ? NSFontWeightSemibold : NSFontWeightMedium)]
        : [NSFont monospacedDigitSystemFontOfSize:12.0 weight:(fixed || warning ? NSFontWeightMedium : NSFontWeightRegular)];

    // 给原生菜单图标、勾选栏、级联箭头和边距留出空间。
    CGFloat tabLoc = kPanelWidth - 94.0 - badgeColumnWidth;
    // 在右列胶囊与原生级联箭头之间保留约 8pt 间距（与 B1 Demo 比例一致），AppKit 仍按制表位计算菜单宽度。
    CGFloat trailingSpace = (cascade || (pill && badge.length == 0)) ? 18.5 + badgeColumnWidth : 0.0;
    CGFloat columnGap = 12.0;
    NSString *displayMode = sMenuLine(mode);
    NSString *displayValue = sMenuLine(value);
    CGFloat lineNameWidth = ceil([lineName sizeWithAttributes:@{NSFontAttributeName: mainFont}].width);
    CGFloat minNameWidth = MIN(96.0, lineNameWidth);
    CGFloat modeWidth = displayMode.length > 0 ? ceil([displayMode sizeWithAttributes:@{NSFontAttributeName: modeFont}].width) : 0.0;
    CGFloat modeGap = (displayMode.length > 0 && displayValue.length > 0) ? (pill ? 5.0 : 6.0) : 0.0;
    CGFloat pillPadTotal = pill ? kRoutePillPadX * 2.0 : 0.0;
    NSDictionary *valueAttributes = @{NSFontAttributeName: valFont};
    CGFloat columnsWidth = tabLoc + trailingSpace - columnGap - modeWidth - modeGap - pillPadTotal;
    CGFloat maxValueWidth = MAX(24.0, columnsWidth - minNameWidth);
    if ([displayValue sizeWithAttributes:valueAttributes].width > maxValueWidth) {
        // 路由异常值由目标名称和末尾状态组成，优先保留后者。
        NSRange status = warning ? [displayValue rangeOfString:@" · " options:NSBackwardsSearch] : NSMakeRange(NSNotFound, 0);
        if (status.location != NSNotFound) {
            NSString *target = [displayValue substringToIndex:status.location];
            NSString *suffix = [displayValue substringFromIndex:status.location];
            CGFloat suffixWidth = ceil([suffix sizeWithAttributes:valueAttributes].width);
            CGFloat targetWidth = MIN(56.0, ceil([target sizeWithAttributes:valueAttributes].width));
            // 必要时从名称列借宽，尽量同时保留冷却文案和可辨认的目标。
            maxValueWidth = MAX(maxValueWidth, MIN(suffixWidth + targetWidth, columnsWidth - 64.0));
            NSString *displayTarget = sTruncateToWidth(target, valFont, maxValueWidth - suffixWidth);
            displayValue = displayTarget.length ? [displayTarget stringByAppendingString:suffix]
                                                : sTruncateToWidth([displayValue substringFromIndex:NSMaxRange(status)], valFont, maxValueWidth);
        } else {
            displayValue = sTruncateToWidth(displayValue, valFont, maxValueWidth);
        }
    }
    BOOL finalPill = pill && displayValue.length > 0;
    CGFloat finalModeGap = (displayMode.length > 0 && displayValue.length > 0) ? (finalPill ? 5.0 : 6.0) : 0.0;
    CGFloat finalValW = displayValue.length > 0 ? ceil([displayValue sizeWithAttributes:valueAttributes].width) + (finalPill ? kRoutePillPadX * 2.0 : 0.0) : 0.0;
    CGFloat rightW = modeWidth + finalModeGap + finalValW;
    NSString *displayBadge = sMenuLine(badge);
    CGFloat nameWidth = rightW > 0.0 ? MIN(tabLoc - 5.0, tabLoc + trailingSpace - rightW - columnGap) : tabLoc;
    CGFloat portGap = 6.0;
    CGFloat portWidth = linePort.length > 0 ? ceil([linePort sizeWithAttributes:@{NSFontAttributeName: portFont}].width) : 0.0;
    NSString *displayPort = linePort;
    CGFloat nameAvail = nameWidth;
    if (displayPort.length > 0) {
        if (portGap + portWidth + lineNameWidth <= nameWidth) {
            nameAvail = nameWidth - portGap - portWidth;
        } else {
            displayPort = @"";
        }
    }
    NSString *displayName = sTruncateToWidth(lineName, mainFont, nameAvail);

    BOOL hasAttachment = displayPort.length > 0 || displayMode.length > 0 || displayValue.length > 0;
    BOOL truncated = ![name isEqualToString:displayName] || ![port isEqualToString:displayPort] || ![value isEqualToString:displayValue] || ![badge isEqualToString:displayBadge];
    if (cascade || truncated || hasAttachment) {
        NSMutableArray<NSString *> *fullText = [NSMutableArray arrayWithObject:fullName];
        if (mode.length > 0 && value.length > 0) [fullText addObject:[NSString stringWithFormat:@"%@ · %@", mode, value]];
        else if (mode.length > 0 || value.length > 0) [fullText addObject:mode.length > 0 ? mode : value];
        if (badge.length > 0) [fullText addObject:badge];
        if (truncated) item.toolTip = [fullText componentsJoinedByString:@"\n"];
        item.accessibilityTitle = [fullText componentsJoinedByString:@"，"];
    }

    NSMutableParagraphStyle *ps = [[NSMutableParagraphStyle alloc] init];
    ps.tabStops = @[[[NSTextTab alloc] initWithTextAlignment:NSTextAlignmentRight location:tabLoc options:@{}]];
    ps.lineBreakMode = NSLineBreakByTruncatingTail;

    NSMutableAttributedString *attr = [[NSMutableAttributedString alloc] initWithString:displayName attributes:@{
        NSFontAttributeName: mainFont,
        NSForegroundColorAttributeName: disabled ? [NSColor disabledControlTextColor] : [NSColor labelColor],
        NSParagraphStyleAttributeName: ps,
    }];
    if (displayPort.length > 0) {
        NSTextAttachment *portAttachment = [[NSTextAttachment alloc] init];
        SinuoPortTagCell *portCell = [[SinuoPortTagCell alloc] initTextCell:displayPort];
        portCell.portText = displayPort;
        portCell.portFont = portFont;
        portCell.itemDisabled = disabled;
        portCell.menuItem = item;
        portCell.leadingGap = portGap;
        portCell.lineHeight = ceil(mainFont.ascender - mainFont.descender);
        portCell.mainCapHeight = mainFont.capHeight;
        portCell.mainDescender = mainFont.descender;
        portAttachment.attachmentCell = portCell;
        [attr appendAttributedString:[NSAttributedString attributedStringWithAttachment:portAttachment]];
        [attr addAttribute:NSParagraphStyleAttributeName value:ps range:NSMakeRange(0, attr.length)];
    }
    if (displayMode.length > 0 || displayValue.length > 0) {
        [attr appendAttributedString:[[NSAttributedString alloc] initWithString:@"\t" attributes:@{NSFontAttributeName: mainFont, NSParagraphStyleAttributeName: ps}]];
        NSTextAttachment *attachment = [[NSTextAttachment alloc] init];
        SinuoRouteValueCell *cell = [[SinuoRouteValueCell alloc] initTextCell:displayValue.length > 0 ? displayValue : displayMode];
        cell.modeText = displayMode;
        cell.modeFont = modeFont;
        cell.valueText = displayValue;
        cell.valueFont = valFont;
        cell.valueTone = valueTone;
        cell.usePill = finalPill;
        cell.itemDisabled = disabled;
        cell.menuItem = item;
        cell.trailingSpace = trailingSpace;
        cell.lineHeight = ceil(mainFont.ascender - mainFont.descender);
        cell.mainCapHeight = mainFont.capHeight;
        cell.mainDescender = mainFont.descender;
        attachment.attachmentCell = cell;
        [attr appendAttributedString:[NSAttributedString attributedStringWithAttachment:attachment]];
        [attr addAttribute:NSParagraphStyleAttributeName value:ps range:NSMakeRange(0, attr.length)];
    }
    item.attributedTitle = attr;

    if (displayBadge.length > 0) sSetMenuItemBadge(item, displayBadge);
    if (cascade) item.submenu = sBuildSubmenu(subItems, dark);
    else if (!disabled && act != nil) sAttachActionToMenuItem(item, act);
    return item;
}

// 自定义视图菜单项不绑定外层 action（AppKit 菜单追踪期不会对 item.view 派发回车/空格），
// 避免方向键高亮却无法执行的假选中；键盘可执行路径统一由原生 NSMenuItem 承载。
static void sAddCustomViewItem(NSMenu *menu, NSView *view, BOOL enabled) {
    view.autoresizingMask = NSViewWidthSizable;
    NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:@"" action:nil keyEquivalent:@""];
    item.enabled = enabled;
    item.view = view;
    [menu addItem:item];
}

static NSMenuItem *sBuildNativeActionMenuItem(NSString *title, NSString *iconName, NSString *keyEq, NSDictionary *actionDict, BOOL dark) {
    NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:(title ?: @"") action:nil keyEquivalent:(keyEq ?: @"")];
    if (keyEq.length > 0) item.keyEquivalentModifierMask = NSEventModifierFlagCommand;
    item.enabled = YES;
    if (iconName.length > 0) {
        item.image = sBadgeGlyphIcon(iconName, @"", dark);
        sApplyMenuItemVisibility(item);
    }
    sAttachActionToMenuItem(item, actionDict);
    return item;
}

static void sAddHiddenShortcutItem(NSMenu *menu, NSString *title, NSString *keyEq, NSDictionary *actionDict) {
    NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:(title ?: @"") action:nil keyEquivalent:(keyEq ?: @"")];
    if (keyEq.length > 0) item.keyEquivalentModifierMask = NSEventModifierFlagCommand;
    item.enabled = YES;
    item.hidden = YES;
    item.allowsKeyEquivalentWhenHidden = YES;
    sAttachActionToMenuItem(item, actionDict);
    [menu addItem:item];
}

static void sAddSectionToMenu(NSMenu *menu, NSDictionary *sec, BOOL dark, CGFloat badgeColumnWidth) {
    if (!sec) return;
    BOOL canToggle = sBool(sec, @"show_toggle") && sBool(sec, @"toggle_available") && sDict(sec, @"toggle_action") != nil;
    sAddCustomViewItem(menu, [SinuoSectionHeaderView viewWithSection:sec], canToggle);
    for (NSDictionary *row in sArr(sec, @"rows")) {
        [menu addItem:sBuildRouteMenuItem(row, dark, badgeColumnWidth, YES)];
    }
    NSDictionary *entry = sDict(sec, @"entry");
    if (!entry) return;
    NSString *kind = sStr(entry, @"kind");
    if ([kind isEqualToString:@"segmented"]) {
        sAddCustomViewItem(menu, [SinuoEntryView viewWithEntry:entry], YES);
    } else if ([kind isEqualToString:@"submenu"]) {
        NSString *entryTitle = sStr(entry, @"title");
        NSString *port = sStr(entry, @"port");
        NSString *statusText = sStr(entry, @"status_text");
        NSString *modeText = sStr(entry, @"mode_text");
        NSArray *sub = sArr(entry, @"sub_items");
        [menu addItem:sBuildRouteMenuItem(@{
            @"icon": @"plug", @"tint": @"", @"name": entryTitle, @"port": port,
            @"mode": modeText.length ? statusText : @"",
            @"value": modeText.length ? modeText : statusText,
            @"value_tone": @"",
            @"disabled": @(sub.count == 0), @"sub_items": sub ?: @[],
        }, dark, badgeColumnWidth, YES)];
    } else if ([kind isEqualToString:@"link"]) {
        [menu addItem:sBuildRouteMenuItem(@{
            @"icon": @"plug", @"tint": @"", @"name": sStr(entry, @"title"), @"port": sStr(entry, @"port"),
            @"value": sStr(entry, @"status_text"), @"value_tone": @"warn",
            @"action": sDict(entry, @"action") ?: @{},
        }, dark, badgeColumnWidth, YES)];
    } else {
        NSArray *sub = sArr(entry, @"sub_items");
        [menu addItem:sBuildRouteMenuItem(@{
            @"icon": @"plug", @"tint": @"warn", @"name": sStr(entry, @"title"), @"port": sStr(entry, @"port"),
            @"value": sStr(entry, @"status_text"), @"value_tone": @"warn",
            @"disabled": @(sub.count == 0), @"sub_items": sub ?: @[],
        }, dark, badgeColumnWidth, YES)];
    }
}

static void sAddPrivacySectionToMenu(NSMenu *menu, NSDictionary *privacy, BOOL dark, CGFloat badgeColumnWidth) {
    if (!privacy) return;
    NSDictionary *errRow = sDict(privacy, @"error_row");
    if (errRow != nil) {
        [menu addItem:sBuildRouteMenuItem(errRow, dark, badgeColumnWidth, YES)];
        return;
    }
    sAddCustomViewItem(menu, [SinuoPrivacyModeView viewWithPrivacy:privacy], YES);
    NSDictionary *dictRow = sDict(privacy, @"dict_row");
    if (dictRow != nil) {
        [menu addItem:sBuildRouteMenuItem(dictRow, dark, badgeColumnWidth, YES)];
    }
}

static void sPopulateMenu(NSMenu *menu, NSDictionary *model) {
    if (!menu || !model) return;
    BOOL dark = sIsDark(nil);
    menu.autoenablesItems = NO;
    menu.minimumWidth = kPanelWidth;
    sClearAllRevealedPrivacyValues();
    [menu removeAllItems];
    gActiveProxies = [NSMutableArray array];
    gActiveRevealViews = [NSPointerArray weakObjectsPointerArray];

    BOOL running = sBool(model, @"running");
    NSString *quitLabel = sStr(model, @"quit_label");
    BOOL waiting = sBool(model, @"waiting");
    NSString *fullQuit = quitLabel.length ? quitLabel : (waiting ? @"退出 Sinuo…" : @"退出 Sinuo");

    sAddCustomViewItem(menu, [SinuoHeaderView viewWithModel:model], running);

    if (!running) {
        [menu addItem:[NSMenuItem separatorItem]];
        [menu addItem:sBuildNativeActionMenuItem(@"打开 Sinuo", @"brand", @"o", @{@"Kind": @"navigate", @"Target": @""}, dark)];
        [menu addItem:sBuildNativeActionMenuItem(fullQuit, @"power", @"q", @{@"Kind": @"quit"}, dark)];
        return;
    }

    NSDictionary *update = sDict(model, @"update");
    NSString *version = sStr(update, @"version");
    CGFloat versionWidth = ceil([sMenuLine(version) sizeWithAttributes:@{NSFontAttributeName: [NSFont systemFontOfSize:13.0]}].width);
    // AppKit 为版本角标扩宽整个菜单。短版本保留胶囊，长版本在行内使用同一套截断。
    CGFloat badgeColumnWidth = versionWidth > 0.0 && versionWidth <= 52.0 && NSClassFromString(@"NSMenuItemBadge") != nil
        ? versionWidth + 16.0 : 0.0;

    NSArray *quotas = sArr(model, @"quotas");
    if (quotas.count > 0) sAddCustomViewItem(menu, [SinuoQuotaView viewWithCards:quotas], NO);

    for (NSDictionary *alert in sArr(model, @"alerts")) {
        NSArray *sub = sArr(alert, @"sub_items");
        if (sub.count > 0) {
            [menu addItem:sBuildRouteMenuItem(@{
                @"icon": @"circle-alert", @"tint": @"warn", @"name": sStr(alert, @"reason"),
                @"value": @"处理", @"value_tone": @"warn", @"sub_items": sub,
            }, dark, badgeColumnWidth, YES)];
        } else {
            NSDictionary *quickAct = sDict(alert, @"quick_action");
            [menu addItem:sBuildRouteMenuItem(@{
                @"icon": @"circle-alert", @"tint": @"warn", @"name": sStr(alert, @"reason"),
                @"value": sStr(alert, @"quick_label"), @"value_tone": @"warn",
                @"disabled": @(quickAct == nil), @"action": quickAct ?: @{},
            }, dark, badgeColumnWidth, YES)];
        }
    }

    NSDictionary *claude = sDict(model, @"claude");
    if (claude) { [menu addItem:[NSMenuItem separatorItem]]; sAddSectionToMenu(menu, claude, dark, badgeColumnWidth); }

    NSDictionary *codex = sDict(model, @"codex");
    if (codex) { [menu addItem:[NSMenuItem separatorItem]]; sAddSectionToMenu(menu, codex, dark, badgeColumnWidth); }

    NSDictionary *privacy = sDict(model, @"privacy");
    if (privacy) { [menu addItem:[NSMenuItem separatorItem]]; sAddPrivacySectionToMenu(menu, privacy, dark, badgeColumnWidth); }

    [menu addItem:[NSMenuItem separatorItem]];
    if (update) {
        [menu addItem:sBuildRouteMenuItem(@{
            @"icon": @"info", @"name": sStr(update, @"title"),
            @"badge": badgeColumnWidth > 0.0 ? version : @"", @"value": badgeColumnWidth > 0.0 ? @"" : version,
            @"action": sDict(update, @"action") ?: @{},
        }, dark, badgeColumnWidth, NO)];
    }

    NSArray *moreItems = sArr(model, @"more_items");
    if (moreItems.count > 0) {
        NSString *moreTitle = sStr(model, @"more_title");
        NSString *moreBadge = sStr(model, @"more_badge");
        [menu addItem:sBuildRouteMenuItem(@{
            @"icon": @"settings-2", @"tint": @"",
            @"name": moreTitle.length ? moreTitle : @"偏好、复制与更多",
            @"value": moreBadge.length ? moreBadge : @"设置",
            @"sub_items": moreItems,
        }, dark, badgeColumnWidth, NO)];
    }

    // 底部 4 格动作坞（请求 / 日志 / 主窗口 / 退出）；⌘O / ⌘Q 由顶层原生隐藏菜单项承载，避免追踪期本地监听失效
    [menu addItem:[NSMenuItem separatorItem]];
    sAddCustomViewItem(menu, [SinuoDockView viewWithWaiting:waiting], YES);
    sAddHiddenShortcutItem(menu, @"打开 Sinuo", @"o", @{@"Kind": @"navigate", @"Target": @""});
    sAddHiddenShortcutItem(menu, fullQuit, @"q", @{@"Kind": @"quit"});
}

static void sRefreshAndPopulateIfNeeded(NSMenu *menu) {
    if (!menu) return;
    goTrayPanelRefreshBeforeOpen();

    BOOL dark = sIsDark(nil);
    NSDictionary *model = nil;
    @synchronized (sStateLock()) {
        model = gLatestModel;
    }
    if (model == nil) return;
    BOOL modelChanged = model != gLastRenderedModel &&
        (gLastRenderedModel == nil || ![model isEqualToDictionary:gLastRenderedModel]);
    if (modelChanged || menu != gLastRenderedMenu || dark != gLastRenderedDark || menu.numberOfItems <= 1) {
        sPopulateMenu(menu, model);
        gLastRenderedMenu = menu;
        gLastRenderedDark = dark;
    }
    gLastRenderedModel = model;
}

// 原生 NSMenuDelegate：将 menu 常驻绑定到 NSStatusItem.menu，避免 Wails 合成 mouseDown 在全屏 Space 下失效
@interface SinuoTrayMenuDelegate : NSObject <NSMenuDelegate>
@end

@implementation SinuoTrayMenuDelegate

- (void)menuNeedsUpdate:(NSMenu *)menu {
    if (gIsTrackingMenu) return;
    sRefreshAndPopulateIfNeeded(menu);
}

- (void)menuWillOpen:(NSMenu *)menu {
    gIsTrackingMenu = YES;
    gLastTrayMenu = menu;
    if (gStatusItem && gStatusItem.button) {
        gStatusItem.button.font = [NSFont monospacedDigitSystemFontOfSize:0.0 weight:NSFontWeightRegular];
    }
}

- (void)menuDidClose:(NSMenu *)menu {
    if (menu == gLastTrayMenu) {
        gIsTrackingMenu = NO;
        sClearAllRevealedPrivacyValues();
    }
}

@end

static id sFindControllerInView(NSView *view, Class ctrlCls) {
    if (!view) return nil;
    if ([view isKindOfClass:[NSControl class]]) {
        id target = [(NSControl *)view target];
        if (target != nil && [target isKindOfClass:ctrlCls]) return target;
    }
    for (NSView *sub in view.subviews) {
        id found = sFindControllerInView(sub, ctrlCls);
        if (found != nil) return found;
    }
    return nil;
}

static BOOL sAttachPermanentMenuFromController(id controller) {
    if (!controller) return NO;
    if (![controller respondsToSelector:NSSelectorFromString(@"statusItem")] ||
        ![controller respondsToSelector:NSSelectorFromString(@"cachedMenu")]) {
        return NO;
    }
    id siObj = [controller valueForKey:@"statusItem"];
    id menuObj = [controller valueForKey:@"cachedMenu"];
    if (![siObj isKindOfClass:[NSStatusItem class]] || ![menuObj isKindOfClass:[NSMenu class]]) {
        return NO;
    }
    NSStatusItem *si = (NSStatusItem *)siObj;
    NSMenu *menu = (NSMenu *)menuObj;
    gStatusItem = si;
    gLastTrayMenu = menu;
    if (si.button) {
        si.button.font = [NSFont monospacedDigitSystemFontOfSize:0.0 weight:NSFontWeightRegular];
    }
    if (!gMenuDelegate) gMenuDelegate = [[SinuoTrayMenuDelegate alloc] init];
    menu.delegate = gMenuDelegate;
    if (si.menu != menu) {
        si.menu = menu;
    }
    atomic_store(&gPermanentMenuAttached, true);
    return YES;
}

static void sHookedSetCachedMenu(id self, SEL _cmd, NSMenu *menu) {
    if (gOrigSetCachedMenuIMP != NULL) {
        ((void (*)(id, SEL, NSMenu *))gOrigSetCachedMenuIMP)(self, _cmd, menu);
    }
    if (menu == nil) return;
    if ([NSThread isMainThread]) {
        sAttachPermanentMenuFromController(self);
    } else {
        dispatch_async(dispatch_get_main_queue(), ^{
            sAttachPermanentMenuFromController(self);
        });
    }
}

static void sInstallSetCachedMenuHook(void) {
    static dispatch_once_t onceToken;
    dispatch_once(&onceToken, ^{
        Class ctrlCls = NSClassFromString(@"StatusItemController");
        if (ctrlCls == nil) return;
        Method m = class_getInstanceMethod(ctrlCls, NSSelectorFromString(@"setCachedMenu:"));
        if (m == NULL) return;
        gOrigSetCachedMenuIMP = method_setImplementation(m, (IMP)sHookedSetCachedMenu);
    });
}

static BOOL sTryAttachPermanentStatusItemMenu(void) {
    if (NSApp == nil) return NO;
    Class ctrlCls = NSClassFromString(@"StatusItemController");
    if (ctrlCls == nil) return NO;
    for (NSWindow *win in [NSApp windows]) {
        id ctrl = sFindControllerInView(win.contentView, ctrlCls);
        if (ctrl != nil && sAttachPermanentMenuFromController(ctrl)) {
            return YES;
        }
    }
    return NO;
}

static void sApplyMonospaceStatusFont(id delegateObj) {
    if (!delegateObj || ![delegateObj respondsToSelector:NSSelectorFromString(@"statusItem")]) return;
    id si = [delegateObj valueForKey:@"statusItem"];
    if (![si isKindOfClass:[NSStatusItem class]]) return;
    gStatusItem = (NSStatusItem *)si;
    if (gStatusItem.button) {
        gStatusItem.button.font = [NSFont monospacedDigitSystemFontOfSize:0.0 weight:NSFontWeightRegular];
    }
}

// ============================================================
// 对外 C 接口实现
// ============================================================

void traySetWindowVisible(void *ptr, int visible) {
    [NSApp setActivationPolicy:visible ? NSApplicationActivationPolicyRegular : NSApplicationActivationPolicyAccessory];
    if (visible && ptr != NULL) {
        NSWindow *window = (__bridge NSWindow *)ptr;
        [window deminiaturize:nil];
        [window makeKeyAndOrderFront:nil];
        [NSApp activateIgnoringOtherApps:YES];
        dispatch_async(dispatch_get_main_queue(), ^{
            if (window.visible) {
                [window makeKeyAndOrderFront:nil];
                [NSApp activateIgnoringOtherApps:YES];
            }
        });
    }
}

void trayObservePowerOff(void) {
    if (gTrayPowerObserver != nil) return;
    gTrayPowerObserver = [[[NSWorkspace sharedWorkspace] notificationCenter]
        addObserverForName:NSWorkspaceWillPowerOffNotification object:nil queue:nil
                usingBlock:^(NSNotification *note) { (void)note; atomic_store(&gTrayPowerOff, true); }];
}

int trayIsPowerOff(void) { return atomic_load(&gTrayPowerOff) ? 1 : 0; }
void trayActivateForDialog(void) { [NSApp activateIgnoringOtherApps:YES]; }
int trayReduceMotion(void) { return [[NSWorkspace sharedWorkspace] accessibilityDisplayShouldReduceMotion] ? 1 : 0; }

void trayPanelRegisterIcon(const char *name, const unsigned char *pngBytes, int length) {
    if (name == NULL || pngBytes == NULL || length <= 0) return;
    NSString *key = [NSString stringWithUTF8String:name];
    NSData *data = [NSData dataWithBytes:pngBytes length:(NSUInteger)length];
    if (!key || !data) return;
    @synchronized (sStateLock()) {
        if (!gIconPNGs) gIconPNGs = [NSMutableDictionary dictionary];
        gIconPNGs[key] = data;
    }
}

void trayPanelSetModel(const char *jsonBytes, int length) {
    if (jsonBytes == NULL || length <= 0) return;
    @autoreleasepool {
        NSData *data = [NSData dataWithBytes:jsonBytes length:(NSUInteger)length];
        id parsed = data ? [NSJSONSerialization JSONObjectWithData:data options:0 error:nil] : nil;
        if (![parsed isKindOfClass:[NSDictionary class]]) return;
        @synchronized (sStateLock()) {
            gLatestModel = (NSDictionary *)parsed;
        }
    }
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!gIsTrackingMenu && !atomic_load(&gPermanentMenuAttached)) {
            sTryAttachPermanentStatusItemMenu();
        }
        if (gStatusItem && gStatusItem.button) {
            gStatusItem.button.font = [NSFont monospacedDigitSystemFontOfSize:0.0 weight:NSFontWeightRegular];
        }
    });
}

int trayPanelHasPermanentMenu(void) {
    return atomic_load(&gPermanentMenuAttached) ? 1 : 0;
}

void trayPanelInstallHooks(void) {
    // 优先在 Wails 创建 StatusItemController 之前拦截 setCachedMenu:，首次运行即常驻绑定 statusItem.menu
    sInstallSetCachedMenuHook();

    if (NSApp != nil && !atomic_load(&gPermanentMenuAttached)) {
        if (!sTryAttachPermanentStatusItemMenu()) {
            dispatch_async(dispatch_get_main_queue(), ^{
                if (!atomic_load(&gPermanentMenuAttached)) {
                    sTryAttachPermanentStatusItemMenu();
                }
            });
        }
    }

    if (gTrayMenuBeginObserver != nil) return;
    Class trayDelegate = NSClassFromString(@"StatusItemController");
    if (trayDelegate == nil) return;

    // 兜底监听：若首次点击仍走了 Wails 旧路径，则现场渲染并在关闭后升级为常驻绑定
    gTrayMenuBeginObserver = [[NSNotificationCenter defaultCenter]
        addObserverForName:NSMenuDidBeginTrackingNotification object:nil queue:nil
                usingBlock:^(NSNotification *note) {
                    NSMenu *menu = note.object;
                    if (![menu isKindOfClass:[NSMenu class]] || ![menu.delegate isKindOfClass:trayDelegate]) return;
                    gIsTrackingMenu = YES;
                    gLastTrayMenu = menu;
                    id wailsCtrl = menu.delegate;
                    gPendingAttachController = wailsCtrl;
                    sApplyMonospaceStatusFont(wailsCtrl);
                    sRefreshAndPopulateIfNeeded(menu);
                }];

    gTrayMenuEndObserver = [[NSNotificationCenter defaultCenter]
        addObserverForName:NSMenuDidEndTrackingNotification object:nil queue:nil
                usingBlock:^(NSNotification *note) {
                    if (note.object == gLastTrayMenu) {
                        gIsTrackingMenu = NO;
                        sClearAllRevealedPrivacyValues();
                        id pending = gPendingAttachController;
                        gPendingAttachController = nil;
                        if (pending != nil) {
                            dispatch_async(dispatch_get_main_queue(), ^{
                                if (!gIsTrackingMenu) {
                                    sAttachPermanentMenuFromController(pending);
                                }
                            });
                        }
                    }
                }];
}

static NSArray<NSDictionary *> *sSerializeMenuForTest(NSMenu *menu) {
    NSMutableArray<NSDictionary *> *out = [NSMutableArray array];
    NSArray<NSMenuItem *> *items = menu.itemArray;
    for (NSUInteger i = 0; i < items.count; i++) {
        NSMenuItem *it = items[i];
        if (it.separatorItem) continue;
        NSString *actionJSON = [it.target isKindOfClass:[SinuoControlProxy class]]
            ? (((SinuoControlProxy *)it.target).actionJSON ?: @"") : @"";
        NSString *performedJSON = @"";
        if (it.view == nil && it.enabled && !it.hidden && it.target != nil && it.action != nil && it.submenu == nil) {
            gCapturedActionForTest = nil;
            gCaptureActionForTest = YES;
            [menu performActionForItemAtIndex:(NSInteger)i];
            gCaptureActionForTest = NO;
            performedJSON = gCapturedActionForTest ?: @"";
            gCapturedActionForTest = nil;
        }
        __block NSString *portTag = @"";
        if (it.attributedTitle != nil) {
            [it.attributedTitle enumerateAttribute:NSAttachmentAttributeName
                                           inRange:NSMakeRange(0, it.attributedTitle.length)
                                           options:0
                                        usingBlock:^(id val, NSRange range, BOOL *stop) {
                (void)range;
                if ([val isKindOfClass:[NSTextAttachment class]]) {
                    id cell = [(NSTextAttachment *)val attachmentCell];
                    if ([cell isKindOfClass:[SinuoPortTagCell class]]) {
                        portTag = ((SinuoPortTagCell *)cell).portText ?: @"";
                        *stop = YES;
                    }
                }
            }];
        }
        NSMutableDictionary *d = [NSMutableDictionary dictionaryWithDictionary:@{
            @"title": it.title ?: @"",
            @"accessibility_title": it.accessibilityTitle ?: @"",
            @"port_tag": portTag,
            @"enabled": @((BOOL)it.enabled),
            @"hidden": @((BOOL)it.hidden),
            @"allows_key_when_hidden": @((BOOL)it.allowsKeyEquivalentWhenHidden),
            @"key_equivalent": it.keyEquivalent ?: @"",
            @"has_cmd": @((BOOL)((it.keyEquivalentModifierMask & NSEventModifierFlagCommand) != 0)),
            @"has_action": @((BOOL)(it.target != nil && it.action != nil)),
            @"action_json": actionJSON,
            @"performed_json": performedJSON,
            @"view_class": it.view ? NSStringFromClass([it.view class]) : @"",
        }];
        if (it.submenu != nil) d[@"submenu"] = sSerializeMenuForTest(it.submenu);
        [out addObject:d];
    }
    return out;
}

static NSString *sMenuPerformCmdKeyForTest(NSMenu *menu, NSString *ch, unsigned short keyCode) {
    NSEvent *ev = [NSEvent keyEventWithType:NSEventTypeKeyDown
                                   location:NSZeroPoint
                              modifierFlags:NSEventModifierFlagCommand
                                  timestamp:0
                               windowNumber:0
                                    context:nil
                                 characters:ch
                charactersIgnoringModifiers:ch
                                  isARepeat:NO
                                    keyCode:keyCode];
    gCapturedActionForTest = nil;
    gCaptureActionForTest = YES;
    BOOL matched = ev != nil && [menu performKeyEquivalent:ev];
    gCaptureActionForTest = NO;
    NSString *captured = gCapturedActionForTest;
    gCapturedActionForTest = nil;
    return matched ? (captured ?: @"") : @"";
}

char *trayPanelInspectMenuForTest(const char *jsonBytes, int length) {
    if (jsonBytes == NULL || length <= 0) return NULL;
    @autoreleasepool {
        (void)[NSApplication sharedApplication];
        NSData *data = [NSData dataWithBytes:jsonBytes length:(NSUInteger)length];
        id parsed = data ? [NSJSONSerialization JSONObjectWithData:data options:0 error:nil] : nil;
        if (![parsed isKindOfClass:[NSDictionary class]]) return NULL;
        NSMenu *menu = [[NSMenu alloc] initWithTitle:@""];
        sPopulateMenu(menu, (NSDictionary *)parsed);
        NSDictionary *report = @{
            @"items": sSerializeMenuForTest(menu),
            @"cmd_o_action": sMenuPerformCmdKeyForTest(menu, @"o", 31),
            @"cmd_q_action": sMenuPerformCmdKeyForTest(menu, @"q", 12),
        };
        NSData *out = [NSJSONSerialization dataWithJSONObject:report options:0 error:nil];
        if (!out) return NULL;
        char *buf = (char *)malloc(out.length + 1);
        if (!buf) return NULL;
        memcpy(buf, out.bytes, out.length);
        buf[out.length] = '\0';
        return buf;
    }
}

char *trayPanelTestRevealCardCopyForTest(const char *token, const char *entryID, const char *masked) {
    if (token == NULL || entryID == NULL) return NULL;
    @autoreleasepool {
        (void)[NSApplication sharedApplication];
        SinuoPrivacyRevealView *rv = [SinuoPrivacyRevealView
            viewWithToken:[NSString stringWithUTF8String:token]
                  entryID:[NSString stringWithUTF8String:entryID]
                   masked:(masked != NULL ? [NSString stringWithUTF8String:masked] : @"")];
        [rv.revealBtn accessibilityPerformPress];
        BOOL revealedAfterReveal = rv.revealed;
        [rv.valueCopyBtn accessibilityPerformPress];
        NSDictionary *report = @{
            @"revealed_after_reveal": @((BOOL)revealedAfterReveal),
            @"revealed_after_copy": @((BOOL)rv.revealed),
            @"has_cached_value_after_copy": @((BOOL)(rv.revealedValue.length > 0)),
            @"error_after_copy": rv.revealError ?: @"",
            @"copy_green_feedback": @((BOOL)rv.valueCopyBtn.greenFeedback),
        };
        NSData *out = [NSJSONSerialization dataWithJSONObject:report options:0 error:nil];
        if (!out) return NULL;
        char *buf = (char *)malloc(out.length + 1);
        if (!buf) return NULL;
        memcpy(buf, out.bytes, out.length);
        buf[out.length] = '\0';
        return buf;
    }
}
