import Cocoa

// The menu bar icon: the crab of the App's icon, alone and plain enough for 18
// points, in the menu bar's own ink. It is solid, and an outline while the
// environment is stopped: as strong as the icons beside it, where a faint one
// looks broken. Every other state has a dot at the bottom right, as in the
// Windows tray: yellow while busy, red on an error or with the network closed
// by itself, blue for a newer release, orange for a question.
enum CageTrayIcon {
    static let dots: [TrayIcon: NSColor] = [
        .busy: NSColor(srgbRed: 1, green: 204 / 255, blue: 0, alpha: 1), .error: NSColor(srgbRed: 235 / 255, green: 62 / 255, blue: 50 / 255, alpha: 1),
        .update: NSColor(srgbRed: 40 / 255, green: 140 / 255, blue: 1, alpha: 1), .approval: CageDockMark.color,
    ]
    static let side: CGFloat = 18
    // On the pixels of a screen with two to the point, and with one. claw: the
    // lower edge of the claws; eyes: their upper edge and height; line: how
    // thick the outline is.
    private typealias Cut = (claw: CGFloat, eyes: (top: CGFloat, height: CGFloat), line: CGFloat)
    private static let fine: Cut = (9.5, (5.5, 3.5), 1.5), coarse: Cut = (10, (5, 4), 1)

    static func image(_ state: TrayIcon) -> NSImage {
        let dot = dots[state]
        let image = NSImage(size: NSSize(width: side, height: side), flipped: true) { _ in
            guard let context = NSGraphicsContext.current?.cgContext else { return false }
            draw(dot, outline: state == .stopped, ink: dot == nil ? .black : .labelColor, in: context)
            return true
        }
        // macOS gives a template its ink. That would take the dot's colour, so
        // with one the image asks for the ink itself, each time it is drawn.
        image.isTemplate = dot == nil
        if dot != nil { image.cacheMode = .never }
        return image
    }

    private static func draw(_ dot: NSColor?, outline: Bool, ink: NSColor, in context: CGContext) {
        let cut = abs(context.userSpaceToDeviceSpaceTransform.a) < 2 ? coarse : fine
        let crab = body(claw: cut.claw), eyes = [5, 11].map { CGRect(x: $0, y: cut.eyes.top, width: 2, height: cut.eyes.height) }
        ink.set()
        if outline {
            // The inner half of a line twice as thick: the crab keeps its size.
            context.saveGState()
            context.addPath(crab); context.clip()
            context.addPath(crab); context.setLineWidth(2 * cut.line); context.strokePath()
            context.restoreGState()
            context.fill(eyes)
        } else {
            context.addPath(crab); context.fillPath()
            eyes.forEach(context.clear)
        }
        guard let dot else { return }
        // In a gap that keeps it apart from the crab.
        func circle(_ radius: CGFloat) -> CGRect { CGRect(x: 15 - radius, y: 14.5 - radius, width: 2 * radius, height: 2 * radius) }
        context.setBlendMode(.clear)
        context.fillEllipse(in: circle(3.75))
        context.setBlendMode(.normal)
        dot.setFill()
        context.fillEllipse(in: circle(2.75))
    }

    // The left half from the top to the belly, and the same mirrored; every
    // corner is round.
    private static func body(claw: CGFloat) -> CGPath {
        let left: [CGPoint] = [(2, 3), (2, 6), (0, 6), (0, claw), (2, claw), (2, 15), (5, 15), (5, 12)].map { CGPoint(x: $0.0, y: $0.1) }
        let corners = left + left.reversed().map { CGPoint(x: side - $0.x, y: $0.y) }
        let path = CGMutablePath()
        path.move(to: CGPoint(x: side / 2, y: 3))
        for (index, corner) in corners.enumerated() { path.addArc(tangent1End: corner, tangent2End: corners[(index + 1) % corners.count], radius: 1) }
        path.closeSubpath()
        return path
    }
}

// The menu bar icon and its menu: what the Windows tray shows and offers
// (desktop/windows/MainWindow.cs), as a Mac menu. TrayState decides what they
// say. For the main thread.
final class CageTray: NSObject, NSMenuDelegate {
    struct Actions {
        let open: () -> Void
        // Brings the window forward and gives the page a command: "startEnvironment",
        // "stopEnvironment" or "about".
        let workbench: (String) -> Void
        let checkForUpdates: () -> Void
        let openReleases: () -> Void
        let completeUpdate: () -> Void
        let reload: () -> Void
        let quit: () -> Void
    }

