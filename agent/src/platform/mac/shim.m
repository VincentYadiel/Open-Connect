// Capa mínima de macOS para el agente: lo que solo existe en Objective-C (ventanas,
// ScreenCaptureKit, portapapeles) y los eventos de entrada, con una interfaz en C que
// usa mac/ffi.rs. La lógica está en Rust. Se compila con ARC.
//
// Las ventanas viven en el hilo principal (oc_run_app); el resto del agente corre en
// otro hilo.

#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#import <Metal/Metal.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <SystemConfiguration/SystemConfiguration.h>
#include <pthread.h>
#include <stdbool.h>
#include <stdint.h>
#include <sys/mount.h>

static void on_main(dispatch_block_t b) {
    if ([NSThread isMainThread]) b();
    else dispatch_sync(dispatch_get_main_queue(), b);
}

static NSString *str(const char *s) {
    return (s ? [NSString stringWithUTF8String:s] : nil) ?: @"";
}

static void copy_out(NSString *s, char *out, size_t cap) {
    if (cap == 0) return;
    if (![s ?: @"" getCString:out maxLength:cap encoding:NSUTF8StringEncoding]) out[0] = 0;
}

// ---------- Programa ----------

static void *body_thread(void *f) {
    @autoreleasepool { ((void (*)(void))f)(); }
    exit(0);
}

// Atiende la interfaz en el hilo principal y corre `body` en otro. No vuelve.
void oc_run_app(void (*body)(void)) {
    @autoreleasepool {
        NSApplication *app = [NSApplication sharedApplication];
        // Sin ícono en el Dock ni menú: solo el aviso y la barra.
        [app setActivationPolicy:NSApplicationActivationPolicyAccessory];
        pthread_attr_t attr;
        pthread_attr_init(&attr);
        pthread_attr_setstacksize(&attr, 8 << 20);
        pthread_t t;
        if (pthread_create(&t, &attr, body_thread, (void *)body) != 0) exit(1);
        [app run];
    }
}

bool oc_lang_es(void) {
    @autoreleasepool {
        return [[[NSLocale preferredLanguages] firstObject] hasPrefix:@"es"];
    }
}

// Español de España (Apple usa otros nombres en Ajustes que en el de Latinoamérica).
bool oc_lang_spain(void) {
    @autoreleasepool {
        NSString *l = [[NSLocale preferredLanguages] firstObject];
        return [l isEqualToString:@"es"] || [l hasPrefix:@"es-ES"];
    }
}

// Versión de macOS: mayor * 100 + menor (26.7 = 2607).
int oc_os_version(void) {
    @autoreleasepool {
        NSOperatingSystemVersion v = [NSProcessInfo processInfo].operatingSystemVersion;
        return (int)(v.majorVersion * 100 + v.minorVersion);
    }
}

void oc_hostname(char *out, size_t cap) {
    NSString *s = CFBridgingRelease(SCDynamicStoreCopyLocalHostName(NULL));
    copy_out(s, out, cap);
}

void oc_bundle_path(char *out, size_t cap) {
    @autoreleasepool {
        NSString *p = [[NSBundle mainBundle] bundlePath];
        copy_out([p hasSuffix:@".app"] ? p : @"", out, cap);
    }
}

uint64_t oc_free_space(const char *path) {
    struct statfs s;
    return statfs(path, &s) == 0 ? (uint64_t)s.f_bavail * s.f_bsize : UINT64_MAX;
}

// ---------- Permisos de macOS ----------

bool oc_screen_allowed(bool request) {
    return request ? CGRequestScreenCaptureAccess() : CGPreflightScreenCaptureAccess();
}

bool oc_input_allowed(bool request) {
    NSDictionary *o = @{(__bridge id)kAXTrustedCheckOptionPrompt : @(request)};
    return AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)o);
}

void oc_open_url(const char *url) {
    @autoreleasepool {
        [[NSWorkspace sharedWorkspace] openURL:[NSURL URLWithString:str(url)]];
    }
}

