import Cocoa

/// What an update does, in the order its window shows it.
enum CageUpdateStep: Int, CaseIterable {
    case backup, stopEnvironment, install, startNew
    // As on the taskbar button of Windows: the steps before this one.
    var progress: Double { Double(rawValue) / Double(Self.allCases.count) }
    var name: String {
        switch self {
        case .backup: return CageLanguage.text("备份")
        case .stopEnvironment: return CageLanguage.text("停止环境")
        case .install: return CageLanguage.text("安装")
        case .startNew: return CageLanguage.text("启动新版")
        }
    }
}

/// Times and curves as in windows/UpdateWindow.cs.
enum CageUpdateMotion {
    static var reduced: Bool { NSWorkspace.shared.accessibilityDisplayShouldReduceMotion }
    static var now: TimeInterval { ProcessInfo.processInfo.systemUptime }
    // How far a change that began at since has come: a fast start and a long
    // soft landing. Complete at once with reduced motion.
    static func ease(_ since: TimeInterval, _ duration: TimeInterval, after delay: TimeInterval = 0, at now: TimeInterval = now, reduced: Bool = reduced) -> CGFloat {
        if reduced { return 1 }
        let left = 1 - min(max((now - since - delay) / duration, 0), 1)
        return 1 - CGFloat(left * left * left * left)
    }
    // The same curve for what Core Animation moves.
    static let curve = CAMediaTimingFunction(controlPoints: 0.165, 0.84, 0.44, 1)
}

/// The window of an update in progress: the product and versions, one row per
/// step with its state, and the result when it fails, with one thing to do
/// next. Names and states only, as on Windows (windows/UpdateWindow.cs). No
/// percentage: the App is replaced in one piece, in about two seconds.
/// Nothing here waits, and nothing of the update waits for it.
final class CageUpdateWindow: NSObject, NSWindowDelegate {
    private static let margin: CGFloat = 28, iconSize: CGFloat = 40, textLeft: CGFloat = 82

    let window: NSWindow
    private var rows: [CageUpdateRow] = []
    private let status = NSTextField(labelWithString: "")
    private let note = NSTextField(wrappingLabelWithString: "")
    private let button = NSButton(title: "", target: nil, action: nil)
    private let results = NSStackView()
    private let body = NSView()
    private var height: NSLayoutConstraint!
    private var growth: (from: CGFloat, to: CGFloat, since: TimeInterval)?
    // Runs only while something moves.
    private var frames: CADisplayLink?
    private var leaving = false
    private var current = CageUpdateStep.backup
    private var act: () -> Void = {}
    private let closed: () -> Void

