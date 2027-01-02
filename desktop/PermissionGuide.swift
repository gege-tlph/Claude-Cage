import Cocoa

/// What a host plugin needs macOS to allow. The plugin's program is started by
/// the backend, and macOS counts both as this App (also after the App that
/// started the backend has quit), so the permission is the App's.
enum CagePermission: String, CaseIterable {
    // In the order the guide asks for them. The names are those a plugin
    // declares (internal/hostbridge KnownPermissions).
    case input, screen

    static let screenQuestion = "--screen-recording-allowed"

    var pane: URL {
        URL(string: "x-apple.systempreferences:com.apple.settings.PrivacySecurity.extension?" + (self == .input ? "Privacy_Accessibility" : "Privacy_ScreenCapture"))!
    }
    var use: String { CageLanguage.text(self == .input ? "用来控制键盘和鼠标" : "用来查看屏幕") }
    var allowed: String { CageLanguage.text(self == .input ? "辅助功能已允许" : "录屏已允许") }

    static func parse(_ value: Any?) -> [CagePermission] {
        let names = value as? [String] ?? []
        return allCases.filter { names.contains($0.rawValue) }
    }

    // A process keeps the answer about screen recording it got first, so each
    // question has a new one. It belongs to this App as a plugin's program does.
    static func answerScreenQuestion(_ arguments: [String]) {
        if arguments == [screenQuestion] { exit(CGPreflightScreenCaptureAccess() ? 0 : 1) }
    }
    static func status(_ reply: @escaping ([CagePermission: Bool]) -> Void) {
        let input = inputAllowed
        let process = Process()
        process.executableURL = Bundle.main.executableURL
        process.arguments = [screenQuestion]
        process.standardOutput = FileHandle.nullDevice; process.standardError = FileHandle.nullDevice
        process.terminationHandler = { ended in
            let screen = ended.terminationReason == .exit && ended.terminationStatus == 0
            DispatchQueue.main.async { reply([.input: input, .screen: screen]) }
        }
        do { try process.run() } catch { reply([.input: input, .screen: false]); return }
        // One that hangs is ended, and answers no: the next is asked afresh.
        DispatchQueue.main.asyncAfter(deadline: .now() + 3) { if process.isRunning { kill(process.processIdentifier, SIGKILL) } }
    }
    // Accessibility allows both; in a process that runs already, macOS renews
    // now one of the two answers first, now the other.
    static var inputAllowed: Bool { AXIsProcessTrusted() || CGPreflightPostEventAccess() }
}

/// The plugin whose guide was on when System Settings quit the App to open it
/// again: the page goes back to it, where the user sees what is allowed now.
/// Kept only for that one start, and for ten minutes.
enum CageGuideReturn {
    private static let key = "cage.permissionGuide"
    static func keep(_ plugin: String?, in defaults: UserDefaults = .standard, at now: Date = Date()) {
        guard let plugin else { return }
        defaults.set(["plugin": plugin, "at": now.timeIntervalSince1970] as [String: Any], forKey: key)
    }
    static func take(from defaults: UserDefaults = .standard, at now: Date = Date()) -> String? {
        defer { defaults.removeObject(forKey: key) }
        guard let kept = defaults.dictionary(forKey: key), let at = kept["at"] as? TimeInterval, (0...600).contains(now.timeIntervalSince1970 - at) else { return nil }
        return kept["plugin"] as? String
    }
}

/// Where the guide stands. Without AppKit, for the tests.
struct CageGuideSteps: Equatable {
    let all: [CagePermission]
    private(set) var at = 0
    private(set) var done = false

    // What is allowed already is not asked for; nil when nothing is left.
    init?(_ needs: [CagePermission], allowed: [CagePermission: Bool]) {
        all = CagePermission.allCases.filter { needs.contains($0) && allowed[$0] != true }
        if all.isEmpty { return nil }
    }
    var now: CagePermission { all[at] }
    var isLast: Bool { at == all.count - 1 }
    // True when this answer finishes the step shown.
    mutating func heard(_ allowed: [CagePermission: Bool]) -> Bool {
        guard !done, allowed[now] == true else { return false }
        done = true
        return true
    }
    // The next one that is still to be allowed; false at the end.
    mutating func next(_ allowed: [CagePermission: Bool]) -> Bool {
        repeat { at += 1 } while at < all.count && allowed[all[at]] == true
        if at >= all.count { at = all.count - 1; return false }
        done = false
        return true
    }
}

/// The card's place: on the lower edge of the System Settings window, by its
/// right side, and always wholly on the screen.
enum CageGuidePlace {
    static let size = NSSize(width: 480, height: 141)
    static let overlap: CGFloat = 26, outside: CGFloat = 4, margin: CGFloat = 10