// ---------- Avisos ----------

// Aviso modal. Devuelve el índice del botón (el primero es el de la tecla Intro) o un
// negativo si lo cerró oc_alert_close.
int oc_alert(const char *title, const char *text, const char *const *buttons, int n) {
    __block int r = 0;
    on_main(^{
        NSAlert *a = [NSAlert new];
        a.messageText = str(title);
        a.informativeText = str(text);
        for (int i = 0; i < n; i++) [a addButtonWithTitle:str(buttons[i])];
        a.window.level = NSModalPanelWindowLevel;
        [NSApp activateIgnoringOtherApps:YES];
        r = (int)([a runModal] - NSAlertFirstButtonReturn);
    });
    return r;
}

// Cierra el aviso abierto. La cola principal está ocupada por el propio aviso: hay que
// entrar por su bucle de eventos.
void oc_alert_close(void) {
    [NSApp performSelectorOnMainThread:@selector(abortModal)
                            withObject:nil
                         waitUntilDone:NO
                                 modes:@[ NSModalPanelRunLoopMode ]];
}

// ---------- Barra de sesión activa ----------

@interface OCBar : NSObject
@property(nonatomic) NSPanel *panel;
@property(nonatomic) NSTextField *label;
@property(nonatomic) void (*cut)(void);
@end

@implementation OCBar
- (void)pressed:(id)sender {
    if (self.cut) self.cut();
    [self.panel orderOut:nil];
}
@end

static OCBar *bar; // solo se toca en el hilo principal

void oc_bar_show(const char *text, const char *button, void (*cut)(void)) {
    on_main(^{
        const CGFloat W = 620, H = 40;
        NSScreen *s = [NSScreen screens].firstObject;
        if (!s) return;
        // Debajo de la barra de menús, al centro de la pantalla principal.
        NSRect v = s.visibleFrame;
        NSRect r = NSMakeRect(NSMidX(s.frame) - W / 2, NSMaxY(v) - H, W, H);
        NSColor *blue = [NSColor colorWithSRGBRed:0x1F / 255.0 green:0x6F / 255.0 blue:0xEB / 255.0 alpha:1];
        NSPanel *p = [[NSPanel alloc] initWithContentRect:r
                                                styleMask:NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel
                                                  backing:NSBackingStoreBuffered
                                                    defer:NO];
        p.releasedWhenClosed = NO;
        p.level = NSStatusWindowLevel;
        p.hidesOnDeactivate = NO;
        p.backgroundColor = [NSColor whiteColor];
        p.appearance = [NSAppearance appearanceNamed:NSAppearanceNameAqua];
        p.hasShadow = YES;
        p.movableByWindowBackground = YES;
        p.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces |
                               NSWindowCollectionBehaviorFullScreenAuxiliary |
                               NSWindowCollectionBehaviorStationary;
        NSView *c = p.contentView;
        NSBox *strip = [[NSBox alloc] initWithFrame:NSMakeRect(0, 0, W, 4)];
        strip.boxType = NSBoxCustom;
        strip.borderWidth = 0;
        strip.fillColor = blue;
        [c addSubview:strip];
        NSTextField *l = [NSTextField labelWithString:str(text)];
        l.font = [NSFont systemFontOfSize:13 weight:NSFontWeightSemibold];
        l.textColor = blue;
        l.lineBreakMode = NSLineBreakByTruncatingTail;
        l.frame = NSMakeRect(14, 12, W - 124, 18);
        [c addSubview:l];
        OCBar *b = [OCBar new];
        b.panel = p;
        b.label = l;
        b.cut = cut;
        NSButton *btn = [NSButton buttonWithTitle:str(button) target:b action:@selector(pressed:)];
        btn.frame = NSMakeRect(W - 96, 7, 86, 28);
        [c addSubview:btn];
        [bar.panel orderOut:nil];
        bar = b;
        [p orderFrontRegardless];
    });
}

