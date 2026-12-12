// wx widget: the weather on the desktop of every display, under every
// window: now, the next 24 hours and 7 days, in the classic look of
// mailsync's widget. Click it to open wx (the TUI, through `tui wx` when
// that launcher is there). Drag it anywhere; each display's stays where left.
//
// It reads `wx -json` every 10 minutes (and on the refresh button).
// Settings (defaults write local.wx.widget KEY VALUE):
//   wx        path of the wx binary (default: found in the usual dirs)
//   interval  seconds between refreshes (default 600)
//   theme     railscasts (default), gruvbox, classic or graphite: see Theme
//   opacity   the panel's, 0 to 1 (default 0: fully transparent)
import AppKit
import SwiftUI

// MARK: data

struct Location: Decodable { let name: String; let country: String }

struct Units: Decodable { let temp: String; let wind: String }

struct Current: Decodable {
    let time: String
    let temp, feels, humidity, wind: Double
    let code, is_day: Int
    let desc, wind_dir: String
}

struct Hour: Decodable, Identifiable {
    var id: String { time }
    let time, clock, desc: String
    let temp, precip_prob: Double
    let code, is_day: Int
}

struct Day: Decodable, Identifiable {
    var id: String { date }
    let date, desc, sunrise, sunset: String
    let min, max, precip_prob: Double
    let code: Int
}

struct Forecast: Decodable {
    let location: Location
    let units: Units
    let current: Current
    let hourly: [Hour]
    let daily: [Day]
}

enum Settings {
    static let d = UserDefaults.standard // the app's own domain: local.wx.widget
    static var interval: TimeInterval { let n = d.double(forKey: "interval"); return n >= 60 ? n : 600 }
    static var opacity: CGFloat? { d.object(forKey: "opacity") == nil ? nil : CGFloat(d.double(forKey: "opacity")) }
    static var wx: String {
        if let p = d.string(forKey: "wx") { return NSString(string: p).expandingTildeInPath }
        let home = NSHomeDirectory()
        for p in ["/usr/local/bin/wx", "/opt/homebrew/bin/wx", home + "/go/bin/wx", home + "/.local/bin/wx"]
        where FileManager.default.isExecutableFile(atPath: p) {
            return p
        }
        return "/usr/local/bin/wx"
    }
    // A GUI app's PATH is bare: aichat, kitty, tmux and friends live here.
    static let path = ["/opt/homebrew/bin", "/opt/homebrew/sbin", NSHomeDirectory() + "/.nix-profile/bin",
                       NSHomeDirectory() + "/.local/bin", "/usr/local/bin", "/usr/bin", "/bin"].joined(separator: ":")
}

// runWx runs wx with args and gives its output and stderr, off the main thread.
func runWx(_ args: [String]) async -> (Data, String, Bool) {
    await withCheckedContinuation { cont in
        DispatchQueue.global().async {
            let p = Process()
            p.executableURL = URL(fileURLWithPath: Settings.wx)
            p.arguments = args
            var env = ProcessInfo.processInfo.environment
            env["PATH"] = Settings.path
            p.environment = env
            let out = Pipe(), errp = Pipe()
            p.standardOutput = out
            p.standardError = errp
            do {
                try p.run()
                let data = out.fileHandleForReading.readDataToEndOfFile()
                let e = errp.fileHandleForReading.readDataToEndOfFile()
                p.waitUntilExit()
                cont.resume(returning: (data, String(decoding: e, as: UTF8.self), p.terminationStatus == 0))
            } catch {
                cont.resume(returning: (Data(), error.localizedDescription, false))
            }
        }
    }
}

@MainActor
final class Model: ObservableObject {
    @Published var forecast: Forecast?
    @Published var error: String?
    @Published var busy = false
    private var timer: Timer?