    static func origin(settings: NSRect, screen: NSRect) -> NSPoint {
        let x = settings.maxX + outside - size.width, y = settings.minY + overlap - size.height
        return NSPoint(x: min(max(x, screen.minX + margin), screen.maxX - size.width - margin).rounded(),
                       y: min(max(y, screen.minY + margin), screen.maxY - size.height - margin).rounded())
    }
    // Towards its place, sixty times a second: a window that the user moves
    // takes the card along, and one that jumps lets it glide over.
    static func step(from: NSPoint, to: NSPoint) -> NSPoint {
        let x = to.x - from.x, y = to.y - from.y
        // The last of it at once: windows stand on whole points only.
        if abs(x) < 4 && abs(y) < 4 { return to }
        return NSPoint(x: (from.x + x * 0.4).rounded(), y: (from.y + y * 0.4).rounded())
    }
    // System Settings has more than one window now and then, such as one that
    // asks something: the card stays with the one it is on, and is away while
    // that one is, in the Dock or on another desktop.
    static func pick(_ windows: [(number: Int, frame: NSRect)], known: Int?, exists: (Int) -> Bool) -> (number: Int, frame: NSRect)? {
        if let known, let same = windows.first(where: { $0.number == known }) { return same }
        if let known, exists(known) { return nil }
        return windows.filter { $0.frame.height > 200 && $0.frame.width > 300 }.max { $0.frame.width * $0.frame.height < $1.frame.width * $1.frame.height }
    }
    // CoreGraphics counts from the top of the first screen, AppKit from its bottom.
    static func flipped(_ rect: CGRect, firstScreenHeight: CGFloat) -> NSRect {
        NSRect(x: rect.minX, y: firstScreenHeight - rect.maxY, width: rect.width, height: rect.height)
    }
}

/// Whether the card shows, from what is seen of System Settings sixty times a
/// second. What macOS says of other Apps is wrong for a moment now and then, so
/// nothing that lasts only a moment hides the card.
struct CageGuideWatch {
    enum Doing: Equatable { case wait, show(NSRect), hide, comeBack, end }
    // System Settings may take long to open the first time; closed, it may be
    // opened again; and a window may be missing from a list.
    static let opening: TimeInterval = 30, closed: TimeInterval = 60, moment: TimeInterval = 0.4
    private var opened: Date, seen = false, missing: Date?, gone: Date?

    init(_ now: Date) { opened = now }
    mutating func opens(_ now: Date) { opened = now; gone = nil }
    mutating func look(_ now: Date, runs: Bool, window: NSRect?, inUse: Bool) -> Doing {
        guard runs else {
            missing = nil
            guard seen else { return now.timeIntervalSince(opened) > Self.opening ? .end : .hide }
            if gone == nil { gone = now }
            return now.timeIntervalSince(gone!) > Self.closed ? .end : .hide
        }
        if gone != nil { opens(now); return .comeBack }
        if let window, inUse { missing = nil; seen = true; return .show(window) }
        if missing == nil { missing = now }
        return now.timeIntervalSince(missing!) > Self.moment ? .hide : .wait
    }
}

/// What the guide needs of macOS; the tests put their own in its place.
struct CageGuideWorld {
    var settings = "com.apple.systempreferences"
    var status: (@escaping ([CagePermission: Bool]) -> Void) -> Void = CagePermission.status
    var inputAllowed: () -> Bool = { CagePermission.inputAllowed }
    var open: (CagePermission) -> Void = { NSWorkspace.shared.open($0.pane) }
}

/// Goes with the user through System Settings: opens the right pane and shows a
/// card on its window, from which the App is dragged into the list. It ends by
/// itself when everything is allowed, or when System Settings stays closed.
final class CagePermissionGuide: NSObject {
    private let app: URL, icon: NSImage, world: CageGuideWorld
    private let changed: ([CagePermission: Bool]) -> Void
    private var steps: CageGuideSteps?
    private var allowed: [CagePermission: Bool] = [:]
    private var panel: NSPanel?, arrow: NSPanel?
    private var card: CageGuideCard?
    private var timer: Timer?
    private var watch = CageGuideWatch(Date()), settingsPID: pid_t?, settingsWindow: Int?
    private var starting = false, asking = false, lastAsked = Date.distantPast
    private var shown = false, appeared: CagePermission?, letGo: Date?

    init(app: URL, icon: NSImage, world: CageGuideWorld = CageGuideWorld(), changed: @escaping ([CagePermission: Bool]) -> Void) {
        self.app = app; self.icon = icon; self.world = world; self.changed = changed
    }

    var active: Bool { steps != nil }

    func start(_ needs: [CagePermission]) {
        // Pressed again, it brings the pane back.
        if active { open(); return }
        guard !starting else { return }
        starting = true
        world.status { [self] allowed in
            starting = false
            tell(allowed)
            guard let steps = CageGuideSteps(needs, allowed: allowed) else { return }
            self.steps = steps
            makeCard()
            watch = CageGuideWatch(Date())
            open()
            let timer = Timer(timeInterval: 1.0 / 60, repeats: true) { [weak self] _ in self?.follow() }
            RunLoop.main.add(timer, forMode: .common)
            self.timer = timer
        }
    }