    // Without title bar buttons: closing or hiding the window would lose sight
    // of an update that goes on. fail adds the close button.
    init(versions: String, icon: NSImage?, closed: @escaping () -> Void) {
        // The content sets the height, which only grows.
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 420, height: 1), styleMask: [.titled], backing: .buffered, defer: false)
        self.closed = closed
        super.init()
        window.title = CageLanguage.text("Cage lite 更新")
        window.isReleasedWhenClosed = false
        window.collectionBehavior = [.moveToActiveSpace]
        window.animationBehavior = .none
        window.delegate = self
        layOut(versions: versions, icon: icon)
        show(.backup)
        fit()
        window.layoutIfNeeded()
        window.center()
    }
    deinit { frames?.invalidate() }

    // Steps before this one are done; the rest wait.
    func show(_ step: CageUpdateStep) {
        current = step
        for (index, row) in rows.enumerated() { row.state = index < step.rawValue ? .done : index == step.rawValue ? .running : .waiting }
        wake()
    }
    func setStatus(_ text: String) {
        let changed = text != status.stringValue
        status.stringValue = text
        status.isHidden = text.isEmpty
        fit()
        if changed, !text.isEmpty { appear(status) }
    }
    // The step in progress failed: what became of the App, and the one button.
    // detail is the full reason, for whoever diagnoses it; note says what to do
    // when the App cannot be opened.
    func fail(_ result: String, detail: String, note explanation: String = "", button title: String, act: @escaping () -> Void) {
        for (index, row) in rows.enumerated() { row.state = index < current.rawValue ? .done : index == current.rawValue ? .failed : .waiting }
        status.font = .systemFont(ofSize: 13, weight: .semibold)
        status.textColor = .labelColor
        status.toolTip = detail
        note.stringValue = explanation
        note.isHidden = explanation.isEmpty
        if !note.isHidden { results.setCustomSpacing(4, after: status) }
        self.act = act
        button.title = title
        button.isHidden = false
        setStatus(result)
        wake()
        window.styleMask.insert(.closable)
        window.defaultButtonCell = button.cell as? NSButtonCell
        window.initialFirstResponder = button
    }
    // In front, while the focus stays where it is.
    func present() {
        if !window.isVisible, !CageUpdateMotion.reduced { window.alphaValue = 0 }
        window.orderFrontRegardless()
        fade(to: 1, seconds: 0.2)
        wake()
    }
    func raise() {
        present()
        NSApp.activate(ignoringOtherApps: true)
        window.makeKeyAndOrderFront(nil)
        // The system may refuse the focus to an App in the background.
        window.orderFrontRegardless()
    }
    func hide(_ completion: @escaping () -> Void = {}) {
        guard window.isVisible else { completion(); return }
        fade(to: 0, seconds: 0.16) { [window] in window.orderOut(nil); completion() }
    }
    private func fade(to alpha: CGFloat, seconds: TimeInterval, _ completion: @escaping () -> Void = {}) {
        guard window.alphaValue != alpha, !CageUpdateMotion.reduced else { window.alphaValue = alpha; completion(); return }
        NSAnimationContext.runAnimationGroup({ context in
            context.duration = seconds; context.timingFunction = CageUpdateMotion.curve
            window.animator().alphaValue = alpha
        }, completionHandler: completion)
    }
    // The red button: it goes as it came.
    func windowShouldClose(_ sender: NSWindow) -> Bool {
        guard !leaving, window.isVisible, !CageUpdateMotion.reduced else { return true }
        leaving = true
        fade(to: 0, seconds: 0.16) { [window] in window.close() }
        return false
    }
    func windowWillClose(_ notification: Notification) { closed() }

    // A line that is new comes up a little as it appears.
    private func appear(_ view: NSView) {
        guard window.isVisible, !CageUpdateMotion.reduced else { return }
        view.wantsLayer = true
        let move = CABasicAnimation(keyPath: "transform.translation.y"), show = CABasicAnimation(keyPath: "opacity")
        move.fromValue = -4; move.toValue = 0; show.fromValue = 0; show.toValue = 1
        for animation in [move, show] { animation.duration = 0.25; animation.timingFunction = CageUpdateMotion.curve; view.layer?.add(animation, forKey: animation.keyPath) }
    }
    // The window takes the height of what is in it, downwards; one on screen
    // gets there by steps.
    private func fit() {
        body.layoutSubtreeIfNeeded()
        let wanted = body.fittingSize.height
        guard window.isVisible, !CageUpdateMotion.reduced else { growth = nil; height.constant = wanted; return }
        if wanted != (growth?.to ?? height.constant) { growth = (height.constant, wanted, CageUpdateMotion.now); wake() }
    }
    private func wake() {
        rows.forEach { $0.needsDisplay = true }
        guard frames == nil, let content = window.contentView else { return }
        let link = content.displayLink(target: self, selector: #selector(frame))
        link.add(to: .main, forMode: .common)
        frames = link
    }
    @objc private func frame() {
        if let growth {
            let part = CageUpdateMotion.ease(growth.since, 0.26)
            height.constant = (growth.from + (growth.to - growth.from) * part).rounded()
            if part >= 1 { self.growth = nil }
        }
        // All of them: the line between two belongs to both.
        let moving = rows.filter(\.moving)
        for row in rows where !moving.isEmpty { row.step() }
        if moving.isEmpty && growth == nil { frames?.invalidate(); frames = nil; rows.forEach { $0.step() } }
    }
    @objc private func pressed() { act() }

    private func layOut(versions: String, icon: NSImage?) {
        let content = window.contentView!
        body.translatesAutoresizingMaskIntoConstraints = false
        content.addSubview(body)
        height = content.heightAnchor.constraint(equalToConstant: 1)
        let picture = NSImageView()
        picture.image = icon
        picture.imageScaling = .scaleProportionallyUpOrDown
        picture.setAccessibilityElement(false)
        let title = NSTextField(labelWithString: "Cage lite")
        title.font = .systemFont(ofSize: 17, weight: .semibold)
        let subtitle = NSTextField(labelWithString: versions)
        subtitle.font = .monospacedDigitSystemFont(ofSize: 12, weight: .regular)
        subtitle.textColor = .secondaryLabelColor
        let titles = NSStackView(views: [title, subtitle])
        titles.orientation = .vertical; titles.alignment = .leading; titles.spacing = 2

        let steps = NSStackView()
        steps.orientation = .vertical; steps.alignment = .leading; steps.spacing = 0
        for step in CageUpdateStep.allCases {
            let row = CageUpdateRow(name: step.name, follows: rows.last)
            rows.append(row)
            steps.addArrangedSubview(row)
        }

        status.font = .systemFont(ofSize: 13)
        status.textColor = .secondaryLabelColor
        status.lineBreakMode = .byTruncatingTail
        note.font = .systemFont(ofSize: 12)
        note.textColor = .secondaryLabelColor
        button.bezelStyle = .rounded
        button.keyEquivalent = "\r"
        button.target = self; button.action = #selector(pressed)
        // Hidden views take no room in a stack, so the window grows with the result.
        results.orientation = .vertical; results.alignment = .trailing; results.spacing = 18
        results.setViews([status, note, button], in: .top)
        for view in [status, note, button] { view.isHidden = true }

        for view in [picture, titles, steps, results] {
            view.translatesAutoresizingMaskIntoConstraints = false
            body.addSubview(view)
        }
        let margin = Self.margin, size = Self.iconSize, left = Self.textLeft
        NSLayoutConstraint.activate([
            content.widthAnchor.constraint(equalToConstant: 420), height,
            body.topAnchor.constraint(equalTo: content.topAnchor),
            body.leadingAnchor.constraint(equalTo: content.leadingAnchor), body.trailingAnchor.constraint(equalTo: content.trailingAnchor),
            picture.leadingAnchor.constraint(equalTo: body.leadingAnchor, constant: margin),
            picture.topAnchor.constraint(equalTo: body.topAnchor, constant: 20),
            picture.widthAnchor.constraint(equalToConstant: size), picture.heightAnchor.constraint(equalToConstant: size),
            titles.leadingAnchor.constraint(equalTo: body.leadingAnchor, constant: left),
            titles.trailingAnchor.constraint(lessThanOrEqualTo: body.trailingAnchor, constant: -margin),
            titles.centerYAnchor.constraint(equalTo: picture.centerYAnchor),
            // The marks stand under the middle of the icon.
            steps.leadingAnchor.constraint(equalTo: body.leadingAnchor, constant: margin + (size - CageUpdateRow.markWidth) / 2),
            steps.trailingAnchor.constraint(lessThanOrEqualTo: body.trailingAnchor, constant: -margin),
            steps.topAnchor.constraint(equalTo: picture.bottomAnchor, constant: 18),
            results.leadingAnchor.constraint(equalTo: body.leadingAnchor, constant: left),
            results.trailingAnchor.constraint(equalTo: body.trailingAnchor, constant: -margin),
            results.topAnchor.constraint(equalTo: steps.bottomAnchor, constant: 8),
            results.bottomAnchor.constraint(equalTo: body.bottomAnchor, constant: -20),
            status.leadingAnchor.constraint(equalTo: results.leadingAnchor),
            note.leadingAnchor.constraint(equalTo: results.leadingAnchor),
            button.widthAnchor.constraint(greaterThanOrEqualToConstant: 88),
        ])
    }
}