void oc_bar_text(const char *text) {
    on_main(^{ bar.label.stringValue = str(text); });
}

void oc_bar_hide(void) {
    on_main(^{
        [bar.panel orderOut:nil];
        bar = nil;
    });
}

// ---------- Pantallas ----------

typedef struct {
    uint32_t id;
    int32_t x, y, w, h; // en puntos, con el origen arriba a la izquierda
    int32_t pw, ph;     // en píxeles
    bool primary;
} OcDisplay;

int oc_displays(OcDisplay *out, int max) {
    CGDirectDisplayID ids[32];
    uint32_t n = 0;
    if (CGGetActiveDisplayList(32, ids, &n) != kCGErrorSuccess) return 0;
    int k = 0;
    for (uint32_t i = 0; i < n && k < max; i++) {
        CGRect b = CGDisplayBounds(ids[i]);
        OcDisplay d = {ids[i], b.origin.x, b.origin.y, b.size.width, b.size.height, b.size.width, b.size.height,
                       CGDisplayIsMain(ids[i])};
        CGDisplayModeRef m = CGDisplayCopyDisplayMode(ids[i]);
        if (m) {
            // Con la pantalla girada, el modo da el tamaño sin girar: se usa solo la escala.
            size_t mw = CGDisplayModeGetWidth(m), mp = CGDisplayModeGetPixelWidth(m);
            if (mw > 0 && mp > mw) {
                d.pw = (int32_t)(b.size.width * mp / mw);
                d.ph = (int32_t)(b.size.height * mp / mw);
            }
            CGDisplayModeRelease(m);
        }
        out[k++] = d;
    }
    return k;
}

// ---------- Captura (ScreenCaptureKit) ----------

@interface OCCapture : NSObject <SCStreamOutput, SCStreamDelegate>
@property(nonatomic) SCStream *stream;
@property(nonatomic) dispatch_queue_t queue;
@end

@implementation OCCapture {
@public
    NSLock *_lock;
    uint8_t *_buf;
    size_t _w, _h;
    uint64_t _seq;
    BOOL _dead;
}
- (instancetype)initWithWidth:(size_t)w height:(size_t)h {
    if ((self = [super init])) {
        _lock = [NSLock new];
        _w = w;
        _h = h;
        _buf = calloc(w * h, 4);
    }
    return self;
}
- (void)dealloc {
    free(_buf);
}
- (void)stream:(SCStream *)stream didStopWithError:(NSError *)error {
    [_lock lock];
    _dead = YES;
    [_lock unlock];
}
- (void)stream:(SCStream *)stream
    didOutputSampleBuffer:(CMSampleBufferRef)sb
                   ofType:(SCStreamOutputType)type {
    if (type != SCStreamOutputTypeScreen || !CMSampleBufferIsValid(sb)) return;
    NSArray *att = (__bridge NSArray *)CMSampleBufferGetSampleAttachmentsArray(sb, false);
    NSNumber *status = att.firstObject[SCStreamFrameInfoStatus];
    if (status && status.integerValue != SCFrameStatusComplete) return; // nada nuevo
    CVPixelBufferRef px = CMSampleBufferGetImageBuffer(sb);
    if (!px || CVPixelBufferLockBaseAddress(px, kCVPixelBufferLock_ReadOnly) != kCVReturnSuccess) return;
    const uint8_t *src = CVPixelBufferGetBaseAddress(px);
    size_t pitch = CVPixelBufferGetBytesPerRow(px);
    size_t w = MIN(_w, CVPixelBufferGetWidth(px)), h = MIN(_h, CVPixelBufferGetHeight(px));
    if (src && _buf) {
        [_lock lock];
        for (size_t y = 0; y < h; y++) memcpy(_buf + y * _w * 4, src + y * pitch, w * 4);
        _seq++;
        [_lock unlock];
    }
    CVPixelBufferUnlockBaseAddress(px, kCVPixelBufferLock_ReadOnly);
}
@end