    func end() {
        timer?.invalidate(); timer = nil
        steps = nil
        let old = [panel, arrow].compactMap { $0 }
        panel = nil; arrow = nil; card = nil; shown = false; appeared = nil; letGo = nil; settingsPID = nil; settingsWindow = nil; asking = false
        fade(old, to: 0, seconds: 0.18) { old.forEach { $0.orderOut(nil) } }
    }

    private func tell(_ value: [CagePermission: Bool]) {
        guard value != allowed else { return }
        allowed = value
        changed(value)
    }
    private func open() {
        watch.opens(Date())
        world.open(steps!.now)
    }

    private func makeCard() {
        let dark = UserDefaults.standard.string(forKey: "AppleInterfaceStyle") == "Dark"
        func window(_ size: NSSize) -> NSPanel {
            let panel = NSPanel(contentRect: NSRect(origin: .zero, size: size), styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: false)
            // That of macOS, whose window it stands on, not the workbench's own.
            panel.appearance = NSAppearance(named: dark ? .darkAqua : .aqua)
            panel.isOpaque = false; panel.backgroundColor = .clear
            panel.level = .floating; panel.isFloatingPanel = true; panel.hidesOnDeactivate = false
            panel.collectionBehavior = [.moveToActiveSpace, .fullScreenAuxiliary, .ignoresCycle]
            panel.isReleasedWhenClosed = false; panel.alphaValue = 0
            return panel
        }
        let panel = window(CageGuidePlace.size), arrow = window(CageGuideArrow.size)
        let card = CageGuideCard(app: app, icon: icon, steps: steps!, close: { [weak self] in self?.end() }, dragging: { [weak self] in self?.dragging($0) })
        panel.contentView = card
        panel.hasShadow = true
        arrow.contentView = CageGuideArrow()
        arrow.ignoresMouseEvents = true; arrow.hasShadow = false
        self.panel = panel; self.arrow = arrow; self.card = card
    }