/// One step: its mark on a line through all of them, and its name.
private final class CageUpdateRow: NSView {
    enum State { case waiting, running, done, failed }
    static let markWidth: CGFloat = 18
    private static let height: CGFloat = 34

    private let label: NSTextField
    private let name: String
    private weak var previous: CageUpdateRow?
    private weak var next: CageUpdateRow?
    private var before = State.waiting, since = -TimeInterval.infinity
    var state = State.waiting { didSet { if state != oldValue { before = oldValue; since = CageUpdateMotion.now; step() } } }

    // The mark is only drawn, so the row reads out its state with its name.
    override func isAccessibilityElement() -> Bool { true }
    override func accessibilityRole() -> NSAccessibility.Role? { .staticText }
    override func accessibilityChildren() -> [Any]? { [] }
    override func accessibilityValue() -> Any? {
        switch state {
        case .waiting: return name + " " + CageLanguage.text("等待")
        case .running: return name + " " + CageLanguage.text("进行中")
        case .done: return name + " " + CageLanguage.text("已完成")
        case .failed: return name + " " + CageLanguage.text("失败")
        }
    }

    init(name: String, follows previous: CageUpdateRow?) {
        self.name = name
        self.previous = previous
        label = NSTextField(labelWithString: name)
        super.init(frame: .zero)
        previous?.next = self
        label.font = .systemFont(ofSize: 13)
        label.translatesAutoresizingMaskIntoConstraints = false
        addSubview(label)
        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: Self.height),
            label.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 43),
            label.trailingAnchor.constraint(equalTo: trailingAnchor),
            label.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
        step()
    }
    required init?(coder: NSCoder) { nil }

    // The step in progress turns all the time; a change settles within a second.
    var moving: Bool { !CageUpdateMotion.reduced && (state == .running || CageUpdateMotion.now - since < 1) }

    private static func ink(_ state: State) -> NSColor {
        switch state {
        case .waiting: return .tertiaryLabelColor
        case .failed: return .systemRed
        case .running, .done: return .labelColor
        }
    }
    private func blend(_ from: NSColor, _ to: NSColor, _ part: CGFloat) -> NSColor {
        if part >= 1 { return to }
        var mixed = to
        effectiveAppearance.performAsCurrentDrawingAppearance {
            guard let a = from.usingColorSpace(.sRGB), let b = to.usingColorSpace(.sRGB) else { return }
            func mix(_ x: CGFloat, _ y: CGFloat) -> CGFloat { x + (y - x) * part }
            mixed = NSColor(srgbRed: mix(a.redComponent, b.redComponent), green: mix(a.greenComponent, b.greenComponent), blue: mix(a.blueComponent, b.blueComponent), alpha: mix(a.alphaComponent, b.alphaComponent))
        }
        return mixed
    }
    func step() {
        label.textColor = blend(Self.ink(before), Self.ink(state), CageUpdateMotion.ease(since, 0.2))
        needsDisplay = true
    }

    override func draw(_ dirtyRect: NSRect) {
        let radius = Self.markWidth / 2, center = NSPoint(x: radius, y: bounds.midY), now = CageUpdateMotion.now
        // The line between two marks, half of it in each row, fills downwards
        // once the upper step is done.
        func line(from start: CGFloat, to end: CGFloat, filled: CGFloat) {
            for (stop, color) in [(end, NSColor.separatorColor), (start + (end - start) * filled, .labelColor)] where stop != start {
                let path = NSBezierPath()
                path.lineWidth = 1.5
                path.move(to: NSPoint(x: center.x, y: start)); path.line(to: NSPoint(x: center.x, y: stop))
                color.setStroke(); path.stroke()
            }
        }
        func fills(_ row: CageUpdateRow) -> CGFloat { row.state == .done ? CageUpdateMotion.ease(row.since, 0.3, after: 0.12, at: now) : 0 }
        if let previous { line(from: bounds.maxY, to: center.y + radius + 4, filled: max(0, 2 * fills(previous) - 1)) }
        if next != nil { line(from: center.y - radius - 4, to: bounds.minY, filled: min(1, 2 * fills(self))) }

        func disc(_ radius: CGFloat) -> NSBezierPath { NSBezierPath(ovalIn: NSRect(x: center.x - radius, y: center.y - radius, width: 2 * radius, height: 2 * radius)) }
        let ring = disc(radius - 1)
        ring.lineWidth = 1.6
        switch state {
        case .waiting:
            blend(Self.ink(before), .tertiaryLabelColor, CageUpdateMotion.ease(since, 0.2, at: now)).setStroke(); ring.stroke()
        case .running:
            blend(.tertiaryLabelColor, .separatorColor, CageUpdateMotion.ease(since, 0.2, at: now)).setStroke(); ring.stroke()
            // A head that runs ahead and a tail that catches up. With reduced
            // motion the arc stands still.
            var turned: CGFloat = -90, sweep: CGFloat = 120
            if !CageUpdateMotion.reduced {
                turned = CGFloat((now * 300).truncatingRemainder(dividingBy: 360))
                sweep = (50 + 200 * (0.5 - 0.5 * cos(now * .pi * 2 / 1.4))) * CageUpdateMotion.ease(since, 0.25, at: now) + 1
            }
            let arc = NSBezierPath()
            arc.lineWidth = 2; arc.lineCapStyle = .round
            arc.appendArc(withCenter: center, radius: radius - 1, startAngle: -turned, endAngle: -turned - sweep, clockwise: true)
            NSColor.labelColor.setStroke(); arc.stroke()
        case .done, .failed:
            // The disc pops in, then the mark is drawn in one stroke.
            let pop = CageUpdateMotion.ease(since, 0.24, at: now), drawn = CageUpdateMotion.ease(since, 0.28, after: 0.1, at: now)
            let color: NSColor = state == .done ? .labelColor : .systemRed
            color.withAlphaComponent(color.alphaComponent * min(1, pop * 1.6)).setFill()
            disc(radius * (0.55 + 0.45 * pop)).fill()
            func at(_ x: CGFloat, _ y: CGFloat) -> NSPoint { NSPoint(x: center.x + x, y: center.y + y) }
            if state == .done {
                NSColor.windowBackgroundColor.setStroke()
                Self.stroke([at(-3.8, -0.2), at(-1.1, -2.9), at(4, 2.6)], part: drawn)
            } else {
                NSColor.white.setStroke()
                Self.stroke([at(-3.1, 3.1), at(3.1, -3.1)], part: min(1, 2 * drawn))
                Self.stroke([at(3.1, 3.1), at(-3.1, -3.1)], part: max(0, 2 * drawn - 1))
            }
        }
    }
    // The first part of a line through points, by its length.
    private static func stroke(_ points: [NSPoint], part: CGFloat) {
        let legs = zip(points, points.dropFirst()).map { hypot($1.x - $0.x, $1.y - $0.y) }
        var left = legs.reduce(0, +) * part
        guard left > 0 else { return }
        let mark = NSBezierPath()
        mark.lineWidth = 1.7; mark.lineCapStyle = .round; mark.lineJoinStyle = .round
        mark.move(to: points[0])
        for (index, leg) in legs.enumerated() where left > 0 {
            let share = min(1, left / leg), a = points[index], b = points[index + 1]
            mark.line(to: NSPoint(x: a.x + (b.x - a.x) * share, y: a.y + (b.y - a.y) * share))
            left -= leg
        }
        mark.stroke()
    }
}