    private let version: String
    private let actions: Actions
    // The tests read these two.
    let statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
    let menu = NSMenu()
    private let header = NSMenuItem()
    private let versionLabel = NSTextField(labelWithString: ""), statusLabel = NSTextField(labelWithString: "")
    private let openItem = CageTray.row(#selector(openWindow), "macwindow")
    private let environmentItem = CageTray.row(#selector(changeEnvironment), "power")
    private let updateItem = CageTray.row(#selector(showUpdate), checkSymbol)
    private let completeItem = CageTray.row(#selector(completeUpdate), checkSymbol)
    private let aboutItem = CageTray.row(#selector(showAbout), "info.circle")
    private let reloadItem = CageTray.row(#selector(reload), "arrow.clockwise")
    private let quitItem = CageTray.row(#selector(quit), "rectangle.portrait.and.arrow.right")
    private static let checkSymbol = "arrow.triangle.2.circlepath", newSymbol = "arrow.down.to.line"

    private var state = TrayState()
    // The newer release the App's updater knows of (nil: none), and whether
    // the App can install it.
    private var newerRelease: String?
    private var installable = false
    // What the open menu's rows say they do: the environment command (nil:
    // none), and the update row.
    private var offeredCommand: String?
    private var offeredUpdate = TrayUpdate.check
    private var shownIcon: TrayIcon?
    // Whether the window is there to go to, in the Dock too: closed, the menu
    // bar icon says as well that a question waits.
    var windowShown = true { didSet { if windowShown != oldValue { updateIcon() } } }
    // Told when the Dock icon's mark goes up and down.
    var markDock: (Bool) -> Void = { _ in }
    private var dockMarked = false
    // The backend is still the old version: the menu offers to finish the update.
    var controllerNeedsUpdate = false

    init(version: String, actions: Actions) {
        self.version = version
        self.actions = actions
        super.init()
        header.isEnabled = false
        header.view = headerView()
        // Header with the environment's state, then: open, start or stop the
        // environment, updates, 关于 (设置 → 关于 in the window), reload, quit.
        for row in [header, .separator(), openItem, environmentItem, .separator(), updateItem, completeItem, aboutItem, reloadItem, .separator(), quitItem] {
            row.target = self
            menu.addItem(row)
        }
        menu.autoenablesItems = false
        menu.delegate = self
        statusItem.menu = menu
        updateIcon()
    }

    var environment: TrayEnvironment { state.environment }
    // The page says how the environment is (its trayState action).
    func pageSays(_ body: [String: Any]) { state.pageSays(TrayReport(body)); updateIcon() }
    // The questions that wait in the window now (the page's approvalWaiting).
    // Returns whether one is new and the user has not seen it come.
    func ask(_ ids: [String], inFront: Bool) -> Bool {
        defer { updateIcon() }
        return state.ask(ids, inFront: inFront)
    }
    // The user may have left the window, with a question open.
    func left(inFront: Bool) { state.left(inFront: inFront); updateIcon() }
    // A navigation replaces the page.
    func pageLeaves() { state.pageLeaves(); updateIcon() }

    // What the window shows: the page, 正在启动工作台…, a pending update to
    // decide on, or an error.
    func showPage() { state.showPage(); updateIcon() }
    func showConnecting() { state.showConnecting(); updateIcon() }
    func showChoice() { state.showChoice(); updateIcon() }
    func showError() { state.showError(); updateIcon() }

    // Every state of the App's updater.
    func updateChanged(_ update: [String: Any]) {
        let phase = update["phase"] as? String
        newerRelease = TrayState.newerRelease(known: newerRelease, phase: phase, latest: update["latestVersion"] as? String)
        installable = TrayState.installable(known: installable, phase: phase)
        updateIcon()
    }

    // The menu takes its texts as it opens; only the icon's are on show.
    func languageChanged() { updateIcon() }

    // The icon, and its state in words for the pointer and for VoiceOver.
    private func updateIcon() {
        if state.asks != dockMarked { dockMarked = state.asks; markDock(dockMarked) }
        let icon = state.icon(newerRelease: newerRelease != nil && installable, windowShown: windowShown)
        guard let button = statusItem.button else { return }
        if icon != shownIcon { button.image = CageTrayIcon.image(icon); shownIcon = icon }
        var words = ["Cage lite", state.tip(disconnected: CageLanguage.text("未连接"), waiting: CageLanguage.text("等待授权"), windowShown: windowShown)]
        if icon == .update, let newerRelease { words.append(CageLanguage.format("有新版本 {0}", newerRelease)) }
        let label = words.filter { !$0.isEmpty }.joined(separator: " · ")
        button.toolTip = label
        button.setAccessibilityLabel(label)
    }

    // The rows as the menu opens; they stay as they are while it is open.
    // Without the workbench there is nothing to start or stop, 关于 has no page
    // to open, and the update row opens the release page.
    func menuNeedsUpdate(_ menu: NSMenu) {
        let status = state.status(disconnected: CageLanguage.text("未连接"))
        statusLabel.stringValue = status
        statusLabel.isHidden = status.isEmpty
        if let view = header.view { view.frame.size = view.fittingSize }
        // Not drawn beside the view; VoiceOver reads it.
        header.title = ["Cage lite " + version, status].filter { !$0.isEmpty }.joined(separator: " · ")

        openItem.title = CageLanguage.text("打开 Cage lite")
        offeredCommand = state.environmentCommand
        environmentItem.isHidden = !state.workbench || state.environment == .unknown || state.environment == .error
        environmentItem.isEnabled = offeredCommand != nil
        switch state.environment {
        case .stopped: environmentItem.title = CageLanguage.text("启动环境")
        case .starting: environmentItem.title = CageLanguage.text("正在启动环境…")
        case .stopping: environmentItem.title = CageLanguage.text("正在停止环境…")
        case .busy: environmentItem.title = CageLanguage.text("正在处理…")
        default: environmentItem.title = CageLanguage.text("停止环境")
        }

        offeredUpdate = state.update(newerRelease: newerRelease != nil)
        updateItem.title = newerRelease.map { CageLanguage.format("有新版本 {0}", $0) } ?? CageLanguage.text("检查更新")
        updateItem.image = Self.symbol(newerRelease == nil ? Self.checkSymbol : Self.newSymbol)
        updateItem.setAccessibilityTitle(updateItem.title)
        updateItem.attributedTitle = newerRelease == nil ? nil : Self.dotted(updateItem.title)
        completeItem.title = CageLanguage.text("完成待安装更新…")
        completeItem.isHidden = !controllerNeedsUpdate
        aboutItem.title = CageLanguage.text("关于")
        aboutItem.isEnabled = state.workbench
        reloadItem.title = CageLanguage.text("重新加载界面")
        quitItem.title = CageLanguage.text("退出 Cage lite…")
    }

    @objc private func openWindow() { actions.open() }
    // Stopping asks first in the window, so the window comes forward.
    @objc private func changeEnvironment() {
        if let command = state.stillOffered(offeredCommand) { actions.workbench(command) } else { actions.open() }
    }
    @objc private func showUpdate() {
        switch state.stillOffered(offeredUpdate) {
        case .releasePage?: actions.openReleases()
        case .show?: actions.workbench("about")
        case .check?: actions.workbench("about"); actions.checkForUpdates()
        case nil: actions.open()
        }
    }
    @objc private func completeUpdate() { actions.completeUpdate() }
    @objc private func showAbout() {
        if state.workbench { actions.workbench("about") } else { actions.open() }
    }
    @objc private func reload() { actions.reload() }
    @objc private func quit() { actions.quit() }

    // The system's symbols for what the Windows menu draws (TrayMenuIcons).
    private static func row(_ action: Selector, _ symbol: String) -> NSMenuItem {
        let item = NSMenuItem(title: "", action: action, keyEquivalent: "")
        item.image = Self.symbol(symbol)
        return item
    }
    // With a blue dot after it, as the menu bar icon has for a newer release.
    // A badge of AppKit's is a grey plate.
    private static func dotted(_ title: String) -> NSAttributedString {
        let font = NSFont.menuFont(ofSize: 0), side: CGFloat = 7
        let dot = NSTextAttachment()
        dot.image = NSImage(size: NSSize(width: side, height: side), flipped: false) { CageTrayIcon.dots[.update]!.setFill(); NSBezierPath(ovalIn: $0).fill(); return true }
        dot.bounds = NSRect(x: 0, y: (font.capHeight - side) / 2, width: side, height: side)
        let text = NSMutableAttributedString(string: title + "  ", attributes: [.font: font])
        text.append(NSAttributedString(attachment: dot))
        return text
    }
    private static func symbol(_ name: String) -> NSImage? { NSImage(systemSymbolName: name, accessibilityDescription: nil) }

    // Name, version and state, as the menus of the system's own icons begin. A
    // view, because AppKit greys the text of an item that is not a command.
    private func headerView() -> NSView {
        let name = NSTextField(labelWithString: "Cage lite")
        name.font = .systemFont(ofSize: NSFont.systemFontSize, weight: .semibold)
        versionLabel.stringValue = version
        for label in [versionLabel, statusLabel] {
            label.font = .menuFont(ofSize: NSFont.smallSystemFontSize)
            label.textColor = .secondaryLabelColor
        }
        let title = NSStackView(views: [name, versionLabel])
        title.alignment = .firstBaseline
        title.spacing = 6
        let view = NSStackView(views: [title, statusLabel])
        view.orientation = .vertical
        view.alignment = .leading
        view.spacing = 1
        // In line with the rows' text: 16 points in on macOS 26. The 14 of
        // earlier systems is not measured.
        var inset: CGFloat = 14
        if #available(macOS 26, *) { inset = 16 }
        view.edgeInsets = NSEdgeInsets(top: 3, left: inset, bottom: 4, right: inset)
        return view
    }
}