    // System Settings has the window in front; a question of macOS over it, such
    // as the one for the password, belongs to no ordinary App.
    private func inUse(_ front: NSRunningApplication?) -> Bool {
        guard let front else { return true }
        return front.bundleIdentifier == world.settings || front.activationPolicy != .regular
    }
    // macOS lists no System Settings now and then although it runs (seen after
    // two seconds as well as after minutes): only the end of its process counts.
    static func settingsProcess(listed: pid_t?, known: pid_t?, runs: (pid_t) -> Bool = { kill($0, 0) == 0 }) -> pid_t? {
        listed ?? known.flatMap { runs($0) ? $0 : nil }
    }
    // Also one that is not on the screen now.
    private static func exists(_ window: Int) -> Bool {
        var number = UnsafeRawPointer(bitPattern: window)
        guard let list = withUnsafeMutablePointer(to: &number, { CFArrayCreate(nil, $0, 1, nil) }) else { return false }
        return (CGWindowListCreateDescriptionFromArray(list) as? [Any])?.isEmpty == false
    }
    private static func windows(of pid: pid_t) -> [(number: Int, frame: NSRect)] {
        let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] ?? []
        let height = NSScreen.screens.first?.frame.height ?? 0
        return list.compactMap { entry in
            guard entry[kCGWindowOwnerPID as String] as? pid_t == pid, entry[kCGWindowLayer as String] as? Int == 0, let number = entry[kCGWindowNumber as String] as? Int,
                  let bounds = entry[kCGWindowBounds as String] as? NSDictionary, let rect = CGRect(dictionaryRepresentation: bounds) else { return nil }
            return (number, CageGuidePlace.flipped(rect, firstScreenHeight: height))
        }
    }

    private func follow() {
        guard steps != nil else { return }
        ask()
        settingsPID = Self.settingsProcess(listed: NSRunningApplication.runningApplications(withBundleIdentifier: world.settings).first { !$0.isTerminated }?.processIdentifier, known: settingsPID)
        // Held by the pointer, the card stays where it was taken from. A drag
        // whose end never came does not hold it for good.
        if let card, card.held {
            if NSEvent.pressedMouseButtons & 1 != 0 { letGo = nil; return }
            if letGo == nil { letGo = Date() }
            guard Date().timeIntervalSince(letGo!) > 1.5 else { return }
            card.release()
        }
        letGo = nil
        if settingsPID == nil { settingsWindow = nil }
        let window = settingsPID.flatMap { CageGuidePlace.pick(Self.windows(of: $0), known: settingsWindow, exists: Self.exists) }
        settingsWindow = window?.number ?? settingsWindow
        switch watch.look(Date(), runs: settingsPID != nil, window: window?.frame, inUse: inUse(NSWorkspace.shared.frontmostApplication)) {
        case .wait: break
        case .hide: hide()
        case .end: end()
        case .comeBack: open()
        case .show(let frame): show(by: frame)
        }
    }
    private func hide() {
        guard shown, let panel, let arrow else { return }
        shown = false
        fade([panel, arrow], to: 0, seconds: 0.12) { [weak self] in if self?.shown == false { panel.orderOut(nil); arrow.orderOut(nil) } }
    }
    private func show(by frame: NSRect) {
        guard let panel, let arrow else { return }
        let screen = (NSScreen.screens.first { $0.frame.contains(NSPoint(x: frame.midX, y: frame.midY)) } ?? NSScreen.main)?.visibleFrame ?? frame
        let place = CageGuidePlace.origin(settings: frame, screen: screen)
        let origin = shown && !CageGuideMotion.reduced ? CageGuidePlace.step(from: panel.frame.origin, to: place) : place
        if panel.frame.origin != origin { panel.setFrameOrigin(origin) }
        let tip = NSPoint(x: origin.x + 298, y: origin.y + CageGuidePlace.size.height - 50)
        if arrow.frame.origin != tip { arrow.setFrameOrigin(tip) }
        if !shown { appear() }
    }
    // It comes up and draws its arrow once for each step; after the user was in
    // another App it is just there again.
    private func appear() {
        guard let panel, let arrow, let card, let steps else { return }
        shown = true
        let first = appeared != steps.now
        appeared = steps.now
        panel.orderFrontRegardless(); arrow.orderFrontRegardless()
        panel.invalidateShadow()
        if first { card.rise() }
        fade([panel], to: 1, seconds: first ? 0.3 : 0.12)
        showArrow(drawn: first)
    }
    private func showArrow(drawn: Bool = true) {
        guard shown, let arrow, steps?.done == false, card?.held == false else { return }
        if drawn { arrow.alphaValue = 1; (arrow.contentView as? CageGuideArrow)?.draw() } else { fade([arrow], to: 1, seconds: 0.12) }
    }
    private func dragging(_ state: CageGuideDrag) {
        guard let arrow, steps?.done == false else { return }
        switch state {
        case .begun: card?.ask(); fade([arrow], to: 0, seconds: 0.16)
        case .ended: showArrow()
        // Not while macOS still asks for the password.
        case .noEffect:
            guard NSWorkspace.shared.frontmostApplication?.bundleIdentifier == world.settings else {
                DispatchQueue.main.asyncAfter(deadline: .now() + 3) { [weak self, card] in if let self, self.card === card, card?.held == false { self.dragging(.noEffect) } }
                return
            }
            card?.askAgain()
        case .clicked: open()
        }
    }

    private func ask() {
        // Accessibility is known here at once; the other needs a process each time.
        let waits = steps?.now == .input && !world.inputAllowed()
        guard !asking, Date().timeIntervalSince(lastAsked) > (waits ? 5 : 0.7) else { return }
        asking = true; lastAsked = Date()
        world.status { [weak self, card] allowed in
            // The answer to an earlier guide is not for this one.
            guard let self, self.active, self.card === card else { return }
            self.asking = false
            self.tell(allowed)
            if self.steps?.heard(allowed) == true { self.finishStep() }
        }
    }
    private func finishStep() {
        guard let steps, let card, let arrow else { return }
        fade([arrow], to: 0, seconds: 0.16)
        card.show(steps)
        panel?.invalidateShadow()
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.7) { [weak self] in
            guard let self, self.active, self.card === card else { return }
            guard self.steps!.next(self.allowed) else { self.end(); return }
            card.show(self.steps!)
            self.open()
            self.showArrow()
        }
    }

    private func fade(_ windows: [NSWindow], to alpha: CGFloat, seconds: TimeInterval, _ completion: @escaping () -> Void = {}) {
        NSAnimationContext.runAnimationGroup({ context in
            context.duration = CageGuideMotion.reduced ? 0 : seconds
            windows.forEach { $0.animator().alphaValue = alpha }
        }, completionHandler: completion)
    }
}

/// What becomes of the App's tile. noEffect: the list took it, but macOS does
/// not allow it: it keeps an entry of a version with another signature, as
/// every test build has, which has to go first. clicked: pressed without a
/// drag, which brings the pane with the list back.
enum CageGuideDrag { case begun, ended, noEffect, clicked }

enum CageGuideMotion {
    static var reduced: Bool { NSWorkspace.shared.accessibilityDisplayShouldReduceMotion }
    static let out = CAMediaTimingFunction(controlPoints: 0.22, 1, 0.36, 1)

    static func stroke(_ layer: CAShapeLayer, seconds: TimeInterval, after delay: TimeInterval) {
        layer.removeAllAnimations()
        guard !reduced else { return }
        let animation = CABasicAnimation(keyPath: "strokeEnd")
        animation.fromValue = 0; animation.toValue = 1; animation.duration = seconds
        animation.beginTime = CACurrentMediaTime() + delay; animation.fillMode = .backwards
        animation.timingFunction = CAMediaTimingFunction(name: .easeOut)
        layer.add(animation, forKey: "draw")
    }
    // Comes up from a little below, as it appears.
    static func rise(_ layer: CALayer?, seconds: TimeInterval, after delay: TimeInterval = 0) {
        guard let layer, !reduced else { return }
        let move = CABasicAnimation(keyPath: "transform.translation.y")
        move.fromValue = layer.isGeometryFlipped || layer.contentsAreFlipped() ? 14 : -14; move.toValue = 0
        let appear = CABasicAnimation(keyPath: "opacity")
        appear.fromValue = 0; appear.toValue = 1
        let both = CAAnimationGroup()
        // Their own length is 0.25 seconds otherwise.
        move.duration = seconds; appear.duration = seconds
        both.animations = [move, appear]; both.duration = seconds; both.timingFunction = out
        both.beginTime = CACurrentMediaTime() + delay; both.fillMode = .backwards
        layer.add(both, forKey: "rise")
    }
}

