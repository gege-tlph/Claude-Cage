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
            try questions()
            try dockMark()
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

    // As large as the icons beside it, sharp on both kinds of screens, and in
    // the ink of a light and of a dark menu bar.
    private static func icons() throws {
        for scale in [1, 2] {
            for (name, ink) in [(NSAppearance.Name.aqua, 0), (.darkAqua, 255)] {
                var colors: [[Int]] = []
                for icon in TrayIcon.allCases {
                    let image = CageTrayIcon.image(icon), what = "\(icon) at \(scale)x on \(name.rawValue)"
                    let bitmap = draw(image, scale, NSAppearance(named: name)!), side = 18 * scale
                    func pixel(_ x: Double, _ y: Double) -> [Int] {
                        let color = bitmap.colorAt(x: Int(x * Double(scale)), y: Int(y * Double(scale)))!
                        return [color.redComponent, color.greenComponent, color.blueComponent, color.alphaComponent].map { Int(($0 * 255).rounded()) }
                    }
                    try check([bitmap.pixelsWide, bitmap.pixelsHigh], [side, side], "the size of " + what)
                    let dot = CageTrayIcon.dots[icon]
                    try check(image.isTemplate, dot == nil, "the menu bar's ink for " + what)
                    // The square, the crab cut out of it, and an eye in the crab.
                    let plate = pixel(9, 3), crab = pixel(9, 8), eye = pixel(6.5, 7.5)
                    try check(crab[3], 0, "the crab of " + what)
                    try check(eye, plate, "the eye of " + what)
                    try check(plate[3] >= (icon == .stopped ? 90 : 200), true, "the square of " + what)
                    try check(icon != .stopped || plate[3] < 130, true, "stopped is not fainter: " + what)
                    // Inside the square's edge nothing is soft but the dot's gap.
                    let levels = Set((4 * scale..<14 * scale).flatMap { y in (4 * scale..<(dot == nil ? 14 : 10) * scale).map { x in Int((bitmap.colorAt(x: x, y: y)!.alphaComponent * 255).rounded()) } })
                    try check(levels.count, 2, "soft edges in " + what)
                    if let dot {
                        try check(plate[0...2].allSatisfy { abs($0 - ink) < 12 }, true, "the ink of " + what + ": \(plate)")
                        let expected = [dot.redComponent, dot.greenComponent, dot.blueComponent, 1].map { Int(($0 * 255).rounded()) }
                        try check(zip(pixel(15, 14.5), expected).allSatisfy { abs($0 - $1) < 3 }, true, "the dot of " + what + ": \(pixel(15, 14.5))")
                        try check(colors.allSatisfy { other in zip(other, expected).map { abs($0 - $1) }.reduce(0, +) > 50 }, true, "the dot of " + what + " looks like another")
                        colors.append(expected)
                    }
                    // Nothing is cut off at the edge.
                    let edges = (0..<side).flatMap { [bitmap.colorAt(x: $0, y: 0)!, bitmap.colorAt(x: $0, y: side - 1)!, bitmap.colorAt(x: 0, y: $0)!, bitmap.colorAt(x: side - 1, y: $0)!] }
                    try check(edges.allSatisfy { $0.alphaComponent < 0.85 }, true, what + " reaches the edge")
                }
            }
        }
    }

    // A question that waits: on the Dock icon, and here while the window is closed.
    private static func questions() throws {
        let tray = shown("running", "运行中", network: "外网已放行")
        var dock: [Bool] = []
        tray.markDock = { dock.append($0) }
        let usual = "Cage lite · 运行中 · 外网已放行"
        try check(tray.ask(["a"], inFront: true), false, "a question in the window in use")
        try check(dock, [], "the Dock icon was marked for a question in front")
        tray.left(inFront: false)
        try check(dock, [true], "the Dock icon after leaving the question")
        try check(tray.statusItem.button?.toolTip, usual, "the tooltip with the window open")
        tray.windowShown = false
        try check(tray.statusItem.button?.toolTip, "Cage lite · 等待授权", "the tooltip with the window closed")
        try check(open(tray).first, "(Cage lite 0.3.4 · 运行中 · 外网已放行)", "the menu's header with a question waiting")
        try check(tray.ask(["a", "b"], inFront: false), true, "a second question")
        tray.windowShown = true
        try check(tray.statusItem.button?.toolTip, usual, "the tooltip once the window is back")
        _ = tray.ask([], inFront: true)
        try check(dock, [true, false], "the Dock icon after the last answer")
        _ = tray.ask(["c"], inFront: false)
        tray.pageLeaves()
        try check(dock, [true, false, true, false], "the Dock icon after the page left")
    }

    // The dot is the one of Windows, whole, and apart from the icon.
    private static func dockMark() throws {
        let icon = NSImage(size: NSSize(width: 128, height: 128), flipped: false) { NSColor.black.setFill(); $0.fill(); return true }
        let view = CageDockMark(icon: icon)
        let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: 128, pixelsHigh: 128, bitsPerSample: 8, samplesPerPixel: 4,
                                      hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: bitmap)
        view.draw(view.bounds)
        NSGraphicsContext.restoreGraphicsState()
        func pixel(_ x: Int, _ y: Int) -> [Int] {
            let color = bitmap.colorAt(x: x, y: y)!
            return [color.redComponent, color.greenComponent, color.blueComponent, color.alphaComponent].map { Int(($0 * 255).rounded()) }
        }
        // From the top left: the dot's middle, the gap around it, the icon.
        try check(pixel(107, 20), [255, 149, 0, 255], "the dot")
        try check(pixel(107, 20 + 19)[3], 0, "the gap around the dot")
        try check(pixel(64, 64), [0, 0, 0, 255], "the icon under the mark")
        let edges = (0..<128).flatMap { [pixel($0, 0), pixel(127, $0)] }
        try check(edges.contains { $0[0] > 0 && $0[3] > 0 }, false, "the dot is cut off at the edge")
    }
    private static func draw(_ image: NSImage, _ scale: Int, _ appearance: NSAppearance) -> NSBitmapImageRep {
        let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(image.size.width) * scale, pixelsHigh: Int(image.size.height) * scale, bitsPerSample: 8, samplesPerPixel: 4,
                                      hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
        bitmap.size = image.size
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: bitmap)
        appearance.performAsCurrentDrawingAppearance { image.draw(in: NSRect(origin: .zero, size: image.size)) }
        NSGraphicsContext.restoreGraphicsState()
        return bitmap
    }
}