// Sin Metal (máquinas virtuales sin placa de video), excluir ventanas obliga a macOS a
// recomponer la pantalla por software y ahí se cae WindowServer, con toda la sesión del
// usuario (macOS 26.7: assert en CA::OGL::Context::push_surface). En esos equipos se
// captura la pantalla tal cual, y el técnico ve también la barra.
bool oc_can_exclude(void) {
    static bool ok;
    static dispatch_once_t once;
    dispatch_once(&once, ^{ ok = MTLCreateSystemDefaultDevice() != nil; });
    return ok;
}

static const int64_t WAIT = 5 * NSEC_PER_SEC;

// Captura una pantalla en w×h píxeles, con el puntero y sin las ventanas de este
// programa. NULL si no se pudo (el motivo queda en `err`).
void *oc_capture_start(uint32_t display, int w, int h, int fps, char *err, size_t errcap) {
    @autoreleasepool {
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        __block SCShareableContent *content;
        __block NSError *error;
        [SCShareableContent getShareableContentExcludingDesktopWindows:NO
                                                   onScreenWindowsOnly:NO
                                                     completionHandler:^(SCShareableContent *c, NSError *e) {
                                                         content = c;
                                                         error = e;
                                                         dispatch_semaphore_signal(sem);
                                                     }];
        if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, WAIT)) != 0) {
            copy_out(@"macOS no respondió", err, errcap);
            return NULL;
        }
        if (!content) {
            copy_out(error.localizedDescription, err, errcap);
            return NULL;
        }
        SCDisplay *d = nil;
        for (SCDisplay *x in content.displays)
            if (x.displayID == display) d = x;
        if (!d) {
            copy_out(@"la pantalla ya no está", err, errcap);
            return NULL;
        }
        SCContentFilter *f;
        if (oc_can_exclude()) {
            NSMutableArray *mine = [NSMutableArray new];
            for (SCRunningApplication *a in content.applications)
                if (a.processID == getpid()) [mine addObject:a];
            f = [[SCContentFilter alloc] initWithDisplay:d excludingApplications:mine exceptingWindows:@[]];
        } else {
            f = [[SCContentFilter alloc] initWithDisplay:d excludingWindows:@[]];
        }
        SCStreamConfiguration *cfg = [SCStreamConfiguration new];
        cfg.width = w;
        cfg.height = h;
        cfg.minimumFrameInterval = CMTimeMake(1, fps);
        cfg.pixelFormat = kCVPixelFormatType_32BGRA;
        cfg.showsCursor = YES;
        cfg.queueDepth = 3;
        OCCapture *o = [[OCCapture alloc] initWithWidth:w height:h];
        o.queue = dispatch_queue_create("net.openconnect.capture", DISPATCH_QUEUE_SERIAL);
        o.stream = [[SCStream alloc] initWithFilter:f configuration:cfg delegate:o];
        NSError *e = nil;
        if (![o.stream addStreamOutput:o type:SCStreamOutputTypeScreen sampleHandlerQueue:o.queue error:&e]) {
            copy_out(e.localizedDescription, err, errcap);
            return NULL;
        }
        dispatch_semaphore_t started = dispatch_semaphore_create(0);
        __block NSError *se;
        [o.stream startCaptureWithCompletionHandler:^(NSError *x) {
            se = x;
            dispatch_semaphore_signal(started);
        }];
        if (dispatch_semaphore_wait(started, dispatch_time(DISPATCH_TIME_NOW, WAIT)) != 0) {
            [o.stream stopCaptureWithCompletionHandler:nil];
            copy_out(@"la captura no arrancó", err, errcap);
            return NULL;
        }
        if (se) {
            copy_out(se.localizedDescription, err, errcap);
            return NULL;
        }
        return (void *)CFBridgingRetain(o);
    }
}