/// The colors of the card, by the appearance of macOS.
private struct CageGuideColors {
    let dark: Bool
    init(_ appearance: NSAppearance) { dark = appearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua }
    private func rgb(_ light: UInt32, _ dark: UInt32, _ alpha: CGFloat = 1) -> NSColor {
        let hex = self.dark ? dark : light
        return NSColor(srgbRed: CGFloat(hex >> 16 & 255) / 255, green: CGFloat(hex >> 8 & 255) / 255, blue: CGFloat(hex & 255) / 255, alpha: alpha)
    }
    var paper: NSColor { rgb(0xffffff, 0x2c2c30, dark ? 0.9 : 0.86) }
    var tile: NSColor { rgb(0xfaf6f1, 0x38353a) }
    var line: NSColor { NSColor(white: dark ? 1 : 0, alpha: dark ? 0.12 : 0.08) }
    var ink: NSColor { rgb(0x1d1d1f, 0xf0f0f2) }
    var muted: NSColor { rgb(0x6e6e73, 0xa0a0a6) }
    var off: NSColor { rgb(0xd9d9de, 0x55555b) }
    var orange: NSColor { rgb(0xf07040, 0xf07040) }
    var arrow: NSColor { rgb(0xe0622f, 0xff9066) }
    var success: NSColor { rgb(0x27835c, 0x5cc08f) }
}

private class CageGuideView: NSView {
    override var isFlipped: Bool { true }
    override init(frame: NSRect) { super.init(frame: frame); wantsLayer = true }
    required init?(coder: NSCoder) { nil }
    fileprivate var colors: CageGuideColors { CageGuideColors(effectiveAppearance) }
}

/// The card: a title, the steps, and the App's tile to drag.
private final class CageGuideCard: CageGuideView {
    private let title = NSTextField(labelWithString: "")
    private let content = CageGuideView(frame: NSRect(origin: .zero, size: CageGuidePlace.size))
    private let backdrop = NSVisualEffectView(), paper = CageGuideView(frame: .zero)
    private let dots = CageGuideDots(frame: .zero), tile: CageGuideTile, done = CageGuideDone(frame: NSRect(x: 18, y: 51, width: 444, height: 72))
    private let close = CageGuideClose(frame: NSRect(x: 441, y: 15, width: 24, height: 24))
    private let closed: () -> Void
    var held: Bool { tile.held }
    func release() { tile.release() }

    init(app: URL, icon: NSImage, steps: CageGuideSteps, close: @escaping () -> Void, dragging: @escaping (CageGuideDrag) -> Void) {
        closed = close
        tile = CageGuideTile(app: app, icon: icon, dragging: dragging)
        super.init(frame: NSRect(origin: .zero, size: CageGuidePlace.size))
        layer?.cornerRadius = 18; layer?.cornerCurve = .continuous; layer?.masksToBounds = true
        backdrop.frame = bounds; backdrop.material = .popover; backdrop.blendingMode = .behindWindow; backdrop.state = .active
        // The corners are cut out of the blur itself, which the window's shadow follows.
        backdrop.maskImage = Self.corners
        paper.frame = bounds
        addSubview(backdrop); addSubview(paper); addSubview(content)

        title.font = .systemFont(ofSize: 15.5, weight: .semibold)
        title.frame = NSRect(x: 16, y: 17, width: 350, height: 20)
        dots.frame = NSRect(x: 380, y: 24, width: 52, height: 6)
        tile.frame = NSRect(x: 18, y: 51, width: 444, height: 72)
        self.close.press = { [weak self] in self?.closed() }
        for view in [title, dots, self.close, tile, done] as [NSView] { content.addSubview(view) }
        show(steps, animated: false)
    }
    required init?(coder: NSCoder) { nil }

    private static let corners: NSImage = {
        let radius: CGFloat = 18, image = NSImage(size: NSSize(width: 2 * radius + 1, height: 2 * radius + 1), flipped: false) { NSColor.black.setFill(); NSBezierPath(roundedRect: $0, xRadius: radius, yRadius: radius).fill(); return true }
        image.capInsets = NSEdgeInsets(top: radius, left: radius, bottom: radius, right: radius); image.resizingMode = .stretch
        return image
    }()

