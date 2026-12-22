import Cocoa

// The menu bar icon: the crab of the Cage mark (ui/src/cage-logo.jsx) on whole
// points, so that it is sharp at 1x and 2x. A template image: the menu bar
// gives it its own ink, light, dark or tinted. So the states differ in shape,
// where Windows has colours: stopped, the crab is hollow and its eyes are
// closed; the mark at the bottom right is an open ring while busy, a warning
// triangle on an error, and a disc with an arrow when a newer release is out.
enum CageTrayIcon {
    static func image(_ state: TrayIcon) -> NSImage {
        let image = NSImage(size: NSSize(width: 22, height: 18), flipped: true) { _ in
            guard let context = NSGraphicsContext.current?.cgContext else { return false }
            draw(state, in: context)
            return true
        }
        image.isTemplate = true
        return image
    }

    private static func draw(_ state: TrayIcon, in context: CGContext) {
        let marked = state != .running && state != .stopped
        let body = CGRect(x: 3, y: 3, width: 16, height: 10)
        context.fill([body, CGRect(x: 1, y: 8, width: 2, height: 3),
                      CGRect(x: 4, y: 13, width: 1, height: 2), CGRect(x: 7, y: 13, width: 2, height: 2),
                      CGRect(x: 13, y: 13, width: 2, height: 2), CGRect(x: 17, y: 13, width: 1, height: 2)])
        // Beside a mark, only a speck of the right claw would be left.
        if !marked { context.fill(CGRect(x: 19, y: 8, width: 2, height: 3)) }
        if state == .stopped {
            // One and a half points, on whole pixels.
            let scale = abs(context.userSpaceToDeviceSpaceTransform.a)
            let line = max(1, (1.5 * scale).rounded(.down)) / scale
            context.clear(body.insetBy(dx: line, dy: line))
            context.fill([CGRect(x: 6, y: 7, width: 3, height: 1), CGRect(x: 13, y: 7, width: 3, height: 1)])
        } else {
            [CGRect(x: 7, y: 5, width: 2, height: 3), CGRect(x: 13, y: 5, width: 2, height: 3)].forEach(context.clear)
        }
        guard marked else { return }

        // The mark, in a gap that keeps it apart from the crab.
        let center = CGPoint(x: 17.5, y: 13.5)
        context.setBlendMode(.clear)
        context.fillEllipse(in: CGRect(x: center.x - 6, y: center.y - 6, width: 12, height: 12))
        context.setBlendMode(.normal)
        switch state {
        case .busy:
            context.setLineWidth(1.5)
            context.addArc(center: center, radius: 3.75, startAngle: -.pi / 2, endAngle: .pi, clockwise: false)
            context.strokePath()
        case .error:
            context.addLines(between: [CGPoint(x: 17.5, y: 8.5), CGPoint(x: 22, y: 18), CGPoint(x: 13, y: 18)])
            context.fillPath()
            [CGRect(x: 17, y: 12, width: 1, height: 3), CGRect(x: 17, y: 16, width: 1, height: 1)].forEach(context.clear)
        default:
            context.fillEllipse(in: CGRect(x: 13, y: 9, width: 9, height: 9))
            [CGRect(x: 17, y: 11, width: 1, height: 5), CGRect(x: 16, y: 14, width: 3, height: 1),
             CGRect(x: 15, y: 13, width: 1, height: 1), CGRect(x: 19, y: 13, width: 1, height: 1)].forEach(context.clear)
        }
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
    private let openItem = CageTray.row(#selector(openWindow))
    private let environmentItem = CageTray.row(#selector(changeEnvironment))
    private let updateItem = CageTray.row(#selector(showUpdate))
    private let completeItem = CageTray.row(#selector(completeUpdate))
    private let aboutItem = CageTray.row(#selector(showAbout))
    private let reloadItem = CageTray.row(#selector(reload))
    private let quitItem = CageTray.row(#selector(quit))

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
        let icon = state.icon(newerRelease: newerRelease != nil && installable)
        guard let button = statusItem.button else { return }
        if icon != shownIcon { button.image = CageTrayIcon.image(icon); shownIcon = icon }
        var words = ["Cage lite", state.status(disconnected: CageLanguage.text("未连接"))]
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

    private static func row(_ action: Selector) -> NSMenuItem { NSMenuItem(title: "", action: action, keyEquivalent: "") }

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