    func start() {
        refresh()
        timer = Timer.scheduledTimer(withTimeInterval: Settings.interval, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.refresh() }
        }
    }

    func refresh() {
        busy = true
        Task {
            let (data, why, ok) = await runWx(["-json"])
            busy = false
            guard ok else {
                error = why.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                    ? "wx -json failed (\(Settings.wx))"
                    : why.trimmingCharacters(in: .whitespacesAndNewlines)
                return
            }
            do {
                forecast = try JSONDecoder().decode(Forecast.self, from: data)
                error = nil
            } catch {
                self.error = "wx -json: unexpected output"
            }
        }
    }

    // open shows the wx TUI: through the tui launcher (its own kitty
    // window, kept alive in tmux) when there is one, else in kitty, else in
    // Terminal.
    func open() {
        let home = NSHomeDirectory()
        let tui = home + "/.local/bin/tui"
        let kitty = "/Applications/kitty.app/Contents/MacOS/kitty"
        let p = Process()
        var env = ProcessInfo.processInfo.environment
        env["PATH"] = Settings.path
        p.environment = env
        if FileManager.default.isExecutableFile(atPath: tui) {
            p.executableURL = URL(fileURLWithPath: tui)
            p.arguments = ["wx"]
        } else if FileManager.default.isExecutableFile(atPath: kitty) {
            p.executableURL = URL(fileURLWithPath: kitty)
            p.arguments = ["--title=wx", Settings.wx]
        } else {
            let script = "tell application \"Terminal\" to do script \(appleScript("exec " + sh(Settings.wx)))\ntell application \"Terminal\" to activate"
            p.executableURL = URL(fileURLWithPath: "/usr/bin/osascript")
            p.arguments = ["-e", script]
        }
        try? p.run()
    }
}

func sh(_ s: String) -> String { "'" + s.replacingOccurrences(of: "'", with: "'\\''") + "'" }
func appleScript(_ s: String) -> String {
    "\"" + s.replacingOccurrences(of: "\\", with: "\\\\").replacingOccurrences(of: "\"", with: "\\\"") + "\""
}

// MARK: view

// Theme is the widget's look, chosen with `defaults write local.wx.widget
// theme NAME`:
//   railscasts  sand-yellow temperatures, steel-blue rain, rust-orange
//               heads on its #2b2b2b (the default; as wx tui)
//   gruvbox     gold temperatures, aqua lows and rain, orange heads, warm
//               greys on gruvbox's dark panel
//   classic     mailsync's classic widget: yellow and sky blue
//   graphite    the system font, white temperatures
// All on a fully transparent panel: text straight on the wallpaper.
struct Theme {
    let monospaced: Bool
    let tint: CGFloat
    let panel: UInt32 // the panel's colour, under tint
    let temp, label, sec, ter, desc, section, rain, err: Color
    let sun, moon, cloud, fog, wet, snow: Color // sky icons
    func font(_ size: CGFloat, _ weight: Font.Weight = .regular) -> Font {
        .system(size: size, weight: weight, design: monospaced ? .monospaced : .default)
    }
    static let gruvbox = Theme(monospaced: true, tint: 0, panel: 0x282828,
        temp: hex(0xfabd2f), label: hex(0xebdbb2), sec: hex(0xa89984), ter: hex(0xa89984),
        desc: hex(0xd5c4a1), section: hex(0xfe8019), rain: hex(0x83a598), err: hex(0xfb4934),
        sun: hex(0xfabd2f), moon: hex(0xd3869b), cloud: hex(0xd5c4a1), fog: hex(0xa89984),
        wet: hex(0x83a598), snow: hex(0xebdbb2))
    static let railscasts = Theme(monospaced: true, tint: 0, panel: 0x2b2b2b,
        temp: hex(0xffc66d), label: hex(0xe6e1dc), sec: hex(0xbc9458), ter: hex(0xa09a94),
        desc: hex(0xd4cfc9), section: hex(0xcc7833), rain: hex(0x6d9cbe), err: hex(0xda4939),
        sun: hex(0xffc66d), moon: hex(0xb6b3eb), cloud: hex(0xd4cfc9), fog: hex(0xa09a94),
        wet: hex(0x6d9cbe), snow: hex(0xe6e1dc))
    static let classic = Theme(monospaced: true, tint: 0, panel: 0x393939,
        temp: hex(0xfacc15), label: .white, sec: hex(0x9ca3af), ter: hex(0x9ca3af),
        desc: hex(0xd4d4d4), section: hex(0x38bdf8), rain: hex(0x38bdf8), err: hex(0xef4444),
        sun: hex(0xfacc15), moon: hex(0xc4b5fd), cloud: hex(0xd4d4d4), fog: hex(0xa1a1aa),
        wet: hex(0x38bdf8), snow: hex(0xe0f2fe))
    static let graphite = Theme(monospaced: false, tint: 0, panel: 0x393939,
        temp: hex(0xf4f4f5), label: hex(0xe4e4e7), sec: hex(0xa1a1aa), ter: hex(0x8b8b93),
        desc: hex(0xe4e4e7), section: hex(0xfb923c), rain: hex(0x7dd3fc), err: hex(0xef4444),
        sun: hex(0xfacc15), moon: hex(0xc4b5fd), cloud: hex(0xd4d4d4), fog: hex(0xa1a1aa),
        wet: hex(0x7dd3fc), snow: hex(0xe0f2fe))
}