    func rise() { CageGuideMotion.rise(content.layer, seconds: 0.42) }
    func ask() { title.stringValue = CageLanguage.text("把它拖到上面的列表里") }
    func askAgain() { title.stringValue = CageLanguage.text("没生效？先选中 Cage lite 点 −，再拖一次") }
    func show(_ steps: CageGuideSteps, animated: Bool = true) {
        title.stringValue = CageLanguage.text(steps.done ? "好了" : "把它拖到上面的列表里")
        dots.show(steps.all.count, at: steps.at, animated: animated)
        tile.isHidden = steps.done; done.isHidden = !steps.done
        tile.use = steps.now.use
        tile.settle()
        if steps.done { done.show(steps.now.allowed, next: steps.isLast ? "" : CageLanguage.text("接着允许录屏…")) }
        NSAccessibility.post(element: window ?? self, notification: .announcementRequested, userInfo: [.announcement: steps.done ? steps.now.allowed : title.stringValue, .priority: NSAccessibilityPriorityLevel.high.rawValue])
    }
    override func updateLayer() {
        paper.layer?.backgroundColor = colors.paper.cgColor
        layer?.borderWidth = 1; layer?.borderColor = colors.line.cgColor
        title.textColor = colors.ink
    }
    override var wantsUpdateLayer: Bool { true }
}

/// Which step this is, when there is more than one.
private final class CageGuideDots: CageGuideView {
    private var marks: [CALayer] = []
    func show(_ count: Int, at now: Int, animated: Bool) {
        isHidden = count < 2
        setAccessibilityElement(!isHidden); setAccessibilityRole(.image)
        setAccessibilityLabel(CageLanguage.text("第 {0} 步，共 {1} 步").replacingOccurrences(of: "{0}", with: String(now + 1)).replacingOccurrences(of: "{1}", with: String(count)))
        while marks.count < count { let mark = CALayer(); mark.cornerRadius = 3; mark.anchorPoint = .zero; layer?.addSublayer(mark); marks.append(mark) }
        CATransaction.begin()
        CATransaction.setDisableActions(!animated || CageGuideMotion.reduced); CATransaction.setAnimationDuration(0.22)
        var right = bounds.width
        for index in (0..<count).reversed() {
            let width: CGFloat = index == now ? 17 : 6
            marks[index].frame = CGRect(x: right - width, y: 0, width: width, height: 6)
            marks[index].backgroundColor = (index <= now ? colors.orange : colors.off).cgColor
            right -= width + 5
        }
        CATransaction.commit()
    }
}

private final class CageGuideClose: CageGuideView {
    var press: () -> Void = {}
    private var over = false { didSet { needsDisplay = true } }
    override func updateTrackingAreas() {
        trackingAreas.forEach(removeTrackingArea)
        addTrackingArea(NSTrackingArea(rect: bounds, options: [.mouseEnteredAndExited, .activeAlways], owner: self))
    }
    override func mouseEntered(with event: NSEvent) { over = true }
    override func mouseExited(with event: NSEvent) { over = false }
    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }
    override func mouseDown(with event: NSEvent) {}
    override func mouseUp(with event: NSEvent) { if bounds.contains(convert(event.locationInWindow, from: nil)) { press() } }
    override func isAccessibilityElement() -> Bool { true }
    override func accessibilityRole() -> NSAccessibility.Role? { .button }
    override func accessibilityLabel() -> String? { CageLanguage.text("关闭引导") }
    override func accessibilityPerformPress() -> Bool { press(); return true }
    override func draw(_ dirtyRect: NSRect) {
        if over { colors.line.setFill(); NSBezierPath(ovalIn: bounds).fill() }
        let cross = NSBezierPath(), middle = NSPoint(x: bounds.midX, y: bounds.midY)
        cross.lineWidth = 1.4; cross.lineCapStyle = .round
        for side in [-3.5, 3.5] as [CGFloat] { cross.move(to: NSPoint(x: middle.x - side, y: middle.y - 3.5)); cross.line(to: NSPoint(x: middle.x + side, y: middle.y + 3.5)) }
        colors.muted.setStroke(); cross.stroke()
    }
}

/// The App as the user takes it: dragged, it is the App's file, which the list
/// in System Settings takes as Finder's.
private final class CageGuideTile: CageGuideView, NSDraggingSource {
    private let app: URL, icon: NSImage, dragging: (CageGuideDrag) -> Void
    private let picture = NSImageView(), name = NSTextField(labelWithString: "Cage lite"), purpose = NSTextField(labelWithString: "")
    private(set) var held = false
    private var drags = 0
    private var over = false { didSet { if over != oldValue { nudge(); needsDisplay = true } } }
    var use = "" { didSet { purpose.stringValue = use; setAccessibilityLabel(CageLanguage.text("把 Cage lite 拖到上面的列表")) } }

