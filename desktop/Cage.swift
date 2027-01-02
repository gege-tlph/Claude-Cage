import Cocoa
import LocalAuthentication
import WebKit
import UniformTypeIdentifiers
import UserNotifications

enum CageDiagnostics {
    // error: false for a record that is no failure, such as a finished update.
    static func record(_ message: String, error: Bool = true) {
        guard let executable = Bundle.main.url(forResource: "cage", withExtension: nil),
              let data = try? JSONSerialization.data(withJSONObject: ["source":"native", "level":error ? "error" : "info", "message":String(message.prefix(4096))]) else { return }
        let process = Process(); process.executableURL = executable; process.arguments = ["diagnostic-event"]
        let input = Pipe(); process.standardInput = input
        process.standardOutput = FileHandle.nullDevice; process.standardError = FileHandle.nullDevice
        do { try process.run(); try input.fileHandleForWriting.write(contentsOf: data); try input.fileHandleForWriting.close() } catch { }
    }
}

@main
final class CageApp: NSObject, NSApplicationDelegate, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandlerWithReply, UNUserNotificationCenterDelegate {
    private var window: NSWindow!
    private var webView: WKWebView!
    private var nativeInput: CageNativeInput!
    private var accountDeviceBusy = false
    private var systemAccountBusy = false
    private var expectedPort = 0
    private var allowQuit = false
    private var bootstrapGeneration = 0
    private var completingUpdate = false
    private var lastWebProcessTermination: Date?
    private var webViewReloadNeeded = false
    private var pendingQuitCompletion: ((Bool) -> Void)?
    private var quitAwaitsConfirmation = false
    private var nativeFilePanelOpen = false
    private var fileSelections: [String: (paths: [String], expires: Date)] = [:]
    private let clipboardSync = CageClipboardSync()
    private var clipboardGeneration = 0
    private var clipboardCopies: [String: [String]] = [:]
    private var clipboardReaders: [UUID: [String]] = [:]
    private var clipboardSends: [UUID: Process] = [:]
    private var clipboardPending = Set<String>()
    private var clipboardReleasing = Set<String>()
    private var clipboardCacheLoaded = false
    private var clipboardCacheTimer: Timer?
    private var loading: NSTextField!
    private var retry: NSButton!
    private var backdrop: NSVisualEffectView!
    private var completeUpdateButton: NSButton!
    private var existingEnvironmentButton: NSButton!
    private var completeUpdateMenu: NSMenuItem!
    private var controllerNeedsUpdate = false { didSet { tray?.controllerNeedsUpdate = controllerNeedsUpdate } }
    private var appUpdater: CageAppUpdater!
    private var tray: CageTray!
    private var permissionGuide: CagePermissionGuide!
    private var guidedPlugin: String?
    // Until the first workbench page (or an error) the window shows the
    // startup splash page rather than the status text.
    private var starting = true
    private var splashPending = false
    private var splashNavigation: WKNavigation?
    // The refresh rate last given to the page.
    private var publishedRefresh: Int?
    private static let releasesPage = "https://github.com/gege-tlph/Claude-Cage/releases"