func hex(_ v: UInt32) -> Color {
    Color(red: Double(v >> 16 & 0xff) / 255, green: Double(v >> 8 & 0xff) / 255, blue: Double(v & 0xff) / 255)
}

var theme: Theme {
    switch Settings.d.string(forKey: "theme") {
    case "gruvbox": return .gruvbox
    case "classic": return .classic
    case "graphite": return .graphite
    default: return .railscasts
    }
}

func mono(_ size: CGFloat, _ weight: Font.Weight = .regular) -> Font { theme.font(size, weight) }

// symbol is the SF Symbol and its colour for a WMO weather code.
func symbol(_ code: Int, day: Bool = true) -> (String, Color) {
    let t = theme
    switch code {
    case 0, 1: return day ? ("sun.max.fill", t.sun) : ("moon.stars.fill", t.moon)
    case 2: return day ? ("cloud.sun.fill", t.sun) : ("cloud.moon.fill", t.moon)
    case 3: return ("cloud.fill", t.cloud)
    case 45, 48: return ("cloud.fog.fill", t.fog)
    case 51...57: return ("cloud.drizzle.fill", t.wet)
    case 65, 82: return ("cloud.heavyrain.fill", t.wet)
    case 61...67, 80...82: return ("cloud.rain.fill", t.wet)
    case 71...77, 85, 86: return ("cloud.snow.fill", t.snow)
    case 95...99: return ("cloud.bolt.rain.fill", t.sun)
    default: return ("questionmark", t.ter)
    }
}

struct Icon: View {
    let code: Int
    var day = true
    var size: CGFloat = 13
    var body: some View {
        let (name, color) = symbol(code, day: day)
        Image(systemName: name).font(.system(size: size)).foregroundStyle(color)
            .frame(width: size * 1.5, height: size * 1.2)
    }
}

func deg(_ t: Double) -> String { String(format: "%.0f°", t) }

// dayParts is ("Today", "12/09"), then ("Thu", "12/10").
func dayParts(_ date: String, _ i: Int) -> (String, String) {
    let f = DateFormatter()
    f.dateFormat = "yyyy-MM-dd"
    guard let d = f.date(from: date) else { return (date, "") }
    f.dateFormat = "MM/dd"
    let md = f.string(from: d)
    f.dateFormat = "EEE"
    return (i == 0 ? "Today" : f.string(from: d), md)
}