    init(app: URL, icon: NSImage, dragging: @escaping (CageGuideDrag) -> Void) {
        self.app = app; self.icon = icon; self.dragging = dragging
        super.init(frame: .zero)
        layer?.cornerRadius = 13; layer?.cornerCurve = .continuous; layer?.borderWidth = 1
        layer?.shadowRadius = 9; layer?.shadowOffset = CGSize(width: 0, height: 6); layer?.shadowOpacity = 0; layer?.masksToBounds = false
        picture.image = icon; picture.imageScaling = .scaleProportionallyUpOrDown; picture.wantsLayer = true; picture.setAccessibilityElement(false)
        picture.frame = NSRect(x: 14, y: 11, width: 50, height: 50)
        name.font = .systemFont(ofSize: 14.5, weight: .semibold); name.frame = NSRect(x: 76, y: 17, width: 320, height: 19)
        purpose.font = .systemFont(ofSize: 12.5); purpose.frame = NSRect(x: 76, y: 37, width: 320, height: 17)
        for view in [picture, name, purpose] as [NSView] { addSubview(view) }
        setAccessibilityElement(true); setAccessibilityRole(.image)
    }
    required init?(coder: NSCoder) { nil }

    override var wantsUpdateLayer: Bool { false }
    override func draw(_ dirtyRect: NSRect) {
        layer?.backgroundColor = colors.tile.cgColor; layer?.borderColor = colors.line.cgColor
        layer?.shadowOpacity = over && !held ? 0.1 : 0
        name.textColor = colors.ink; purpose.textColor = colors.muted
        // The grip.
        colors.muted.withAlphaComponent(0.7).setFill()
        for column in 0..<2 { for row in 0..<3 {
            NSBezierPath(ovalIn: NSRect(x: bounds.maxX - 28 + CGFloat(column) * 7, y: bounds.midY - 8.5 + CGFloat(row) * 7, width: 3, height: 3)).fill()
        } }
    }
    override func viewDidMoveToWindow() { super.viewDidMoveToWindow(); if window != nil { nudge() } }
    override func viewDidUnhide() { super.viewDidUnhide(); nudge() }

    // Now and then the icon lifts a little, until the pointer is there.
    private func nudge() {
        picture.layer?.removeAnimation(forKey: "nudge")
        guard let layer = picture.layer, !over, !held, !CageGuideMotion.reduced else { return }
        func lift(_ y: CGFloat, _ scale: CGFloat) -> NSValue {
            // About the middle: AppKit's layers turn about their corner.
            let side: CGFloat = 25
            var transform = CATransform3DMakeTranslation(side, side + (layer.contentsAreFlipped() ? -y : y), 0)
            transform = CATransform3DScale(transform, scale, scale, 1)
            return NSValue(caTransform3D: CATransform3DTranslate(transform, -side, -side, 0))
        }
        let animation = CAKeyframeAnimation(keyPath: "transform")
        animation.values = [lift(0, 1), lift(0, 1), lift(7, 1.04), lift(-1, 1), lift(0, 1)]
        animation.keyTimes = [0, 0.62, 0.76, 0.88, 1]
        animation.timingFunctions = Array(repeating: CAMediaTimingFunction(name: .easeInEaseOut), count: 4)
        animation.duration = 2.6; animation.repeatCount = .infinity
        animation.beginTime = CACurrentMediaTime() + 0.9
        layer.add(animation, forKey: "nudge")
    }

    override func updateTrackingAreas() {
        trackingAreas.forEach(removeTrackingArea)
        addTrackingArea(NSTrackingArea(rect: bounds, options: [.mouseEnteredAndExited, .activeAlways], owner: self))
    }
    override func mouseEntered(with event: NSEvent) { over = true }
    override func mouseExited(with event: NSEvent) { over = false }
    override func resetCursorRects() { addCursorRect(bounds, cursor: .openHand) }
    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }
    override func mouseDown(with event: NSEvent) {}
    override func mouseUp(with event: NSEvent) { if !held, bounds.contains(convert(event.locationInWindow, from: nil)) { dragging(.clicked) } }
    override func mouseDragged(with event: NSEvent) {
        guard !held else { return }
        let at = convert(event.locationInWindow, from: nil), image = flying()
        let item = NSDraggingItem(pasteboardWriter: app as NSURL)
        // The pointer holds it by the icon.
        item.setDraggingFrame(NSRect(x: at.x - 30, y: at.y - 30, width: image.size.width, height: image.size.height), contents: image)
        held = true; drags += 1; nudge(); needsDisplay = true
        for view in subviews { view.alphaValue = 0.35 }
        dragging(.begun)
        beginDraggingSession(with: [item], event: event, source: self).animatesToStartingPositionsOnCancelOrFail = true
    }
    func draggingSession(_ session: NSDraggingSession, sourceOperationMaskFor context: NSDraggingContext) -> NSDragOperation { context == .outsideApplication ? [.copy, .link, .generic] : [] }
    func draggingSession(_ session: NSDraggingSession, endedAt point: NSPoint, operation: NSDragOperation) {
        release()
        // Taken by the list, macOS may ask for the password first; the arrow
        // comes back only if nothing came of it.
        func later(_ seconds: TimeInterval, _ state: CageGuideDrag) {
            DispatchQueue.main.asyncAfter(deadline: .now() + seconds) { [weak self, drags] in if let self, !self.held, self.drags == drags { self.dragging(state) } }
        }
        later(operation.isEmpty ? 0.25 : 8, .ended)
        if !operation.isEmpty { later(12, .noEffect) }
    }
    // What the last drag still had to say was about another step.
    func settle() { drags += 1 }
    func release() {
        held = false; over = false; needsDisplay = true
        for view in subviews { view.alphaValue = 1 }
        nudge()
    }
    private func flying() -> NSImage {
        let colors = self.colors, icon = self.icon
        let title = NSAttributedString(string: "Cage lite", attributes: [.font: NSFont.systemFont(ofSize: 14, weight: .semibold), .foregroundColor: colors.ink])
        return NSImage(size: NSSize(width: 78 + ceil(title.size().width), height: 58), flipped: false) { rect in
            colors.tile.setFill(); colors.line.setStroke()
            let plate = NSBezierPath(roundedRect: rect.insetBy(dx: 0.5, dy: 0.5), xRadius: 13, yRadius: 13); plate.fill(); plate.stroke()
            icon.draw(in: NSRect(x: 8, y: 6, width: 46, height: 46))
            title.draw(at: NSPoint(x: 64, y: (rect.height - title.size().height) / 2))
            return true
        }
    }
}

