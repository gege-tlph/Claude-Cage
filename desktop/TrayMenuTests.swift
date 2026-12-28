import Cocoa

// The menu bar icon and its menu: the rows of each state, what they do, and
// the icon's shapes.
@main
enum TrayMenuTests {
    private struct Failure: Error { let message: String }
    private static var assertions = 0
    private static var calls: [String] = []

    private static func check<T: Equatable>(_ value: T, _ expected: T, _ message: String) throws {
        assertions += 1
        if value != expected { throw Failure(message: "TEST FAILED: \(message)\n  got      \(value)\n  expected \(expected)") }
    }

    static func main() {
        NSApplication.shared.setActivationPolicy(.prohibited)
        do {
            try rows()
            try commands()
            try words()
            try icons()
            print("PASS: Mac menu bar icon and menu, \(assertions) assertions")
        } catch {
            FileHandle.standardError.write(Data("\((error as? Failure)?.message ?? "\(error)")\n".utf8))
            exit(1)
        }
    }

    private static func newTray() -> CageTray {
        CageTray(version: "0.3.4", actions: CageTray.Actions(
            open: { calls.append("open") }, workbench: { calls.append($0) },
            checkForUpdates: { calls.append("check") }, openReleases: { calls.append("releases") },
            completeUpdate: { calls.append("complete") }, reload: { calls.append("reload") }, quit: { calls.append("quit") }))
    }
    private static func shown(_ environment: String, _ status: String, network: String = "", workbench: Bool = true) -> CageTray {
        let tray = newTray()
        tray.showConnecting()
        tray.pageSays(["environment": environment, "status": status, "network": network, "workbench": workbench])
        tray.showPage()
        return tray
    }
    // The rows as they are when the menu opens: a line is "-", a disabled row
    // is in brackets, a hidden one is left out.
    private static func open(_ tray: CageTray) -> [String] {
        tray.menuNeedsUpdate(tray.menu)
        return tray.menu.items.filter { !$0.isHidden }.map { $0.isSeparatorItem ? "-" : $0.isEnabled ? $0.title : "(\($0.title))" }
    }
    private static func choose(_ title: String, in tray: CageTray) throws -> [String] {
        calls = []
        let index = tray.menu.indexOfItem(withTitle: title)
        try check(index >= 0, true, "no row " + title)
        tray.menu.performActionForItem(at: index)
        return calls
    }

    private static func rows() throws {
        let usual = ["关于", "重新加载界面", "-", "退出 Cage lite…"]
        try check(open(shown("running", "运行中", network: "外网已放行")),
                  ["(Cage lite 0.3.4 · 运行中 · 外网已放行)", "-", "打开 Cage lite", "停止环境", "-", "检查更新"] + usual, "running")
        for (environment, status, row) in [("stopped", "已停止", "启动环境"), ("starting", "启动中", "(正在启动环境…)"),
                                           ("stopping", "停止中", "(正在停止环境…)"), ("busy", "应用中", "(正在处理…)")] {
            try check(open(shown(environment, status)),
                      ["(Cage lite 0.3.4 · \(status))", "-", "打开 Cage lite", row, "-", "检查更新"] + usual, environment)
        }
        try check(open(shown("error", "连接中断")),
                  ["(Cage lite 0.3.4 · 连接中断)", "-", "打开 Cage lite", "-", "检查更新"] + usual, "a lost connection")

        // Without the workbench: nothing to start or stop, and no 关于.
        let without = ["(关于)", "重新加载界面", "-", "退出 Cage lite…"]
        try check(open(shown("unknown", "已锁定", workbench: false)),
                  ["(Cage lite 0.3.4 · 已锁定)", "-", "打开 Cage lite", "-", "检查更新"] + without, "locked")
        try check(open(shown("unknown", "", workbench: false)),
                  ["(Cage lite 0.3.4)", "-", "打开 Cage lite", "-", "检查更新"] + without, "a page with nothing to say")
        let updating = shown("running", "运行中")
        updating.updateChanged(["phase": "available", "latestVersion": "0.3.5"])
        updating.showChoice()
        updating.controllerNeedsUpdate = true
        try check(open(updating),
                  ["(Cage lite 0.3.4 · 未连接)", "-", "打开 Cage lite", "-", "有新版本 0.3.5", "完成待安装更新…"] + without, "a pending update")
    }

