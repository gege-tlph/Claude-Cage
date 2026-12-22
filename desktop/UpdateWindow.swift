import Cocoa

/// What an update does, in the order its window shows it.
enum CageUpdateStep: Int, CaseIterable {
    case backup, stopEnvironment, install, startNew
    var name: String {
        switch self {
        case .backup: return CageLanguage.text("备份")
        case .stopEnvironment: return CageLanguage.text("停止环境")
        case .install: return CageLanguage.text("安装")
        case .startNew: return CageLanguage.text("启动新版")
        }
    }
}

/// The window of an update in progress: the product and versions, one row per
/// step with its state, and the result when it fails, with one thing to do
/// next. Names and states only, as on Windows (windows/UpdateWindow.cs).
/// Nothing here waits, and nothing of the update waits for it.
final class CageUpdateWindow: NSObject, NSWindowDelegate {
    private static let margin: CGFloat = 28, iconSize: CGFloat = 40, textLeft: CGFloat = 82

    let window: NSWindow
    private var rows: [CageUpdateRow] = []
    private let status = NSTextField(labelWithString: "")
    private let note = NSTextField(wrappingLabelWithString: "")
    private let button = NSButton(title: "", target: nil, action: nil)
    private let results = NSStackView()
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
        window.delegate = self
        layOut(versions: versions, icon: icon)
        show(.backup)
        window.layoutIfNeeded()
        window.center()
    }

    // Steps before this one are done; the rest wait.
    func show(_ step: CageUpdateStep) {
        current = step
        for (index, row) in rows.enumerated() { row.state = index < step.rawValue ? .done : index == step.rawValue ? .running : .waiting }
    }
    func setStatus(_ text: String) {
        status.stringValue = text
        status.isHidden = text.isEmpty
    }
    // The step in progress failed: what became of the App, and the one button.
    // detail is the full reason, for whoever diagnoses it; note says what to do
    // when the App cannot be opened.
    func fail(_ result: String, detail: String, note explanation: String = "", button title: String, act: @escaping () -> Void) {
        for (index, row) in rows.enumerated() { row.state = index < current.rawValue ? .done : index == current.rawValue ? .failed : .waiting }
        status.font = .systemFont(ofSize: 13, weight: .semibold)
        status.textColor = .labelColor
        status.toolTip = detail
        setStatus(result)
        note.stringValue = explanation
        note.isHidden = explanation.isEmpty
        if !note.isHidden { results.setCustomSpacing(4, after: status) }
        self.act = act
        button.title = title
        button.isHidden = false
        window.styleMask.insert(.closable)
        window.defaultButtonCell = button.cell as? NSButtonCell
        window.initialFirstResponder = button
    }
    // In front, while the focus stays where it is.
    func present() { window.orderFrontRegardless() }
    func raise() {
        NSApp.activate(ignoringOtherApps: true)
        window.makeKeyAndOrderFront(nil)
        // The system may refuse the focus to an App in the background.
        present()
    }
    func hide() { window.orderOut(nil) }
    func windowWillClose(_ notification: Notification) { closed() }
    @objc private func pressed() { act() }

    private func layOut(versions: String, icon: NSImage?) {
        let content = window.contentView!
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
            content.addSubview(view)
        }
        let margin = Self.margin, size = Self.iconSize, left = Self.textLeft
        NSLayoutConstraint.activate([
            content.widthAnchor.constraint(equalToConstant: 420),
            picture.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: margin),
            picture.topAnchor.constraint(equalTo: content.topAnchor, constant: 20),
            picture.widthAnchor.constraint(equalToConstant: size), picture.heightAnchor.constraint(equalToConstant: size),
            titles.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: left),
            titles.trailingAnchor.constraint(lessThanOrEqualTo: content.trailingAnchor, constant: -margin),
            titles.centerYAnchor.constraint(equalTo: picture.centerYAnchor),
            // The marks stand under the middle of the icon.
            steps.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: margin + (size - CageUpdateRow.markWidth) / 2),
            steps.trailingAnchor.constraint(lessThanOrEqualTo: content.trailingAnchor, constant: -margin),
            steps.topAnchor.constraint(equalTo: picture.bottomAnchor, constant: 18),
            results.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: left),
            results.trailingAnchor.constraint(equalTo: content.trailingAnchor, constant: -margin),
            results.topAnchor.constraint(equalTo: steps.bottomAnchor, constant: 8),
            results.bottomAnchor.constraint(equalTo: content.bottomAnchor, constant: -20),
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
    private var turning: Timer?
    var state = State.waiting { didSet { if state != oldValue { update() } } }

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
        update()
    }
    required init?(coder: NSCoder) { nil }
    deinit { turning?.invalidate() }

    private func update() {
        label.textColor = state == .waiting ? .tertiaryLabelColor : state == .failed ? .systemRed : .labelColor
        turning?.invalidate(); turning = nil
        if state == .running && !NSWorkspace.shared.accessibilityDisplayShouldReduceMotion {
            let timer = Timer(timeInterval: 1.0 / 60, repeats: true) { [weak self] _ in self?.needsDisplay = true }
            RunLoop.main.add(timer, forMode: .common)
            turning = timer
        }
        needsDisplay = true
        next?.needsDisplay = true
    }

    override func draw(_ dirtyRect: NSRect) {
        let radius = Self.markWidth / 2, center = NSPoint(x: radius, y: bounds.midY)
        // The line between two marks fills once the upper step is done.
        func line(from start: CGFloat, to end: CGFloat, done: Bool) {
            let path = NSBezierPath()
            path.lineWidth = 1.5
            path.move(to: NSPoint(x: center.x, y: start)); path.line(to: NSPoint(x: center.x, y: end))
            (done ? NSColor.labelColor : .separatorColor).setStroke(); path.stroke()
        }
        if let previous { line(from: bounds.maxY, to: center.y + radius + 4, done: previous.state == .done) }
        if next != nil { line(from: center.y - radius - 4, to: bounds.minY, done: state == .done) }

        let ring = NSBezierPath(ovalIn: NSRect(x: center.x - radius, y: center.y - radius, width: 2 * radius, height: 2 * radius).insetBy(dx: 1, dy: 1))
        ring.lineWidth = 1.6
        switch state {
        case .waiting:
            NSColor.tertiaryLabelColor.setStroke(); ring.stroke()
        case .running:
            NSColor.separatorColor.setStroke(); ring.stroke()
            // With reduced motion the arc stands still.
            let turned = turning == nil ? 0 : CGFloat(ProcessInfo.processInfo.systemUptime.truncatingRemainder(dividingBy: 1)) * 360
            let arc = NSBezierPath()
            arc.lineWidth = 2; arc.lineCapStyle = .round
            arc.appendArc(withCenter: center, radius: radius - 1, startAngle: 90 - turned, endAngle: -30 - turned, clockwise: true)
            NSColor.labelColor.setStroke(); arc.stroke()
        case .done, .failed:
            (state == .done ? NSColor.labelColor : .systemRed).setFill()
            NSBezierPath(ovalIn: NSRect(x: center.x - radius, y: center.y - radius, width: 2 * radius, height: 2 * radius)).fill()
            let mark = NSBezierPath()
            mark.lineWidth = 1.7; mark.lineCapStyle = .round; mark.lineJoinStyle = .round
            if state == .done {
                mark.move(to: NSPoint(x: center.x - 3.8, y: center.y - 0.2))
                mark.line(to: NSPoint(x: center.x - 1.1, y: center.y - 2.9))
                mark.line(to: NSPoint(x: center.x + 4, y: center.y + 2.6))
                NSColor.windowBackgroundColor.setStroke()
            } else {
                for side in [-3.1, 3.1] as [CGFloat] {
                    mark.move(to: NSPoint(x: center.x - side, y: center.y - 3.1))
                    mark.line(to: NSPoint(x: center.x + side, y: center.y + 3.1))
                }
                NSColor.white.setStroke()
            }
            mark.stroke()
        }
    }
}