/// In the tile's place once macOS has allowed it.
private final class CageGuideDone: CageGuideView {
    private let tick = CAShapeLayer(), plate = CALayer()
    private let said = NSTextField(labelWithString: ""), then = NSTextField(labelWithString: "")
    override init(frame: NSRect) {
        super.init(frame: frame)
        plate.frame = CGRect(x: 0, y: 17, width: 38, height: 38); plate.cornerRadius = 19
        let path = CGMutablePath(); path.move(to: CGPoint(x: 11, y: 19.5)); path.addLine(to: CGPoint(x: 16.5, y: 25)); path.addLine(to: CGPoint(x: 27, y: 13.5))
        tick.path = path; tick.fillColor = nil; tick.lineWidth = 2.5; tick.lineCap = .round; tick.lineJoin = .round
        plate.addSublayer(tick); layer?.addSublayer(plate)
        said.font = .systemFont(ofSize: 14, weight: .semibold); then.font = .systemFont(ofSize: 13)
        addSubview(said); addSubview(then)
    }
    required init?(coder: NSCoder) { nil }
    func show(_ text: String, next: String) {
        plate.backgroundColor = colors.success.withAlphaComponent(0.15).cgColor; tick.strokeColor = colors.success.cgColor
        said.stringValue = text; said.textColor = colors.ink
        then.stringValue = next; then.textColor = colors.muted; then.isHidden = next.isEmpty
        said.frame = NSRect(x: 49, y: next.isEmpty ? 27 : 17, width: 380, height: 19)
        then.frame = NSRect(x: 49, y: 37, width: 380, height: 18)
        CageGuideMotion.rise(layer, seconds: 0.26)
        CageGuideMotion.stroke(tick, seconds: 0.34, after: 0.1)
    }
}

/// From the tile to the list, over both windows.
private final class CageGuideArrow: CageGuideView {
    static let size = NSSize(width: 120, height: 216)
    private let line = CAShapeLayer(), head = CAShapeLayer()
    init() {
        super.init(frame: NSRect(origin: .zero, size: Self.size))
        let way = CGMutablePath()
        way.move(to: CGPoint(x: 26, y: 210))
        way.addCurve(to: CGPoint(x: 60, y: 137), control1: CGPoint(x: 20, y: 172), control2: CGPoint(x: 34, y: 140))
        way.addCurve(to: CGPoint(x: 68, y: 168), control1: CGPoint(x: 82, y: 135), control2: CGPoint(x: 88, y: 163))
        way.addCurve(to: CGPoint(x: 62, y: 84), control1: CGPoint(x: 46, y: 172), control2: CGPoint(x: 42, y: 126))
        way.addCurve(to: CGPoint(x: 78, y: 14), control1: CGPoint(x: 72, y: 62), control2: CGPoint(x: 78, y: 40))
        let tip = CGMutablePath(); tip.move(to: CGPoint(x: 64, y: 28)); tip.addLine(to: CGPoint(x: 78, y: 11)); tip.addLine(to: CGPoint(x: 91, y: 28))
        for (layer, path) in [(line, way), (head, tip)] {
            layer.path = path; layer.fillColor = nil; layer.lineWidth = 3.2; layer.lineCap = .round; layer.lineJoin = .round
            self.layer?.addSublayer(layer)
        }
        setAccessibilityElement(false)
    }
    required init?(coder: NSCoder) { nil }
    func draw() {
        for layer in [line, head] { layer.strokeColor = colors.arrow.cgColor }
        CageGuideMotion.stroke(line, seconds: 0.9, after: 0.4)
        CageGuideMotion.stroke(head, seconds: 0.26, after: 1.09)
    }
}