struct SectionHead: View {
    let title: String
    var body: some View {
        HStack(spacing: 6) {
            Text(title).font(mono(10, .bold)).foregroundStyle(theme.section)
            Rectangle().fill(theme.section.opacity(0.35)).frame(height: 1)
        }
        .padding(.top, 4)
    }
}

struct WidgetView: View {
    @ObservedObject var model: Model

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            header
            if let e = model.error {
                Text(e).font(mono(11)).foregroundStyle(theme.err).lineLimit(3)
            }
            if let f = model.forecast {
                daily(f)
                SectionHead(title: "TODAY HOURLY")
                hourly(f)
            }
        }
        .padding(.horizontal, 16).padding(.vertical, 18)
        .frame(width: 360, alignment: .topLeading) // a medium macOS desktop widget is 360
        .shadow(color: .black.opacity(0.9), radius: 2, x: 0, y: 1) // readable on any wallpaper
        .background(DragHandle(tint: Settings.opacity ?? theme.tint))
        .environment(\.colorScheme, .dark)
        .fixedSize(horizontal: false, vertical: true)
        .contentShape(Rectangle())
        .onTapGesture { model.open() }
        .help("Open wx")
    }

    // header is "5-DAY · city", the current sky and temperature on the
    // right, over a rule.
    var header: some View {
        VStack(spacing: 6) {
            HStack(alignment: .center, spacing: 6) {
                Text("5-DAY · " + (model.forecast?.location.name ?? "wx"))
                    .font(mono(12)).foregroundStyle(theme.sec).lineLimit(1)
                Spacer()
                if model.busy { ProgressView().controlSize(.mini) }
                if let f = model.forecast {
                    Icon(code: f.current.code, day: f.current.is_day == 1, size: 15)
                    Text(deg(f.current.temp) + f.units.temp.replacingOccurrences(of: "°", with: ""))
                        .font(mono(14, .bold)).foregroundStyle(theme.temp)
                }
            }
            Rectangle().fill(theme.sec.opacity(0.35)).frame(height: 1)
        }
    }

    // daily is the next 5 days side by side: name, date, sky, high/low, rain.
    func daily(_ f: Forecast) -> some View {
        HStack(alignment: .top, spacing: 0) {
            ForEach(Array(f.daily.prefix(5).enumerated()), id: \.element.id) { i, d in
                let (name, md) = dayParts(d.date, i)
                VStack(spacing: 4) {
                    Text(name).font(mono(13, .bold)).foregroundStyle(theme.label)
                    Text(md).font(mono(11)).foregroundStyle(theme.ter)
                    Icon(code: d.code, size: 18)
                    HStack(spacing: 0) {
                        Text(deg(d.max)).foregroundStyle(theme.temp)
                        Text("/").foregroundStyle(theme.ter)
                        Text(deg(d.min)).foregroundStyle(theme.rain)
                    }
                    .font(mono(12, .semibold)).lineLimit(1).fixedSize()
                    Text("\(Int(d.precip_prob))%").font(mono(11)).foregroundStyle(theme.rain)
                }
                .frame(maxWidth: .infinity)
                .help(d.desc)
            }
        }
    }

    // hourly is the next 8 hours: time, sky, temperature, rain.
    func hourly(_ f: Forecast) -> some View {
        HStack(alignment: .top, spacing: 0) {
            ForEach(Array(f.hourly.prefix(8).enumerated()), id: \.element.id) { i, h in
                VStack(spacing: 4) {
                    Text(i == 0 ? "Now" : h.clock).font(mono(10, i == 0 ? .bold : .regular))
                        .foregroundStyle(i == 0 ? theme.label : theme.ter).lineLimit(1).fixedSize()
                    Icon(code: h.code, day: h.is_day == 1, size: 15)
                    Text(deg(h.temp)).font(mono(12, .bold)).foregroundStyle(theme.temp)
                    Text("\(Int(h.precip_prob))%").font(mono(10)).foregroundStyle(theme.rain)
                }
                .frame(maxWidth: .infinity)
                .help(h.desc)
            }
        }
    }
}