// 1 = copió un cuadro más nuevo que `*seq`; 0 = nada nuevo; -1 = la captura se cortó.
int oc_capture_copy(void *handle, uint64_t *seq, uint8_t *out, size_t len) {
    OCCapture *o = (__bridge OCCapture *)handle;
    int r = 0;
    [o->_lock lock];
    if (o->_dead) r = -1;
    else if (o->_seq != *seq && len == o->_w * o->_h * 4) {
        memcpy(out, o->_buf, len);
        *seq = o->_seq;
        r = 1;
    }
    [o->_lock unlock];
    return r;
}

void oc_capture_stop(void *handle) {
    @autoreleasepool {
        OCCapture *o = CFBridgingRelease(handle);
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        [o.stream stopCaptureWithCompletionHandler:^(NSError *e) { dispatch_semaphore_signal(sem); }];
        dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, NSEC_PER_SEC));
    }
}

// ---------- Entrada ----------

static CGEventSourceRef source(void) {
    static CGEventSourceRef s;
    static dispatch_once_t once;
    dispatch_once(&once, ^{ s = CGEventSourceCreate(kCGEventSourceStateHIDSystemState); });
    return s;
}

static void post(CGEventRef e, uint64_t mods) {
    if (!e) return;
    // Las marcas se ponen enteras: un evento nuevo hereda las del anterior y, por ejemplo,
    // el «Fn» de una flecha haría que el Comando+V siguiente no pegue. Bloq Mayús se respeta.
    CGEventSetFlags(e, (CGEventGetFlags(e) & kCGEventFlagMaskAlphaShift) | mods);
    CGEventPost(kCGHIDEventTap, e);
    CFRelease(e);
}

// `type`: CGEventType. `button`: 0 izquierdo, 1 derecho, 2 medio (orden de macOS).
void oc_mouse(uint32_t type, double x, double y, uint32_t button, int64_t clicks, uint64_t mods) {
    CGEventRef e = CGEventCreateMouseEvent(source(), type, CGPointMake(x, y), button);
    if (e && clicks > 0) CGEventSetIntegerValueField(e, kCGMouseEventClickState, clicks);
    post(e, mods);
}

void oc_wheel(int32_t dy, int32_t dx, uint64_t mods) {
    post(CGEventCreateScrollWheelEvent(source(), kCGScrollEventUnitPixel, 2, dy, dx), mods);
}

void oc_key(uint16_t code, bool down, uint64_t mods) {
    post(CGEventCreateKeyboardEvent(source(), code, down), mods);
}

void oc_text(const uint16_t *utf16, size_t n) {
    for (int down = 1; down >= 0; down--) {
        CGEventRef e = CGEventCreateKeyboardEvent(source(), 0, down);
        if (e) CGEventKeyboardSetUnicodeString(e, n, utf16);
        post(e, 0);
    }
}

// ---------- Portapapeles (solo texto) ----------

int64_t oc_clip_count(void) {
    @autoreleasepool { return [NSPasteboard generalPasteboard].changeCount; }
}

// Texto en UTF-8 (se libera con free) o NULL si no hay o pasa de `max` bytes.
char *oc_clip_get(size_t max, size_t *len) {
    @autoreleasepool {
        NSString *s = [[NSPasteboard generalPasteboard] stringForType:NSPasteboardTypeString];
        NSData *d = [s dataUsingEncoding:NSUTF8StringEncoding];
        *len = d.length;
        if (!d || d.length > max) return NULL;
        char *p = malloc(d.length + 1);
        if (p) memcpy(p, d.bytes, d.length);
        return p;
    }
}

// Pone el texto y devuelve el nuevo contador (-1 si falló).
int64_t oc_clip_set(const char *utf8, size_t len) {
    @autoreleasepool {
        NSString *s = [[NSString alloc] initWithBytes:utf8 length:len encoding:NSUTF8StringEncoding];
        NSPasteboard *p = [NSPasteboard generalPasteboard];
        [p clearContents];
        return s && [p setString:s forType:NSPasteboardTypeString] ? p.changeCount : -1;
    }
}