    static func main() {
        let args = Array(CommandLine.arguments.dropFirst())
        CagePermission.answerScreenQuestion(args)
        if args == ["--confirm-codex-network"] {
            let data = FileHandle.standardInput.readDataToEndOfFile()
            guard data.count <= 131072,
                  let request = try? JSONDecoder().decode([String:String].self, from: data),
                  let command = request["command"], let cwd = request["cwd"], let project = request["project"] else { exit(1) }
            CageProfile.pinEnvironment()
            CageLanguage.refresh()
            let app = NSApplication.shared
            app.setActivationPolicy(.accessory)
            let alert = NSAlert()
            alert.messageText = CageLanguage.text("允许 Codex 为这条命令使用网络？")
            alert.informativeText = CageLanguage.format("项目「{0}」。选择「允许一次」仅放行本条命令；选择「本会话始终允许」将放行当前 Codex 会话期间后续项目内命令的网络访问。", URL(fileURLWithPath: project).lastPathComponent)
            let scroll = NSScrollView(frame: NSRect(x: 0, y: 0, width: 520, height: 165))
            scroll.hasVerticalScroller = true
            let details = NSTextView(frame: scroll.contentView.bounds)
            details.isEditable = false
            details.font = .monospacedSystemFont(ofSize: 12, weight: .regular)
            details.isVerticallyResizable = true
            details.textContainer?.widthTracksTextView = true
            details.string = CageLanguage.text("工作目录") + "　\(cwd)\n\n\(command)"
            scroll.documentView = details
            alert.accessoryView = scroll
            let allowOnce = alert.addButton(withTitle: CageLanguage.text("允许一次"))
            let allowSession = alert.addButton(withTitle: CageLanguage.text("本会话始终允许"))
            let cancel = alert.addButton(withTitle: CageLanguage.text("取消"))
            allowOnce.keyEquivalent = ""
            allowSession.keyEquivalent = ""
            cancel.keyEquivalent = "\u{1b}"
            app.activate(ignoringOtherApps: true)
            switch alert.runModal() {
            case .alertFirstButtonReturn:
                FileHandle.standardOutput.write(Data("once\n".utf8))
                exit(0)
            case .alertSecondButtonReturn:
                FileHandle.standardOutput.write(Data("session\n".utf8))
                exit(0)
            default:
                exit(1)
            }
        }
        if args.first == "--confirm-codex-app" {
            guard args.count == 4, ["once", "always"].contains(args[3]) else { exit(1) }
            let bundleID = args[2]
            let project = String(URL(fileURLWithPath: args[1]).lastPathComponent.prefix(80))
            let label = NSWorkspace.shared.urlForApplication(withBundleIdentifier: bundleID)
                .map { FileManager.default.displayName(atPath: $0.path) } ?? bundleID
            CageProfile.pinEnvironment()
            CageLanguage.refresh()
            // macOS puts this after "Cage lite is trying to".
            verifyCodexDecision([CageLanguage.format("授权 Codex 查看和操作 {0}。", "\(label) (\(bundleID))"),
                args[3] == "always" ? CageLanguage.text("验证即同意 Codex 记住对此应用的授权，其他使用同一授权的会话也可能受益。") : CageLanguage.text("验证仅允许本次请求。"),
                CageLanguage.format("请求项目：{0}", project)].joined(separator: " "))
        }
        CageProfile.pinEnvironment()
        // While an update replaces this App, its window comes forward and this
        // start ends, before anything runs from the folder being replaced.
        if CageUpdateHandoff.bringForward() { return }
        CageLanguage.refresh()
        NSSetUncaughtExceptionHandler { exception in CageDiagnostics.record("Uncaught native exception: \(exception.name.rawValue): \(exception.reason ?? "")\n\(exception.callStackSymbols.joined(separator: "\n"))") }
        let app = NSApplication.shared
        let delegate = CageApp()
        app.delegate = delegate
        app.setActivationPolicy(.regular)
        withExtendedLifetime(delegate) { app.run() }
    }
    private static func verifyCodexDecision(_ reason: String) -> Never {
        let auth = LAContext()
        auth.localizedCancelTitle = CageLanguage.text("拒绝")
        guard auth.canEvaluatePolicy(.deviceOwnerAuthentication, error: nil) else { exit(1) }
        auth.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: reason) { granted, _ in
            exit(granted ? 0 : 1)
        }
        return withExtendedLifetime(auth) { dispatchMain() }
    }
    func applicationDidFinishLaunching(_ notification: Notification) {
        let appearance = UserDefaults.standard.dictionary(forKey: "cage.windowAppearance") ?? [:]
        let mode = appearance["mode"] as? String ?? "system"
        NSApp.appearance = mode == "system" ? nil : NSAppearance(named: mode == "dark" ? .darkAqua : .aqua)
        makeMenus()
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1280, height: 850), styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
        window.title = "Cage lite"
        window.titlebarAppearsTransparent = false
        window.backgroundColor = .windowBackgroundColor
        window.minSize = NSSize(width: 820, height: 580)
        window.isReleasedWhenClosed = false
        window.delegate = self
        // Restored before the name is set for saving, and centered only the
        // first time (upstream 9af48c82).
        if !window.setFrameUsingName("CageMainWindow") { window.center() }
        window.setFrameAutosaveName("CageMainWindow")
        let content = window.contentView!
        backdrop = NSVisualEffectView(frame: content.bounds)
        backdrop.autoresizingMask = [.width, .height]
        backdrop.material = .sidebar
        backdrop.blendingMode = .behindWindow
        backdrop.state = .followsWindowActiveState
        content.addSubview(backdrop)
        installWebView()
        nativeInput = CageNativeInput(frame: .zero)
        nativeInput.configure(web: webView)
        content.addSubview(nativeInput)
        // Wraps: a failure takes more than one line. Selectable, to send it on.
        loading = NSTextField(wrappingLabelWithString: CageLanguage.text("正在启动工作台…"))
        loading.font = NSFont.systemFont(ofSize: 16, weight: .medium)
        loading.textColor = .labelColor
        loading.alignment = .center
        loading.preferredMaxLayoutWidth = 600
        loading.translatesAutoresizingMaskIntoConstraints = false
        loading.isHidden = true
        content.addSubview(loading)
        retry = NSButton(title: CageLanguage.text("重试连接"), target: self, action: #selector(retryConnection))
        retry.bezelStyle = .rounded
        retry.translatesAutoresizingMaskIntoConstraints = false
        retry.isHidden = true
        content.addSubview(retry)
        completeUpdateButton = NSButton(title: CageLanguage.text("保存后停止环境并完成更新"), target: self, action: #selector(completePendingUpdate))
        completeUpdateButton.bezelStyle = .rounded
        completeUpdateButton.translatesAutoresizingMaskIntoConstraints = false
        completeUpdateButton.isHidden = true
        content.addSubview(completeUpdateButton)
        existingEnvironmentButton = NSButton(title: CageLanguage.text("打开现有环境保存文件"), target: self, action: #selector(openExistingEnvironment))
        existingEnvironmentButton.bezelStyle = .rounded
        existingEnvironmentButton.translatesAutoresizingMaskIntoConstraints = false
        existingEnvironmentButton.isHidden = true
        content.addSubview(existingEnvironmentButton)
        NSLayoutConstraint.activate([loading.centerXAnchor.constraint(equalTo: content.centerXAnchor), loading.centerYAnchor.constraint(equalTo: content.centerYAnchor, constant: -16), loading.widthAnchor.constraint(lessThanOrEqualToConstant: 600), retry.centerXAnchor.constraint(equalTo: content.centerXAnchor), retry.topAnchor.constraint(equalTo: loading.bottomAnchor, constant: 20)])
        NSLayoutConstraint.activate([existingEnvironmentButton.centerXAnchor.constraint(equalTo: content.centerXAnchor), existingEnvironmentButton.topAnchor.constraint(equalTo: retry.bottomAnchor, constant: 10), completeUpdateButton.centerXAnchor.constraint(equalTo: content.centerXAnchor), completeUpdateButton.topAnchor.constraint(equalTo: existingEnvironmentButton.bottomAnchor, constant: 10)])
        // Opaque until the page asks for the backdrop, like the splash.
        applyAppearance(appearance.merging(["translucent": false]) { $1 })
        makeTray()
        permissionGuide = CagePermissionGuide(app: Bundle.main.bundleURL, icon: NSApp.applicationIconImage) { [weak self] allowed in
            let state = allowed.map { "\($0.key.rawValue):\($0.value)" }.joined(separator: ",")
            self?.webView.evaluateJavaScript("window.dispatchEvent(new CustomEvent('cage-host-permissions',{detail:{\(state)}}));", completionHandler: nil)
        }
        appUpdater = CageAppUpdater(bundleURL: Bundle.main.bundleURL, onChange: { [weak self] state in
            self?.tray.updateChanged(state)
            CageDockMark.show(progress: self?.appUpdater?.progress)
            if state["phase"] as? String == "failed" { CageDiagnostics.record("App update failed: " + (state["message"] as? String ?? "unknown error")) }
            guard let data = try? JSONSerialization.data(withJSONObject: state), let json = String(data: data, encoding: .utf8) else { return }
            self?.webView.evaluateJavaScript("window.dispatchEvent(new CustomEvent('cage-app-update',{detail:\(json)}));", completionHandler: nil)
        }, quit: { [weak self] in self?.quitWithoutAsking() }, reconnect: { [weak self] in self?.bootstrap() }, report: { CageDiagnostics.record($0, error: $1) })
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        if notificationsAvailable {
            UNUserNotificationCenter.current().delegate = self
        }
        // A screen's mode can change while the Mac sleeps.
        NSWorkspace.shared.notificationCenter.addObserver(forName: NSWorkspace.didWakeNotification, object: nil, queue: .main) { [weak self] _ in self?.publishRefresh() }
        showStartupSplash()
        // An update downloaded before this start installs before the workbench
        // opens; this window closes as its installer takes over.
        appUpdater.installAtStart { [weak self] installing in if !installing { self?.bootstrap() } }
        if appUpdater.installing { loading.stringValue = CageLanguage.text("正在更新") }
    }
    private func makeTray() {
        let version = Bundle.main.object(forInfoDictionaryKey: "CageVersion") as? String ?? CageLanguage.text("开发版本")
        tray = CageTray(version: version, actions: CageTray.Actions(
            open: { [weak self] in self?.showWindow() },
            workbench: { [weak self] command in self?.showWindow(); self?.action(command) },
            checkForUpdates: { [weak self] in _ = self?.appUpdater?.handle("check") },
            openReleases: { [weak self] in self?.openReleasesPage() },
            completeUpdate: { [weak self] in self?.showWindow(); self?.completePendingUpdate() },
            reload: { [weak self] in self?.reloadWorkbench() },
            quit: { [weak self] in self?.requestQuit() }))
        tray.markDock = CageDockMark.show
    }
    private func showWindow() {
        if window.isMiniaturized { window.deminiaturize(nil) }
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        publishWindowVisibility()
    }
    private func openReleasesPage() {
        if NSWorkspace.shared.open(URL(string: Self.releasesPage)!) { return }
        showWindow()
        let alert = NSAlert()
        alert.messageText = CageLanguage.text("打开发布页失败，原因是 macOS 打不开网页。解决建议：检查默认浏览器后重试。")
        present(alert)
    }
    // A question or notice over the window. Its own 确定 is in the language of
    // the interface; AppKit's is in that of macOS. Quitting stays possible:
    // AppKit would ignore it, without a word, while the question is open.
    private func present(_ alert: NSAlert, _ completion: @escaping (NSApplication.ModalResponse) -> Void = { _ in }) {
        if alert.buttons.isEmpty { alert.addButton(withTitle: CageLanguage.text("确定")) }
        alert.window.preventsApplicationTerminationWhenModal = false
        alert.beginSheetModal(for: window, completionHandler: completion)
    }
    // Shows the splash until the workbench's first page continues it.
    private func showStartupSplash() {
        splashPending = true
        splashNavigation = webView.loadHTMLString(CageStartupSplash.html(splashBackground), baseURL: nil)
        DispatchQueue.main.asyncAfter(deadline: .now() + 4) { [weak self] in
            guard let self, self.starting, self.webView.isHidden else { return }
            self.loading.isHidden = false
        }
    }
    private var splashBackground: NSColor {
        var color = window.backgroundColor ?? .windowBackgroundColor
        window.effectiveAppearance.performAsCurrentDrawingAppearance { color = color.usingColorSpace(.sRGB) ?? color }
        return color
    }
    private func endStartup() {
        guard starting else { return }
        starting = false; splashPending = false
        // Only the first page continues the splash.
        let scripts = webView.configuration.userContentController
        scripts.removeAllUserScripts()
        scripts.addUserScript(Self.pageScript)
    }
    private static let pageScript = WKUserScript(source: "window.cageNativeIMEAvailable = true;", injectionTime: .atDocumentStart, forMainFrameOnly: true)
    private func makeMenus() {
        let main = NSMenu()
        let appItem = NSMenuItem()
        main.addItem(appItem)
        let appMenu = NSMenu(title: "Cage lite")
        appItem.submenu = appMenu
        appMenu.addItem(withTitle: CageLanguage.text("关于 Cage lite"), action: #selector(about), keyEquivalent: "")
        appMenu.addItem(withTitle: CageLanguage.text("检查应用更新…"), action: #selector(checkApplicationUpdate), keyEquivalent: "")
        completeUpdateMenu = appMenu.addItem(withTitle: CageLanguage.text("完成待安装更新…"), action: #selector(completePendingUpdate), keyEquivalent: "")
        completeUpdateMenu.isHidden = !controllerNeedsUpdate
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: CageLanguage.text("设置…"), action: #selector(settings), keyEquivalent: ",")
        if !CageProfile.clientOnly {
            appMenu.addItem(withTitle: CageLanguage.text("安装终端命令…"), action: #selector(installTerminalCommand), keyEquivalent: "")
        }
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: CageLanguage.text("隐藏 Cage lite"), action: #selector(NSApplication.hide(_:)), keyEquivalent: "h")
        appMenu.addItem(withTitle: CageLanguage.text("显示全部"), action: #selector(NSApplication.unhideAllApplications(_:)), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: CageLanguage.text("退出 Cage lite…"), action: #selector(requestQuit), keyEquivalent: "q")
        let file = NSMenu(title: CageLanguage.text("文件"))
        file.addItem(withTitle: CageLanguage.text("打开项目…"), action: #selector(openProject), keyEquivalent: "o")
        file.addItem(.separator())
        file.addItem(withTitle: CageLanguage.text("新建网页"), action: #selector(newTab), keyEquivalent: "t")
        let terminal = file.addItem(withTitle: CageLanguage.text("新建终端"), action: #selector(newTerminal), keyEquivalent: "\r")
        terminal.keyEquivalentModifierMask = [.command, .shift]
        file.addItem(withTitle: CageLanguage.text("关闭当前标签"), action: #selector(closeTab), keyEquivalent: "w")
        file.addItem(.separator())
        file.addItem(withTitle: CageLanguage.text("重新加载界面"), action: #selector(reloadWorkbench), keyEquivalent: "")
        file.addItem(withTitle: CageLanguage.text("关闭窗口（保留环境）"), action: #selector(closeWindow), keyEquivalent: "")
        let fileItem = NSMenuItem(title: CageLanguage.text("文件"), action: nil, keyEquivalent: "")
        fileItem.submenu = file; main.addItem(fileItem)
        let edit = NSMenu(title: CageLanguage.text("编辑"))
        edit.addItem(withTitle: CageLanguage.text("撤销"), action: #selector(editUndo), keyEquivalent: "z")
        let redo = edit.addItem(withTitle: CageLanguage.text("重做"), action: #selector(editRedo), keyEquivalent: "z"); redo.keyEquivalentModifierMask = [.command, .shift]
        edit.addItem(.separator())
        edit.addItem(withTitle: CageLanguage.text("剪切"), action: #selector(editCut), keyEquivalent: "x")
        edit.addItem(withTitle: CageLanguage.text("复制"), action: #selector(editCopy), keyEquivalent: "c")
        edit.addItem(withTitle: CageLanguage.text("粘贴"), action: #selector(editPaste), keyEquivalent: "v")
        edit.addItem(withTitle: CageLanguage.text("全选"), action: #selector(editSelectAll), keyEquivalent: "a")
        let editItem = NSMenuItem(title: CageLanguage.text("编辑"), action: nil, keyEquivalent: ""); editItem.submenu = edit; main.addItem(editItem)
        let view = NSMenu(title: CageLanguage.text("窗口"))
        view.addItem(withTitle: CageLanguage.text("最小化"), action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        view.addItem(withTitle: CageLanguage.text("缩放"), action: #selector(NSWindow.performZoom(_:)), keyEquivalent: "")
        let fullScreen = view.addItem(withTitle: CageLanguage.text("进入全屏"), action: #selector(NSWindow.toggleFullScreen(_:)), keyEquivalent: "f")
        fullScreen.keyEquivalentModifierMask = [.control, .command]
        let viewItem = NSMenuItem(title: CageLanguage.text("窗口"), action: nil, keyEquivalent: ""); viewItem.submenu = view; main.addItem(viewItem)
        NSApp.mainMenu = main
    }
    @objc private func editUndo(){edit("undo",fallback:"undo:")}
    @objc private func editRedo(){edit("redo",fallback:"redo:")}
    @objc private func editCut(){edit("cut",fallback:"cut:")}
    @objc private func editCopy(){edit("copy",fallback:"copy:")}
    @objc private func editPaste(){edit("paste",fallback:"paste:")}
    @objc private func editSelectAll(){edit("selectAll",fallback:"selectAll:")}
    private func edit(_ command:String,fallback:String){
        // A hidden page still has its focus: an error shown over it can be copied.
        if nativeFilePanelOpen || window.attachedSheet != nil || webView.isHidden {
            NSApp.sendAction(Selector(fallback), to: nil, from: self)
            return
        }
        webView.evaluateJavaScript("window.cageEditAction?.('\(command)') ?? false") {result,error in
            if (result as? Bool) != true {NSApp.sendAction(Selector(fallback),to:nil,from:self)}
        }
    }
    @objc private func about() {
        let version = Bundle.main.object(forInfoDictionaryKey: "CageVersion") as? String ?? Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? CageLanguage.text("开发版本")
        let status = controllerNeedsUpdate ? "\n" + CageLanguage.text("当前连接旧后台；更新尚未完成。") : ""
        let centered = NSMutableParagraphStyle(); centered.alignment = .center
        let credits = NSAttributedString(string: CageLanguage.text("本机隔离编码工作区") + "\n" + CageLanguage.text("基于 agent-vm、Lima、Chromium、noVNC 与 xterm.js") + status,
            attributes: [.paragraphStyle: centered, .font: NSFont.systemFont(ofSize: NSFont.smallSystemFontSize), .foregroundColor: NSColor.labelColor])
        NSApp.orderFrontStandardAboutPanel(options: [.applicationName: "Cage lite", .applicationVersion: version, .version: "", .credits: credits])
    }
    @objc private func settings() { showWindow(); action("settings") }
    @objc private func installTerminalCommand() {
        guard let executable = Bundle.main.url(forResource: "cage", withExtension: nil) else { return }
        DispatchQueue.global(qos: .userInitiated).async {
            let process = Process(), output = Pipe()
            process.executableURL = executable
            process.arguments = ["install-cli"]
            process.standardOutput = output
            process.standardError = output
            let message: String
            do {
                try process.run()
                let data = output.fileHandleForReading.readDataToEndOfFile()
                process.waitUntilExit()
                message = String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
            } catch { message = error.localizedDescription }
            DispatchQueue.main.async {
                let alert = NSAlert()
                alert.messageText = CageLanguage.text("安装终端命令…")
                alert.informativeText = CageLanguage.output(message)
                self.present(alert)
            }
        }
    }
    @objc private func openProject() { showWindow(); action("openProject") }
    @objc private func newTab() { showWindow(); action("newTab") }
    @objc private func newTerminal() { showWindow(); action("newTerminal") }
    @objc private func closeTab() { action("closeTab") }
    // Not close(): it takes an open file panel along without its answer.
    @objc private func closeWindow() { window.performClose(nil) }
    // An open save panel makes macOS ignore terminate without a word.
    @objc private func requestQuit() { cancelSheets(); NSApp.terminate(nil) }
    private func quitWithoutAsking() { allowQuit = true; requestQuit() }
    private func cancelSheets() { window.sheets.reversed().forEach { window.endSheet($0, returnCode: .cancel) } }
    // 关于 shows the result, also when there is no newer version.
    @objc private func checkApplicationUpdate() { showWindow(); action("about"); _ = appUpdater?.handle("check") }
    @objc private func retryConnection() {
        if webViewReloadNeeded { installWebView() }
        bootstrap()
    }
    @objc private func reloadWorkbench() {
        guard !appUpdater.installing else { showWindow(); return }
        pendingQuitCompletion?(false)
        showWindow()
        CageDiagnostics.record("Reloading workbench WebView")
        endStartup()
        installWebView()
        bootstrap(options: controllerNeedsUpdate ? ["--existing"] : [])
    }
    @objc private func openExistingEnvironment() { bootstrap(options: ["--existing"]) }
    private func installWebView() {
        let content = window.contentView!
        if let previous = webView {
            previous.stopLoading()
            previous.navigationDelegate = nil
            previous.uiDelegate = nil
            previous.configuration.userContentController.removeAllScriptMessageHandlers()
            previous.removeFromSuperview()
        }
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .default()
        // By default WebKit suspends the page about eight minutes after its
        // window closes. The menu bar icon and the notifications come from it.
        config.preferences.inactiveSchedulingPolicy = .none
        // Nor slowed down: macOS soon gives the process of a page that nobody
        // sees so little time that what it does once a second comes a quarter
        // of a minute late, and the menu bar icon with it. It stops drawing all
        // the same (WorkbenchView.cs has the like for Windows). WebKit has the
        // setting for its own use only, so one without it is left as it is.
        let suppression = "pageVisibilityBasedProcessSuppressionEnabled"
        if config.preferences.responds(to: NSSelectorFromString("_setPageVisibilityBasedProcessSuppressionEnabled:")) { config.preferences.setValue(false, forKey: suppression) }
        config.userContentController.addScriptMessageHandler(self, contentWorld: .page, name: "cage")
        config.userContentController.addUserScript(Self.pageScript)
        let fresh = WKWebView(frame: .zero, configuration: config)
        fresh.navigationDelegate = self
        fresh.uiDelegate = self
        fresh.translatesAutoresizingMaskIntoConstraints = false
        fresh.allowsBackForwardNavigationGestures = false
        fresh.setValue(false, forKey: "drawsBackground")
        fresh.underPageBackgroundColor = .clear
        fresh.isHidden = true
        content.addSubview(fresh, positioned: .above, relativeTo: backdrop)
        NSLayoutConstraint.activate([
            fresh.leadingAnchor.constraint(equalTo: content.leadingAnchor),
            fresh.trailingAnchor.constraint(equalTo: content.trailingAnchor),
            fresh.topAnchor.constraint(equalTo: content.topAnchor),
            fresh.bottomAnchor.constraint(equalTo: content.bottomAnchor),
        ])
        webView = fresh
        webViewReloadNeeded = false
        nativeInput?.configure(web: fresh)
    }
    @objc private func completePendingUpdate() {
        guard !completingUpdate, window.attachedSheet == nil else { showWindow(); return }
        let alert = NSAlert()
        alert.messageText = CageLanguage.text("完成更新")
        alert.informativeText = CageLanguage.text("终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。")
        alert.addButton(withTitle: CageLanguage.text("确定"))
        // AppKit gives Esc only to a button named "Cancel".
        alert.addButton(withTitle: CageLanguage.text("取消")).keyEquivalent = "\u{1b}"
        present(alert) { response in
            if response == .alertFirstButtonReturn { self.bootstrap(options: ["--complete-update"]) }
        }
    }
    private func action(_ name: String) { webView.evaluateJavaScript("window.cageNativeAction?.('\(name)')", completionHandler: nil) }
    private func requestEntry(options: [String] = [], _ completion: @escaping (Result<CageBackend.Entry, CageBackend.Failure>) -> Void) {
        let executable = Bundle.main.url(forResource: "cage", withExtension: nil)
        DispatchQueue.global(qos: .userInitiated).async {
            let result = CageBackend.desktop(executable, options: options)
            DispatchQueue.main.async { completion(result) }
        }
    }
    private func bootstrap(options: [String] = []) {
        // While an update installs, a start would race the stop and the
        // installation. While one is completed, it would open the backend that
        // is being stopped, and the completion's answer would be lost.
        guard !appUpdater.installing, !completingUpdate else { return }
        completingUpdate = options.contains("--complete-update")
        bootstrapGeneration += 1
        let generation = bootstrapGeneration
        loading.stringValue = options.contains("--complete-update") ? CageLanguage.text("正在停止环境并切换到新版后台…") : CageLanguage.text("正在启动工作台…")
        tray.showConnecting()
        if !starting { loading.isHidden = false; webView.isHidden = true }
        retry.isHidden = true; completeUpdateButton.isHidden = true; existingEnvironmentButton.isHidden = true
        requestEntry(options: options) { result in
            guard generation == self.bootstrapGeneration else { return }
            self.completingUpdate = false
            switch result {
            case .success(let entry):
                self.controllerNeedsUpdate = entry.status != "ready"
                self.completeUpdateMenu.isHidden = !self.controllerNeedsUpdate
                self.window.title = self.controllerNeedsUpdate ? CageLanguage.text("Cage lite（更新待完成）") : "Cage lite"
                if let url = entry.url { self.expectedPort = url.port!; self.webView.load(URLRequest(url: url)) }
                else {
                    self.displayError(entry.message); self.completeUpdateButton.isHidden = false; self.existingEnvironmentButton.isHidden = false
                    self.tray.showChoice()
                }
            case .failure(.reported(let message)):
                self.displayError(message)
            case .failure(.timedOut):
                self.showError(CageLanguage.text("启动工作台失败：等待本机后台响应超时。请点击“重试连接”；仍失败时请保留此提示并反馈给维护者。"))
            case .failure(.code(let code)):
                self.showError(CageLanguage.format("启动工作台失败：本机后台未返回可识别的原因（错误代码 {0}）。请点击“重试连接”；仍失败时请保留此提示并反馈给维护者。", code))
            }
        }
    }
    private func browserFile(_ operation: String, id: String, connection: String = "local", path: String? = nil, reply: @escaping (Any?, String?) -> Void) {
        guard UUID(uuidString: id) != nil else { reply(nil,"下载标识无效"); return }
        fileCommand(["browser-file", "--json", "--connection", connection, operation, id] + (path.map { [$0] } ?? []), reply: reply)
    }
    private func clipboardCacheCommand(_ action: String, id: String = "", reply: @escaping (Any?, String?) -> Void) {
        guard let data = try? JSONSerialization.data(withJSONObject: ["action": action, "cache_id": id]),
              let request = String(data: data, encoding: .utf8) else { reply(nil,"剪贴板缓存请求无效"); return }
        fileCommand(["clipboard-files", "--json", "cache", request], replyLimit: 30 << 20, seconds: 10, reply: reply)
    }
    private func watchClipboardCaches() {
        guard clipboardCacheTimer == nil else { return }
        clipboardCacheTimer = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { [weak self] _ in self?.collectClipboardCaches() }
        restoreClipboardCaches()
    }
    private func restoreClipboardCaches() {
        clipboardCacheCommand("list") { result, _ in
            self.clipboardCacheLoaded = true
            for selection in (result as? [String:Any])?["selections"] as? [[String:Any]] ?? [] {
                if let id = selection["cache_id"] as? String, let paths = selection["paths"] as? [String], !paths.isEmpty {
                    self.clipboardCopies[id] = paths
                }
            }
            self.collectClipboardCaches()
        }
    }
    private func releaseClipboardCache(_ id: String, completion: @escaping () -> Void = {}) {
        guard !id.isEmpty else { completion(); return }
        clipboardReleasing.insert(id)
        clipboardCacheCommand("release", id: id) { _, error in
            self.clipboardReleasing.remove(id)
            if error == nil { self.clipboardCopies.removeValue(forKey: id) }
            completion()
        }
    }
    private func collectClipboardCaches() {
        guard clipboardCacheLoaded else { return }
        let selected = (NSPasteboard.general.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly:true]) as? [URL] ?? []).map(\.path)
        let readers = clipboardReaders.values.flatMap { $0 }
        for (id, paths) in clipboardCopies {
            guard !clipboardPending.contains(id), !clipboardReleasing.contains(id), let first = paths.first else { continue }
            let root = URL(fileURLWithPath: first).deletingLastPathComponent().standardizedFileURL.path
            let referenced = (selected + readers).contains { path in
                let path = URL(fileURLWithPath: path).standardizedFileURL.path
                return path == root || path.hasPrefix(root + "/") || root.hasPrefix(path + "/")
            }
            if !referenced { releaseClipboardCache(id) }
        }
    }
    private func fileCommand(_ arguments: [String], replyLimit: Int = 65536, seconds: TimeInterval = 1800, clipboardReader: UUID? = nil, reply: @escaping (Any?, String?) -> Void) {
        guard let executable = Bundle.main.url(forResource: "cage", withExtension: nil) else { reply(nil,"无法找到文件传递组件"); return }
        let generation = clipboardGeneration
        DispatchQueue.global(qos: .userInitiated).async {
            let process = Process(); process.executableURL = executable
            process.arguments = arguments
            let output = Pipe(); process.standardOutput = output; process.standardError = FileHandle.nullDevice
            do {
                if let reader = clipboardReader {
                    try DispatchQueue.main.sync {
                        guard generation == self.clipboardGeneration else { throw CageUpdateError("剪贴板文件传递已取消") }
                        try process.run()
                        self.clipboardSends[reader] = process
                    }
                } else { try process.run() }
                let timeout = DispatchWorkItem { if process.isRunning { process.terminate() } }
                DispatchQueue.global().asyncAfter(deadline: .now() + seconds, execute: timeout)
                defer { timeout.cancel() }
                let data = output.fileHandleForReading.readDataToEndOfFile(); process.waitUntilExit()
                guard data.count <= replyLimit, let result = try JSONSerialization.jsonObject(with: data) as? [String:Any] else { throw CageUpdateError("文件操作未返回有效结果") }
                DispatchQueue.main.async {
                    if let reader = clipboardReader { self.clipboardSends.removeValue(forKey: reader) }
                    reply(process.terminationStatus == 0 ? result : nil, process.terminationStatus == 0 ? nil : result["message"] as? String ?? "文件操作失败")
                }
            } catch {
                CageDiagnostics.record(error.localizedDescription)
                DispatchQueue.main.async {
                    if let reader = clipboardReader { self.clipboardSends.removeValue(forKey: reader) }
                    reply(nil,clipboardReader != nil && generation != self.clipboardGeneration ? "剪贴板文件传递已取消" : error.localizedDescription)
                }
            }
        }
    }
    private func rememberFiles(_ urls: [URL]) throws -> [String: Any] {
        guard !urls.isEmpty, urls.count <= 100 else { throw CageUpdateError("请选择 1 至 100 个文件") }
        for url in urls {
            guard url.isFileURL, url.host == nil || url.host == "" || url.host == "localhost" else { throw CageUpdateError("请选择本机文件") }
            let values = try url.resourceValues(forKeys: [.isRegularFileKey, .isSymbolicLinkKey, .fileSizeKey])
            guard values.isRegularFile == true, values.isSymbolicLink != true else { throw CageUpdateError("请选择普通文件，暂不支持文件夹或链接") }
            guard let size = values.fileSize, size <= 2 * 1024 * 1024 * 1024 else { throw CageUpdateError("每个文件不能超过 2 GB") }
        }
        let now = Date()
        fileSelections = fileSelections.filter { $0.value.expires > now }
        if fileSelections.count >= 16, let oldest = fileSelections.min(by: { $0.value.expires < $1.value.expires }) { fileSelections.removeValue(forKey: oldest.key) }
        let id = UUID().uuidString
        fileSelections[id] = (urls.map(\.path), now.addingTimeInterval(600))
        return ["fileSelection": id, "count": urls.count]
    }
    private func showError(_ text: String) { CageDiagnostics.record(text); displayError(text) }
    // A failure the backend already logged shows without a second report.
    private func displayError(_ text: String) {
        endStartup()
        tray.showError()
        loading.stringValue = CageLanguage.text(text); loading.isHidden = false; retry.isHidden = false; webView.isHidden = true
    }
    private func applyAppearance(_ value: [String:Any]) {
        let mode = value["mode"] as? String ?? "system"
        NSApp.appearance = mode == "system" ? nil : NSAppearance(named: mode == "dark" ? .darkAqua : .aqua)
        let translucent = value["translucent"] as? Bool ?? false
        backdrop.isHidden = !translucent
        window.isOpaque = !translucent
        if let background = value["background"] as? String, background.hasPrefix("#"), background.count == 7,
           let hex = UInt32(background.dropFirst(), radix: 16) {
            window.backgroundColor = NSColor(srgbRed: Double((hex >> 16) & 255)/255, green: Double((hex >> 8) & 255)/255, blue: Double(hex & 255)/255, alpha: 1)
        } else {
            window.backgroundColor = .windowBackgroundColor
        }
        loading.textColor = .labelColor
    }
    private func presentNavigationError(_ error: Error) {
        CageDiagnostics.record("Workbench navigation failed: \(error)")
        let failure = error as NSError
        switch failure.code {
        case NSURLErrorTimedOut: showError(CageLanguage.text("打开工作台失败：等待本机后台响应超时。请点击“重试连接”；仍失败时请保留此错误提示并反馈给维护者。后台任务不会因此自动结束。"))
        case NSURLErrorCannotConnectToHost: showError(CageLanguage.text("打开工作台失败：本机后台没有接受连接，可能尚未启动或已经退出。请点击“重试连接”；仍失败时请保留此错误提示并反馈给维护者。后台任务不会因此自动结束。"))
        case NSURLErrorNetworkConnectionLost: showError(CageLanguage.text("打开工作台失败：本机工作台连接在加载完成前中断。请点击“重试连接”；仍失败时请保留此错误提示并反馈给维护者。后台任务不会因此自动结束。"))
        default: showError(CageLanguage.format("打开工作台失败：内置网页组件未能加载本机工作台（错误代码 {0}）。请点击“重试连接”；仍失败时请保留此错误提示并反馈给维护者。后台任务不会因此自动结束。", String(failure.code)))
        }
    }
    func webView(_ webView: WKWebView, didCommit navigation: WKNavigation!) {
        guard webView === self.webView, navigation !== splashNavigation else { return }
        // The new document: drops what the old page still said meanwhile.
        tray.pageLeaves()
    }
    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        guard webView === self.webView else { return }
        if navigation === splashNavigation {
            splashNavigation = nil
            // A workbench load that already replaced it shows itself.
            guard starting, loading.isHidden else { return }
            webView.isHidden = false
            // The workbench's first page continues this splash.
            webView.configuration.userContentController.addUserScript(WKUserScript(source: CageStartupSplash.handoffScript(splashBackground, shown: Date()), injectionTime: .atDocumentStart, forMainFrameOnly: true))
            return
        }
        endStartup()
        loading.isHidden = true; retry.isHidden = true; completeUpdateButton.isHidden = true; existingEnvironmentButton.isHidden = true; webView.isHidden = false; window.makeFirstResponder(webView); publishWindowVisibility(); publishRefresh(force: true)
        tray.showPage()
        askTrayState()
    }
    // A page that stays in place (a navigation that was canceled) does not
    // report again by itself.
    private func askTrayState() { webView.evaluateJavaScript("window.dispatchEvent(new Event('cage-tray-state'))", completionHandler: nil) }
    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        guard webView === self.webView, navigation !== splashNavigation else { return }
        let failure = error as NSError
        if failure.domain == NSURLErrorDomain && failure.code == NSURLErrorCancelled { askTrayState(); return }
        presentNavigationError(error)
    }
    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        guard webView === self.webView, navigation !== splashNavigation else { return }
        let failure = error as NSError
        if failure.domain == NSURLErrorDomain && failure.code == NSURLErrorCancelled { askTrayState(); return }
        presentNavigationError(error)
    }
    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        guard webView === self.webView else { return }
        CageDiagnostics.record("WebKit content process terminated")
        let now = Date()
        let rapidCrash = lastWebProcessTermination.map { now.timeIntervalSince($0) < 15 } ?? false
        lastWebProcessTermination = now
        // While an update installs, no backend is started for a new page.
        if rapidCrash || appUpdater.installing {
            webViewReloadNeeded = true
            showError(CageLanguage.text("工作台显示进程已退出。后台任务保留，可重试连接。"))
            return
        }
        endStartup()
        installWebView()
        bootstrap(options: controllerNeedsUpdate ? ["--existing"] : [])
    }
    func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        if webView === self.webView, splashPending, navigationAction.request.url?.absoluteString == "about:blank" {
            splashPending = false
            decisionHandler(.allow); return
        }
        guard webView === self.webView, let url = navigationAction.request.url, url.scheme == "http", url.host == "localhost", url.port == expectedPort else { decisionHandler(.cancel); return }
        if navigationAction.targetFrame?.isMainFrame == true { tray.pageLeaves() }
        decisionHandler(.allow)
    }
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage, replyHandler: @escaping (Any?, String?) -> Void) {
        let origin = message.frameInfo.securityOrigin
        guard message.webView === self.webView, message.frameInfo.isMainFrame, origin.protocol == "http", origin.host == "localhost", origin.port == expectedPort, let body = message.body as? [String:Any], let action = body["action"] as? String else { replyHandler(nil,"请求来源无效"); return }
        switch action {
        case "remoteInput":
            replyHandler(nativeInput.handle(body), nil)
        case "accountDevice":
            guard !controllerNeedsUpdate, !accountDeviceBusy,
                  let operation = body["operation"] as? String, ["status", "enable", "disable", "unlock"].contains(operation) else { replyHandler(nil,"账户操作正在进行或后台需要更新，请稍后重试"); return }
            accountDeviceBusy = true
            let kind = body["kind"] as? String
            let connection = body["connection_id"] as? String ?? "local"
            let reason = CageLanguage.text("解锁你的 Cage lite 工作空间")
            requestEntry { result in
                guard case .success(let entry) = result, let url = entry.url else {
                    self.accountDeviceBusy = false; replyHandler(nil,"无法连接本地账户，请重新打开 Cage lite"); return
                }
                Task.detached {
                    do {
                        let client = try CageAccountDevice(entry: url, connection: connection)
                        let value = try await client.handle(operation: operation, kind: kind, reason: reason)
                        await MainActor.run { self.accountDeviceBusy = false; replyHandler(value,nil) }
                    } catch {
                        await MainActor.run { self.accountDeviceBusy = false; replyHandler(nil,error.localizedDescription) }
                    }
                }
            }
        // verifySystemAccount, as on Windows: the Mac confirms its
        // signed-in user (Touch ID or the login password) in place of a
        // forgotten Cage password; only then does the launcher ask the
        // workload for a one-time proof. A Mac account without a password is
        // verified by having none. The system's prompt itself was never tried.
        case "verifySystemAccount":
            let operation = body["operation"] as? String ?? ""
            if operation == "status" { replyHandler(["available": true], nil); return }
            guard operation == "verify", !systemAccountBusy, !controllerNeedsUpdate else { replyHandler(nil, "系统账户验证操作无效"); return }
            systemAccountBusy = true
            var reason = (body["reason"] as? String ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            if reason.isEmpty || reason.count > 200 { reason = "Cage lite" }
            let finish: (Any?, String?) -> Void = { value, error in
                DispatchQueue.main.async { self.systemAccountBusy = false; replyHandler(value, error) }
            }
            let mint: () -> Void = {
                DispatchQueue.global(qos: .userInitiated).async {
                    guard let executable = Bundle.main.url(forResource: "cage", withExtension: nil) else { finish(nil, "系统账户验证未通过"); return }
                    let process = Process(), output = Pipe()
                    process.executableURL = executable
                    process.arguments = ["account-proof", "--json"]
                    process.standardOutput = output
                    process.standardError = FileHandle.nullDevice
                    do {
                        try process.run()
                        let data = output.fileHandleForReading.readDataToEndOfFile()
                        process.waitUntilExit()
                        let reply = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any]
                        if process.terminationStatus == 0, let proof = reply?["proof"] as? String, proof.count == 64 {
                            finish(["verified": true, "proof": proof], nil)
                        } else {
                            finish(nil, reply?["message"] as? String ?? "系统账户验证未通过")
                        }
                    } catch { finish(nil, error.localizedDescription) }
                }
            }
            let context = LAContext()
            var policyError: NSError?
            if !context.canEvaluatePolicy(.deviceOwnerAuthentication, error: &policyError) {
                if policyError?.code == LAError.passcodeNotSet.rawValue { mint() } else { finish(["verified": false], nil) }
                return
            }
            context.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: reason) { verified, error in
                if verified { mint(); return }
                switch (error as? LAError)?.code {
                case .userCancel?, .appCancel?, .systemCancel?: finish(["verified": false, "cancelled": true], nil)
                default: finish(["verified": false], nil)
                }
            }
        case "exportDiagnostics":
            guard !nativeFilePanelOpen else { replyHandler(nil,"请先完成当前文件窗口"); return }
            let panel = NSSavePanel(); panel.title = CageLanguage.text("导出诊断包"); panel.nameFieldStringValue = "cage-diagnostics.zip"
            panel.allowedContentTypes = [.zip]; nativeFilePanelOpen = true
            panel.beginSheetModal(for: window) { response in
                self.nativeFilePanelOpen = false
                guard response == .OK, let url = panel.url else { replyHandler(["canceled":true],nil); return }
                self.fileCommand(["diagnostics", "--json", "--connection", body["connection_id"] as? String ?? "local", url.path], reply: replyHandler)
            }
        case "workbenchReady":
            guard !controllerNeedsUpdate else { replyHandler(nil,"后台版本尚未同步，更新未完成"); return }
            appUpdater?.markLaunchReady()
            replyHandler(true,nil)
        case "appReference":
            let path: String
            switch body["kind"] as? String {
            case "source": path = "commits/main"
            case "releases": path = "releases"
            case "license": path = "blob/main/LICENSE"
            case "third-party": path = "blob/main/THIRD_PARTY_LICENSES"
            case "proxy-migration": path = "blob/main/docs/guide/network.md#%E4%BB%8E%E6%9C%AC%E6%9C%BA%E4%BB%A3%E7%90%86%E8%BD%AF%E4%BB%B6%E5%AF%BC%E5%85%A5"
            default: replyHandler(nil,"未知的项目页面"); return
            }
            let opened = NSWorkspace.shared.open(URL(string: "https://github.com/gege-tlph/Claude-Cage/" + path)!)
            replyHandler(opened ? true : nil, opened ? nil : "无法打开项目页面，请检查默认浏览器")
        case "appUpdate":
            guard let operation = body["operation"] as? String, ["status", "check", "install", "complete", "cancel"].contains(operation) else { replyHandler(nil,"更新操作无效"); return }
            replyHandler(appUpdater.handle(operation),nil)
        case "refreshLanguage":
            CageLanguage.refresh()
            makeMenus()
            retry.title = CageLanguage.text("重试连接")
            existingEnvironmentButton.title = CageLanguage.text("打开现有环境保存文件")
            completeUpdateButton.title = CageLanguage.text("保存后停止环境并完成更新")
            window.title = controllerNeedsUpdate ? CageLanguage.text("Cage lite（更新待完成）") : "Cage lite"
            tray.languageChanged()
            replyHandler(true, nil)
        case "appearance":
            guard let mode = body["mode"] as? String, ["system", "light", "dark"].contains(mode), let background = body["background"] as? String, background.range(of: "^#[0-9a-fA-F]{6}$", options: .regularExpression) != nil else { replyHandler(nil,"外观参数无效"); return }
            let value: [String:Any] = ["mode":mode,"background":background,"translucent":body["translucent"] as? Bool ?? false]
            UserDefaults.standard.set(value, forKey: "cage.windowAppearance")
            applyAppearance(value)
            replyHandler(true,nil)
        case "clipboardRead": replyHandler(NSPasteboard.general.string(forType:.string) ?? "",nil)
        case "clipboardRevision": watchClipboardCaches(); replyHandler(CageSharedClipboard.revision(.general),nil)
        case "clipboardSyncCancel":
            clipboardGeneration += 1
            for process in clipboardSends.values where process.isRunning { process.terminate() }
            replyHandler(true,nil)
        case "clipboardSyncRelease":
            guard let id = body["files"] as? String, UUID(uuidString: id) != nil else { replyHandler(nil,"剪贴板文件标识无效"); return }
            fileCommand(["clipboard-files", "--json", "--connection", body["connection_id"] as? String ?? "local", "release", id], reply: replyHandler)
        case "clipboardSyncRead":
            watchClipboardCaches()
            let board = NSPasteboard.general
            let revision = CageSharedClipboard.revision(board)
            if let urls = board.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly:true]) as? [URL], !urls.isEmpty {
                clipboardSync.forgetImage()
                if body["defer_files"] as? Bool == true { replyHandler(["revision":revision,"files_pending":true,"count":urls.count],nil); return }
                let reader = UUID(), generation = clipboardGeneration
                clipboardReaders[reader] = urls.map(\.path)
                fileCommand(["clipboard-files", "--json", "--connection", body["connection_id"] as? String ?? "local", "send"] + urls.map(\.path), clipboardReader: reader) { result, error in
                    defer { self.clipboardReaders.removeValue(forKey: reader); self.collectClipboardCaches() }
                    guard error == nil, var payload = result as? [String:Any] else { replyHandler(nil,error ?? "剪贴板文件传递失败"); return }
                    if generation != self.clipboardGeneration || CageSharedClipboard.revision(board) != revision, let id = payload["files"] as? String {
                        self.fileCommand(["clipboard-files", "--json", "--connection", body["connection_id"] as? String ?? "local", "release", id]) { _, _ in }
                    }
                    payload["revision"] = revision
                    replyHandler(payload,nil)
                }
            } else {
                let content = clipboardSync.read(board, revision: revision, initial: body["initial"] as? Bool ?? false)
                replyHandler(content.reply,content.error)
            }
        case "clipboardSyncWrite":
            watchClipboardCaches()
            let board = NSPasteboard.general
            let generation = clipboardGeneration
            let expected = body["revision"] as? Int
            let write: ([URL]?, String) -> Void = { urls, cache in
                guard generation == self.clipboardGeneration, expected == nil || CageSharedClipboard.revision(board) == expected else {
                    self.clipboardPending.remove(cache)
                    self.releaseClipboardCache(cache) { replyHandler(["superseded":true,"revision":CageSharedClipboard.revision(board)],nil) }
                    return
                }
                defer { self.clipboardPending.remove(cache); self.collectClipboardCaches() }
                var written = false
                if let urls {
                    self.clipboardSync.forgetImage()
                    board.clearContents(); written = board.writeObjects(urls as [NSURL])
                } else if let encoded = body["png"] as? String, let data = Data(base64Encoded:encoded) {
                    let result = self.clipboardSync.write(png: data, to: board)
                    if let error = result.error { replyHandler(nil,error); return }
                    written = result.written
                } else if let text = body["text"] as? String, text.utf8.count <= 2 * 1024 * 1024 {
                    written = self.clipboardSync.write(text: text, to: board)
                } else { replyHandler(nil,"剪贴板内容格式或大小无效"); return }
                guard written else { replyHandler(nil,"剪贴板写入失败"); return }
                if !cache.isEmpty { self.clipboardCacheCommand("publish", id: cache) { _, _ in } }
                replyHandler(["revision":CageSharedClipboard.revision(board)],nil)
            }
            if let id = body["files"] as? String, UUID(uuidString:id) != nil {
                fileCommand(["clipboard-files","--json","--connection",body["connection_id"] as? String ?? "local","receive",id]) { result, error in
                    guard error == nil, let paths = (result as? [String:Any])?["paths"] as? [String] else { self.restoreClipboardCaches(); replyHandler(nil,error ?? "剪贴板文件读取失败"); return }
                    let cache = (result as? [String:Any])?["cache_id"] as? String ?? ""
                    if !cache.isEmpty { self.clipboardCopies[cache] = paths; self.clipboardPending.insert(cache) }
                    write(paths.map { URL(fileURLWithPath:$0) }, cache)
                }
            } else { write(nil, "") }
        case "clipboardReadContent":
            let board = NSPasteboard.general
            if let urls = board.readObjects(forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true]) as? [URL], !urls.isEmpty {
                do { replyHandler(try rememberFiles(urls), nil) }
                catch { replyHandler(nil, error.localizedDescription) }
            } else {
                let content = CageSharedClipboard.paste(board)
                replyHandler(content.reply,content.error)
            }
        case "chooseUploadFiles":
            guard !nativeFilePanelOpen else { replyHandler(nil,"请先完成当前文件窗口"); return }
            let panel = NSOpenPanel()
            panel.canChooseDirectories = false; panel.canChooseFiles = true
            panel.allowsMultipleSelection = body["multiple"] as? Bool ?? false
            panel.title = CageLanguage.text("选择本机文件"); panel.prompt = CageLanguage.text("选择")
            nativeFilePanelOpen = true
            panel.beginSheetModal(for: window) { response in
                self.nativeFilePanelOpen = false
                guard response == .OK else { replyHandler(["canceled":true],nil); return }
                do { replyHandler(try self.rememberFiles(panel.urls), nil) }
                catch { replyHandler(nil, error.localizedDescription) }
            }
        case "uploadHostFiles":
            guard let selection = body["selection"] as? String,
                  let target = body["target"] as? String, ["browser", "desktop", "terminal"].contains(target),
                  let id = body["id"] as? String, (target == "terminal" ? id.range(of: "^[a-f0-9]{16}$", options: .regularExpression) != nil : UUID(uuidString: id) != nil),
                  let files = fileSelections.removeValue(forKey: selection), files.expires > Date() else {
                replyHandler(nil,"文件选择已过期，请重新复制或选择文件"); return
            }
            fileCommand(["upload-files", "--json", "--connection", body["connection_id"] as? String ?? "local", target, id] + files.paths, reply: replyHandler)
        case "clipboardWrite":
            guard let text = body["text"] as? String else { replyHandler(nil,"缺少文本"); return }
            NSPasteboard.general.clearContents(); NSPasteboard.general.setString(text, forType:.string); replyHandler(true,nil)
        case "saveBrowserDownload":
            guard !nativeFilePanelOpen, let id = body["id"] as? String, UUID(uuidString:id) != nil else { replyHandler(nil,"请先完成当前文件窗口"); return }
            let panel = NSSavePanel(); panel.canCreateDirectories = true
            panel.nameFieldStringValue = ((body["name"] as? String ?? "download") as NSString).lastPathComponent
            panel.prompt = CageLanguage.text("保存"); panel.title = CageLanguage.text("将下载另存为到本机")
            nativeFilePanelOpen = true
            panel.beginSheetModal(for: window) { response in
                self.nativeFilePanelOpen = false
                guard response == .OK, let url = panel.url else { replyHandler(["canceled":true],nil); return }
                self.browserFile("save",id:id,connection:body["connection_id"] as? String ?? "local",path:url.path,reply:replyHandler)
            }
        case "desktopFileAction":
            guard let id = body["id"] as? String, UUID(uuidString:id) != nil else { replyHandler(nil,"文件打开标识无效"); return }
            fileCommand(["desktop-file", "--json", "--connection", body["connection_id"] as? String ?? "local", id], reply: replyHandler)
        case "browserDownloadAction":
            guard let id = body["id"] as? String, let operation = body["operation"] as? String, ["open","reveal"].contains(operation) else { replyHandler(nil,"下载操作无效"); return }
            browserFile(operation,id:id,connection:body["connection_id"] as? String ?? "local",reply:replyHandler)
        case "importTheme":
            guard !nativeFilePanelOpen else { replyHandler(nil,"请先完成当前文件窗口"); return }
            let panel = NSOpenPanel()
            panel.allowedContentTypes = [.json]; panel.allowsMultipleSelection = false
            panel.canChooseDirectories = false; panel.canChooseFiles = true; panel.prompt = CageLanguage.text("导入主题")
            nativeFilePanelOpen = true
            panel.beginSheetModal(for: window) { response in
                self.nativeFilePanelOpen = false
                guard response == .OK, let url = panel.url else { replyHandler("", nil); return }
                do {
                    let handle = try FileHandle(forReadingFrom: url); defer { try? handle.close() }
                    let data = try handle.read(upToCount: 256 * 1024 + 1) ?? Data()
                    guard data.count <= 256 * 1024, let text = String(data: data, encoding: .utf8) else { replyHandler(nil, "请选择不超过 256 KB 的 UTF-8 JSON 主题文件"); return }
                    replyHandler(text, nil)
                } catch { replyHandler(nil, "无法读取主题文件，请检查文件权限") }
            }
        case "saveRecoveryKey":
            guard !nativeFilePanelOpen else { replyHandler(nil, "请先完成当前文件窗口"); return }
            guard let key = body["key"] as? String, key.utf8.count == 71,
                  key.range(of: "^[A-F0-9]{8}(-[A-F0-9]{8}){7}$", options: .regularExpression) != nil,
                  let data = (key + "\n").data(using: .utf8) else { replyHandler(nil, "恢复密钥格式无效"); return }
            let panel = NSSavePanel(); panel.allowedContentTypes = [.plainText]; panel.canCreateDirectories = true
            panel.nameFieldStringValue = CageLanguage.text("账户恢复密钥.txt"); panel.prompt = CageLanguage.text("保存"); panel.title = CageLanguage.text("保存账户恢复密钥")
            nativeFilePanelOpen = true
            panel.beginSheetModal(for: window) { response in
                self.nativeFilePanelOpen = false
                guard response == .OK, let url = panel.url else { replyHandler(false, nil); return }
                do {
                    try data.write(to: url, options: .atomic)
                    try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: url.path)
                    replyHandler(true, nil)
                } catch { replyHandler(nil, "恢复密钥未能保存，请检查保存位置的权限") }
            }
        case "exportTheme":
            guard !nativeFilePanelOpen else { replyHandler(nil,"请先完成当前文件窗口"); return }
            guard let text = body["text"] as? String, let data = text.data(using: .utf8), data.count <= 256 * 1024,
                  let document = try? JSONSerialization.jsonObject(with: data) as? [String: Any], document["format"] as? String == "cage-theme", document["version"] as? Int == 1 else { replyHandler(nil, "主题文件格式无效"); return }
            let panel = NSSavePanel(); panel.allowedContentTypes = [.json]; panel.canCreateDirectories = true
            let filename = (body["filename"] as? String ?? "Cage.cage-theme.json") as NSString
            panel.nameFieldStringValue = filename.lastPathComponent; panel.prompt = CageLanguage.text("导出主题")
            nativeFilePanelOpen = true
            panel.beginSheetModal(for: window) { response in
                self.nativeFilePanelOpen = false
                guard response == .OK, let url = panel.url else { replyHandler(false, nil); return }
                do { try data.write(to: url, options: .atomic); replyHandler(true, nil) }
                catch { replyHandler(nil, "主题未能导出，请检查保存位置的权限") }
            }
        case "shareLocalProject":
            guard !nativeFilePanelOpen, let connection = body["connection_id"] as? String,
                  !connection.isEmpty, let mode = body["mode"] as? String, ["read","write"].contains(mode)
            else { replyHandler(nil,"请在云端工作台重新选择项目"); return }
            let panel = NSOpenPanel()
            panel.canChooseDirectories = true; panel.canChooseFiles = false
            panel.canCreateDirectories = false; panel.allowsMultipleSelection = false
            panel.prompt = CageLanguage.text(mode == "write" ? "允许云端读写" : "允许云端读取")
            panel.message = CageLanguage.text(mode == "write" ? "云端 Cage lite 可以读取、修改和删除所选项目中的文件。" : "云端 Cage lite 可以读取所选项目中的文件。")
            nativeFilePanelOpen = true
            panel.beginSheetModal(for: window) { response in
                self.nativeFilePanelOpen = false
                guard response == .OK, let url = panel.url else { replyHandler(["canceled":true],nil); return }
                self.fileCommand(["share-project", "--json", "--connection", connection, mode, url.path], reply: replyHandler)
            }
        case "chooseFolder":
            guard !nativeFilePanelOpen else { replyHandler(nil,"请先完成当前文件窗口"); return }
            let panel = NSOpenPanel(); panel.canChooseDirectories = true; panel.canChooseFiles = false; panel.canCreateDirectories = true; panel.allowsMultipleSelection = false
            let storage = (body["purpose"] as? String) == "environmentStorage"
            panel.prompt = CageLanguage.text(storage ? "选择文件夹" : "共享此项目")
            panel.message = CageLanguage.text(storage ? "请选择用于保存镜像和虚拟磁盘的空文件夹。" : "仅此文件夹会与 Cage lite 共享。请选择具体项目。")
            nativeFilePanelOpen = true
            panel.beginSheetModal(for:window) { response in self.nativeFilePanelOpen = false; replyHandler(response == .OK ? panel.url?.path : "",nil) }
        case "notificationStatus":
            queryNotificationStatus { status in replyHandler(status, nil) }
        case "requestNotificationPermission":
            requestNotificationAuthorization { status in replyHandler(status, nil) }
        case "showNotification":
            deliverNotification(body: body, reply: replyHandler)
        case "approvalWaiting":
            // The approval questions that wait in the window now. The user may be
            // in another App: the window stays where it is, and a mark says that
            // something waits (CageWaitingQuestions). Its Dock icon bounces once.
            if tray.ask(CageWaitingQuestions.parse(body), inFront: inFront), body["still"] as? Bool != true {
                NSApp.requestUserAttention(.informationalRequest)
            }
            replyHandler(true, nil)
        case "focusWindow":
            // The same from a page of an older backend (upstream 0a89cd51, dda5db38).
            showWindow()
            replyHandler(true, nil)
        case "trayState":
            tray.pageSays(body)
            replyHandler(true, nil)
        case "hostPermissions":
            // What macOS lets this App, and so the plugins on this computer, do;
            // "guide" goes to System Settings with the user (PermissionGuide.swift).
            switch body["operation"] as? String {
            case "status":
                CagePermission.status { allowed in replyHandler(Dictionary(uniqueKeysWithValues: allowed.map { ($0.key.rawValue, $0.value) }), nil) }
            case "guide":
                guidedPlugin = body["plugin"] as? String
                permissionGuide.start(CagePermission.parse(body["needs"]))
                replyHandler(true, nil)
            // After macOS opened the App again for a permission: the plugin it
            // was for, once.
            case "return": replyHandler(CageGuideReturn.take() ?? "", nil)
            default: replyHandler(nil, "系统权限操作无效")
            }
        case "openNotificationSettings":
            if let url = URL(string: "x-apple.systempreferences:com.apple.Notifications-Settings.extension") {
                replyHandler(NSWorkspace.shared.open(url), nil)
            } else {
                replyHandler(false, nil)
            }
        case "refreshSession":
            guard !appUpdater.installing else { replyHandler(nil,"正在安装更新，Cage lite 将自动重新启动"); return }
            requestEntry(options: controllerNeedsUpdate ? ["--existing"] : []) { result in
                switch result {
                case .success(let entry):
                    if let url = entry.url { replyHandler(["url":url.absoluteString],nil) }
                    else { replyHandler(nil,entry.message) }
                case .failure: replyHandler(nil,"工作台会话恢复失败，请重新连接后重试。")
                }
            }
        case "reconnect": replyHandler(true,nil); bootstrap()
        case "quitNow":
            replyHandler(true, nil)
            if let completePendingQuit = pendingQuitCompletion {
                allowQuit = true
                completePendingQuit(true)
            } else {
                quitWithoutAsking()
            }
        default: replyHandler(nil,"未知操作")
        }
    }
    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) { let alert = NSAlert(); alert.messageText = message; present(alert) { _ in completionHandler() } }
    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping ([URL]?) -> Void) {
        let origin = frame.securityOrigin
        guard frame.isMainFrame, origin.protocol == "http", origin.host == "localhost", origin.port == expectedPort, !nativeFilePanelOpen else { completionHandler(nil); return }
        let panel = NSOpenPanel(); panel.canChooseFiles = true; panel.canChooseDirectories = false
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.title = CageLanguage.text("选择本机文件"); nativeFilePanelOpen = true
        panel.beginSheetModal(for: window) { response in
            self.nativeFilePanelOpen = false
            completionHandler(response == .OK ? panel.urls : nil)
        }
    }
    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) { let alert = NSAlert(); alert.messageText = message; alert.addButton(withTitle:CageLanguage.text("确定")); alert.addButton(withTitle:CageLanguage.text("取消")).keyEquivalent = "\u{1b}"; present(alert) { completionHandler($0 == .alertFirstButtonReturn) } }
    func webView(_ webView: WKWebView, requestMediaCapturePermissionFor origin: WKSecurityOrigin, initiatedByFrame frame: WKFrameInfo, type: WKMediaCaptureType, decisionHandler: @escaping (WKPermissionDecision) -> Void) {
        if type == .microphone && frame.isMainFrame && origin.protocol == "http" && origin.host == "localhost" && expectedPort > 0 && origin.port == expectedPort {
            decisionHandler(.grant)
            return
        }
        decisionHandler(.deny)
    }
    private var notificationsAvailable: Bool {
        Bundle.main.bundleURL.pathExtension == "app"
    }
    private func notificationPermissionName(_ status: UNAuthorizationStatus) -> String {
        switch status {
        case .authorized: return "authorized"
        case .provisional: return "provisional"
        case .denied: return "denied"
        case .notDetermined: return "not_determined"
        @unknown default: return "denied"
        }
    }
    private func queryNotificationStatus(_ reply: @escaping ([String: Any]) -> Void) {
        guard notificationsAvailable else {
            reply(["supported": false, "permission": "unsupported", "canOpenSettings": false, "sound": false])
            return
        }
        UNUserNotificationCenter.current().getNotificationSettings { settings in
            DispatchQueue.main.async {
                reply([
                    "supported": true,
                    "permission": self.notificationPermissionName(settings.authorizationStatus),
                    "canOpenSettings": true,
                    "sound": true,
                ])
            }
        }
    }
    // Only the settings page asks for permission: turning a notification
    // option on, "Allow notifications", or the test button.
    private func requestNotificationAuthorization(_ reply: @escaping ([String: Any]) -> Void) {
        guard notificationsAvailable else {
            reply(["supported": false, "permission": "unsupported", "canOpenSettings": false, "sound": false])
            return
        }
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { _, _ in
            self.queryNotificationStatus(reply)
        }
    }
    private func deliverNotification(body: [String: Any], reply: @escaping (Any?, String?) -> Void) {
        guard let title = body["title"] as? String, !title.isEmpty, title.count <= 200 else {
            reply(nil, "通知标题无效"); return
        }
        let message = body["body"] as? String ?? ""
        guard message.count <= 500 else { reply(nil, "通知内容过长"); return }
        let rawID = body["id"] as? String ?? ""
        let identifier = (!rawID.isEmpty && rawID.count <= 128) ? rawID : UUID().uuidString
        let terminalID = body["terminal_id"] as? String ?? ""
        if !terminalID.isEmpty && terminalID.range(of: "^[a-f0-9]{16}$", options: .regularExpression) == nil {
            reply(nil, "通知目标终端无效"); return
        }
        let connectionID = body["connection_id"] as? String ?? ""
        guard connectionID.count <= 128 else { reply(nil, "通知连接标识无效"); return }
        let playSound = (body["sound"] as? Bool) ?? true
        guard notificationsAvailable else {
            reply(["delivered": false, "permission": "unsupported"], nil); return
        }
        let center = UNUserNotificationCenter.current()
        let post: (String) -> Void = { permission in
            let content = UNMutableNotificationContent()
            content.title = title
            content.body = message
            content.sound = playSound ? .default : nil
            content.userInfo = ["terminal_id": terminalID, "connection_id": connectionID]
            let request = UNNotificationRequest(identifier: identifier, content: content, trigger: nil)
            center.add(request) { error in
                DispatchQueue.main.async {
                    reply(["delivered": error == nil, "permission": permission], nil)
                }
            }
        }
        // A turn event never prompts. Without an earlier grant from the
        // settings page the notification is dropped quietly.
        center.getNotificationSettings { settings in
            let status = settings.authorizationStatus
            if status == .authorized || status == .provisional {
                post(self.notificationPermissionName(status))
            } else {
                DispatchQueue.main.async {
                    reply(["delivered": false, "permission": self.notificationPermissionName(status)], nil)
                }
            }
        }
    }
    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification, withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void) {
        completionHandler(notification.request.content.sound != nil ? [.banner, .list, .sound] : [.banner, .list])
    }
    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse, withCompletionHandler completionHandler: @escaping () -> Void) {
        let info = response.notification.request.content.userInfo
        let terminalID = info["terminal_id"] as? String ?? ""
        let connectionID = info["connection_id"] as? String ?? ""
        DispatchQueue.main.async {
            self.showWindow()
            self.publishWindowFocus(true)
            if !terminalID.isEmpty,
               let data = try? JSONSerialization.data(withJSONObject: ["terminal_id": terminalID, "connection_id": connectionID]),
               let json = String(data: data, encoding: .utf8) {
                self.webView?.evaluateJavaScript("window.dispatchEvent(new CustomEvent('cage-notification-click',{detail:\(json)}));", completionHandler: nil)
            }
        }
        completionHandler()
    }
    private func publishWindowFocus(_ forceFocused: Bool? = nil) {
        guard window != nil, webView != nil else { return }
        let focused = forceFocused ?? (NSApp.isActive && window.isKeyWindow && window.isVisible && !window.isMiniaturized)
        webView.evaluateJavaScript("window.cageWindowFocused = \(focused ? "true" : "false"); window.dispatchEvent(new Event('cage-window-focus'));", completionHandler: nil)
    }
    private func publishWindowVisibility(forceHidden: Bool = false) {
        guard window != nil, webView != nil else { return }
        let visible = !forceHidden && window.isVisible && !window.isMiniaturized && window.occlusionState.contains(.visible)
        webView.evaluateJavaScript("window.cageWindowVisible = \(visible ? "true" : "false"); window.dispatchEvent(new Event('cage-window-visibility'));", completionHandler: nil)
        publishWindowFocus(forceHidden ? false : nil)
        // Minimized, the window is in the Dock.
        tray?.windowShown = !forceHidden && (window.isVisible || window.isMiniaturized)
        leaveQuestions()
    }
    // Whether the user is in this window, or in a dialog or panel of it.
    private var inFront: Bool { NSApp.isActive && window.isVisible && !window.isMiniaturized && window.isOnActiveSpace }
    // Posted: whether the window is still in use is known only after the event.
    private func leaveQuestions() {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.tray?.left(inFront: self.inFront)
        }
    }
    // The refresh rate of the screen holding most of the window, when it
    // changed: another screen, another mode of this one, or a wake.
    private func publishRefresh(force: Bool = false) {
        guard window != nil, webView != nil else { return }
        // A window that is closed or minimized is on no screen: the rate stays.
        let rate = window.screen.map { CageHostRefresh.usable($0.maximumFramesPerSecond) } ?? publishedRefresh
        guard force || rate != publishedRefresh else { return }
        publishedRefresh = rate
        webView.evaluateJavaScript(CageHostRefresh.script(rate), completionHandler: nil)
    }
    func windowDidChangeScreen(_ notification: Notification) { publishRefresh() }
    func applicationDidChangeScreenParameters(_ notification: Notification) { publishRefresh() }
    func windowDidBecomeKey(_ notification: Notification) { publishWindowFocus(true) }
    func windowDidResignKey(_ notification: Notification) { publishWindowFocus(false); leaveQuestions() }
    func applicationDidBecomeActive(_ notification: Notification) { publishWindowFocus() }
    func applicationDidResignActive(_ notification: Notification) { publishWindowFocus(false); leaveQuestions() }
    func windowDidChangeOcclusionState(_ notification: Notification) { publishWindowVisibility() }
    func windowDidMiniaturize(_ notification: Notification) { publishWindowVisibility() }
    func windowDidDeminiaturize(_ notification: Notification) { publishWindowVisibility() }
    func windowWillClose(_ notification: Notification) { publishWindowVisibility(forceHidden: true) }
    func applicationDidHide(_ notification: Notification) { publishWindowVisibility(forceHidden: true) }
    func applicationDidUnhide(_ notification: Notification) { publishWindowVisibility() }
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool { window.makeKeyAndOrderFront(nil); publishWindowVisibility(); return true }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }
    func applicationWillTerminate(_ notification: Notification) { appUpdater?.cancelForTermination() }
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        let event = NSAppleEventManager.shared().currentAppleEvent, endsSession = CageBackend.endsSession(event)
        // No wish to stop anything, so nothing is asked; an environment goes on.
        if CageBackend.reopens(CageBackend.quitSender(event)) { allowQuit = true; CageGuideReturn.keep(guidedPlugin) }
        // The first start of a new version: quitting before it is confirmed would
        // bring the previous one back. A start that failed, or the end of the
        // session, does not wait.
        if !allowQuit, !endsSession, retry.isHidden, appUpdater?.confirmationSettling == true {
            showWindow()
            guard !quitAwaitsConfirmation else { return .terminateCancel }
            quitAwaitsConfirmation = true
            appUpdater.whenConfirmationSettles(failed: { [weak self] in self?.retry.isHidden == false }) { [weak self] in
                self?.quitAwaitsConfirmation = false
                self?.requestQuit()
            }
            return .terminateCancel
        }
        if allowQuit || webView == nil || webView.isHidden || starting || appUpdater?.awaitingInitialWorkbench == true {
            if appUpdater?.prepareForTermination({ NSApp.reply(toApplicationShouldTerminate: true) }) == true { return .terminateLater }
            return .terminateNow
        }
        // Logging out would stop at the question, although nothing runs that it
        // could be about. With an environment it stops there on purpose.
        if tray.environment == .stopped, endsSession {
            allowQuit = true
            return applicationShouldTerminate(sender)
        }
        // The question is in the window, also when another App is in front.
        showWindow()
        cancelSheets()
        if pendingQuitCompletion != nil { return .terminateCancel }
        var settled = false
        var deadline: DispatchWorkItem?
        let finish: (Bool) -> Void = { shouldTerminate in
            guard !settled else { return }
            settled = true
            deadline?.cancel()
            deadline = nil
            self.pendingQuitCompletion = nil
            if shouldTerminate {
                if self.appUpdater?.prepareForTermination({ NSApp.reply(toApplicationShouldTerminate: true) }) == true { return }
                NSApp.reply(toApplicationShouldTerminate: true)
            } else {
                NSApp.reply(toApplicationShouldTerminate: false)
            }
        }
        pendingQuitCompletion = finish
        let timer = DispatchWorkItem {
            guard !settled else { return }
            CageDiagnostics.record("Workbench did not respond to quit request within 1.5s; terminating desktop window")
            finish(true)
        }
        deadline = timer
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.5, execute: timer)
        webView.evaluateJavaScript("typeof window.cageNativeAction === 'function' ? (window.cageNativeAction('quit'), true) : false") { result, error in
            if self.allowQuit {
                finish(true)
            } else if error == nil, (result as? Bool) == true {
                finish(false)
            } else {
                CageDiagnostics.record("Workbench quit handoff failed (\(error?.localizedDescription ?? "handler unavailable")); terminating desktop window")
                finish(true)
            }
        }
        return .terminateLater
    }
}