// DragHandle moves the window when dragged: everywhere but what is clicked.
// It is filled, barely: the window server lets clicks on fully transparent
// pixels through to the desktop.
struct DragHandle: NSViewRepresentable {
    var tint: CGFloat = 0
    final class V: NSView {
        var tint: CGFloat = 0 { didSet { if tint != oldValue { needsDisplay = true } } }
        override func draw(_ r: NSRect) {
            let c = theme.panel
            NSColor(red: CGFloat(c >> 16 & 0xff) / 255, green: CGFloat(c >> 8 & 0xff) / 255, blue: CGFloat(c & 0xff) / 255,
                    alpha: max(tint, 0.02)).setFill()
            NSBezierPath(roundedRect: bounds, xRadius: panelRadius, yRadius: panelRadius).fill()
        }
        override var mouseDownCanMoveWindow: Bool { true }
        override func mouseDown(with e: NSEvent) { window?.performDrag(with: e) }
    }
    func makeNSView(context: Context) -> V { let v = V(); v.tint = tint; return v }
    func updateNSView(_ v: V, context: Context) { v.tint = tint }
}

// MARK: window

// Host takes the first click: the widget's app is never active, and a
// click that only activated it would be lost.
final class Host<V: View>: NSHostingView<V> {
    override func acceptsFirstMouse(for e: NSEvent?) -> Bool { true }
}

// DesktopWindow sits on the desktop, under every window, on every Space.
final class DesktopWindow: NSWindow {
    var displayID: CGDirectDisplayID = 0 // the display it belongs to
    var placeKey = ""                    // where its place is kept
    override var canBecomeKey: Bool { true }
}

let panelRadius: CGFloat = 14

@main @MainActor
final class App: NSObject, NSApplicationDelegate {
    var windows: [CGDirectDisplayID: DesktopWindow] = [:] // one per display
    let model = Model()

    static func main() {
        let app = NSApplication.shared
        let d = App()
        app.delegate = d
        app.setActivationPolicy(.accessory) // no Dock icon, no menu bar
        app.run()
    }