    private static func commands() throws {
        let running = shown("running", "运行中")
        _ = open(running)
        for (row, expected) in [("打开 Cage lite", ["open"]), ("停止环境", ["stopEnvironment"]), ("检查更新", ["about", "check"]),
                                ("关于", ["about"]), ("重新加载界面", ["reload"]), ("退出 Cage lite…", ["quit"])] {
            try check(choose(row, in: running), expected, row)
        }
        let stopped = shown("stopped", "已停止")
        stopped.updateChanged(["phase": "manual", "latestVersion": "0.3.5"])
        stopped.controllerNeedsUpdate = true
        _ = open(stopped)
        for (row, expected) in [("启动环境", ["startEnvironment"]), ("有新版本 0.3.5", ["about"]), ("完成待安装更新…", ["complete"])] {
            try check(choose(row, in: stopped), expected, row)
        }
        let locked = shown("unknown", "已锁定", workbench: false)
        _ = open(locked)
        try check(choose("检查更新", in: locked), ["releases"], "检查更新 without the workbench")

        // The state changes while the menu is open: a row that no longer holds
        // brings the window forward and does nothing else.
        running.pageSays(["environment": "stopped", "status": "已停止", "workbench": true])
        try check(choose("停止环境", in: running), ["open"], "停止环境 once the environment stopped")
        running.showError()
        for row in ["停止环境", "检查更新", "关于"] { try check(choose(row, in: running), ["open"], row + " on the error screen") }
        locked.pageSays(["environment": "running", "status": "运行中", "workbench": true])
        try check(choose("检查更新", in: locked), ["releases"], "检查更新 once the workbench came up")
    }

    // The icon names its state to the pointer and to VoiceOver.
    private static func words() throws {
        let tray = newTray()
        let button = tray.statusItem.button
        func says(_ expected: String) throws {
            try check(button?.toolTip, expected, "tooltip")
            try check(button?.accessibilityLabel(), expected, "accessibility label")
        }
        try says("Cage lite · 未连接")
        tray.pageSays(["environment": "running", "status": "运行中", "network": "外网已放行", "workbench": true])
        tray.showPage()
        try says("Cage lite · 运行中 · 外网已放行")
        tray.updateChanged(["phase": "available", "latestVersion": "0.3.5"])
        try says("Cage lite · 运行中 · 外网已放行 · 有新版本 0.3.5")
        // One with nothing to install here is named in the menu alone.
        tray.updateChanged(["phase": "manual", "latestVersion": "0.3.5"])
        try says("Cage lite · 运行中 · 外网已放行")
        tray.updateChanged(["phase": "available", "latestVersion": "0.3.5"])
        tray.pageSays(["environment": "busy", "status": "应用中", "workbench": true])
        try says("Cage lite · 应用中")
        tray.updateChanged(["phase": "current"])
        tray.pageSays([:])
        try says("Cage lite")
    }

    // Shapes alone tell the states apart, and the crab has no soft edges.
    private static func icons() throws {
        for scale in [1, 2] {
            var shapes: [(TrayIcon, [UInt8])] = []
            for icon in TrayIcon.allCases {
                let image = CageTrayIcon.image(icon)
                try check(image.isTemplate, true, "\(icon) follows the menu bar's colours")
                let alpha = coverage(image, scale)
                if icon == .running || icon == .stopped {
                    try check(alpha.contains { $0 != 0 && $0 != 255 }, false, "\(icon) has soft edges at \(scale)x")
                }
                for (other, shape) in shapes {
                    let differing = zip(alpha, shape).filter { abs(Int($0) - Int($1)) > 127 }.count
                    try check(differing >= 20 * scale * scale, true, "\(icon) looks like \(other) at \(scale)x (\(differing) pixels differ)")
                }
                shapes.append((icon, alpha))
            }
        }
    }
    private static func coverage(_ image: NSImage, _ scale: Int) -> [UInt8] {
        let width = Int(image.size.width) * scale, height = Int(image.size.height) * scale
        let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: width, pixelsHigh: height, bitsPerSample: 8, samplesPerPixel: 4,
                                      hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
        bitmap.size = image.size
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: bitmap)
        image.draw(in: NSRect(origin: .zero, size: image.size))
        NSGraphicsContext.restoreGraphicsState()
        return (0..<width * height).map { UInt8((bitmap.colorAt(x: $0 % width, y: $0 / width)!.alphaComponent * 255).rounded()) }
    }
}