    func applicationDidFinishLaunching(_ n: Notification) {
        layout()
        NotificationCenter.default.addObserver(forName: NSApplication.didChangeScreenParametersNotification, object: nil, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated { self?.layout() }
        }
        model.start()
        Timer.scheduledTimer(withTimeInterval: 0.5, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.windows.values.forEach { self?.fit($0) } }
        }
    }

    // layout puts a widget on every display, and takes it off displays gone.
    func layout() {
        var seen = Set<CGDirectDisplayID>()
        for screen in NSScreen.screens {
            guard let id = screen.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? CGDirectDisplayID else { continue }
            seen.insert(id)
            if windows[id] == nil {
                windows[id] = makeWindow(on: screen, id: id)
            }
        }
        for (id, w) in windows where !seen.contains(id) {
            w.orderOut(nil)
            windows[id] = nil
        }
    }

    func makeWindow(on screen: NSScreen, id: CGDirectDisplayID) -> DesktopWindow {
        let host = Host(rootView: WidgetView(model: model))
        host.sizingOptions = [.intrinsicContentSize]
        let window = DesktopWindow(contentRect: NSRect(x: 0, y: 0, width: 360, height: 300),
                                   styleMask: [.borderless], backing: .buffered, defer: false)
        window.contentView = host
        window.isOpaque = false
        window.backgroundColor = .clear
        window.hasShadow = false
        window.level = NSWindow.Level(rawValue: Int(CGWindowLevelForKey(.desktopIconWindow)) + 1)
        window.collectionBehavior = [.canJoinAllSpaces, .stationary, .ignoresCycle]
        window.isMovableByWindowBackground = true
        window.displayID = id
        window.placeKey = placeKey(id)
        let v = screen.visibleFrame
        // Top left by default, out of the way of mailsync's widget (top right).
        window.setFrameOrigin(place(window, on: screen,
                                    old: [id == CGMainDisplayID() ? "wx-widget" : "wx-widget-\(id)"],
                                    dflt: NSPoint(x: v.minX + 40, y: v.maxY - 40 - window.frame.height)))
        keepPlace(window)
        window.orderFront(nil)
        host.postsFrameChangedNotifications = true
        NotificationCenter.default.addObserver(forName: NSView.frameDidChangeNotification, object: host, queue: .main) { [weak self, weak window] _ in
            MainActor.assumeIsolated { if let window { self?.fit(window) } }
        }
        return window
    }

    // place is where the widget goes on screen: where it was left, from
    // the display's corner (so it holds wherever the display is arranged),
    // kept on the screen; else dflt. A place kept by AppKit's autosave
    // before ("x y w h  screen x y w h", under old) is carried over.
    func place(_ w: DesktopWindow, on screen: NSScreen, old: [String], dflt: NSPoint) -> NSPoint {
        let f = screen.frame, v = screen.visibleFrame, d = UserDefaults.standard
        var p = dflt
        if let kept = d.string(forKey: w.placeKey)?.split(separator: " ").compactMap({ Double($0) }), kept.count == 2 {
            p = NSPoint(x: f.minX + kept[0], y: f.minY + kept[1])
        } else if let o = old.lazy.compactMap({ d.string(forKey: "NSWindow Frame \($0)") }).first?
                    .split(separator: " ").compactMap({ Double($0) }), o.count >= 6 {
            p = NSPoint(x: f.minX + o[0] - o[4], y: f.minY + o[1] - o[5])
        }
        p.x = min(max(p.x, v.minX), v.maxX - w.frame.width)
        p.y = max(min(p.y, v.maxY - w.frame.height), v.minY)
        return p
    }

    // keepPlace keeps each move of w, but only while it is on its own
    // display: a display switched off (or to another computer) has macOS
    // move the widget onto the one left before it is taken away, and
    // AppKit's autosave kept that spot as the gone display's place.
    func keepPlace(_ w: DesktopWindow) {
        NotificationCenter.default.addObserver(forName: NSWindow.didMoveNotification, object: w, queue: .main) { n in
            MainActor.assumeIsolated {
                guard let w = n.object as? DesktopWindow, let sc = w.screen,
                      sc.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? CGDirectDisplayID == w.displayID else { return }
                let f = sc.frame
                UserDefaults.standard.set("\(w.frame.minX - f.minX) \(w.frame.minY - f.minY)", forKey: w.placeKey)
            }
        }
    }

    // placeKey: a display's widget's place, by the display's UUID, which
    // outlives a restart (its CGDirectDisplayID does not).
    func placeKey(_ id: CGDirectDisplayID) -> String {
        "place-" + (displayUUID(id) ?? "\(id)")
    }

    func displayUUID(_ id: CGDirectDisplayID) -> String? {
        guard let uuid = CGDisplayCreateUUIDFromDisplayID(id)?.takeRetainedValue() else { return nil }
        return CFUUIDCreateString(nil, uuid) as String?
    }

    // fit sizes the window to the panel, its bottom edge fixed, on its screen.
    func fit(_ window: NSWindow) {
        guard let host = window.contentView else { return }
        let want = host.fittingSize
        var f = window.frame
        if abs(f.height - want.height) < 1 && abs(f.width - want.width) < 1 { return }
        f.size = want
        if let v = (window.screen ?? NSScreen.main)?.visibleFrame {
            f.origin.x = min(max(f.origin.x, v.minX), v.maxX - f.width)
            f.origin.y = max(min(f.origin.y, v.maxY - f.height), v.minY)
        }
        window.setFrame(f, display: true)
    }
}
