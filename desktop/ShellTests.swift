import Cocoa

@main
enum ShellTests {
    static func expect(_ condition: Bool, _ message: String) throws {
        if !condition { throw CageUpdateError("TEST FAILED: " + message) }
    }

    static func main() throws {
        try workbenchStart()
        try startupSplash()
        try hostRefresh()
        try sessionEnd()
        try permissionGuide()
    }

    // The guide for the permissions of macOS that host plugins need.
    static func permissionGuide() throws {
        try expect(CagePermission.parse(["screen", "files", "input"]) == [.input, .screen] && CagePermission.parse(nil).isEmpty && CagePermission.parse(["commands"]).isEmpty, "only known permissions, Accessibility first")
        try expect(CagePermission.input.pane.absoluteString.hasSuffix("?Privacy_Accessibility") && CagePermission.screen.pane.absoluteString.hasSuffix("?Privacy_ScreenCapture"), "the panes of System Settings")
        try expect(CageGuideSteps([.input, .screen], allowed: [.input: true, .screen: true]) == nil && CageGuideSteps([], allowed: [:]) == nil, "nothing to ask, no guide")
        try expect(CageGuideSteps([.screen, .input], allowed: [.input: true])?.all == [.screen], "what is allowed already is left out")
        guard var steps = CageGuideSteps([.screen, .input], allowed: [:]) else { throw CageUpdateError("TEST FAILED: two steps") }
        try expect(steps.now == .input && !steps.isLast && !steps.heard([.input: false]) && !steps.heard([.screen: true]), "waits for the step shown")
        try expect(steps.heard([.input: true, .screen: false]) && steps.done && !steps.heard([.input: true, .screen: false]), "each step ends once")
        try expect(steps.next([.input: true, .screen: false]) && steps.now == .screen && steps.isLast && !steps.done, "then the screen")
        try expect(steps.heard([.input: true, .screen: true]) && !steps.next([.input: true, .screen: true]) && steps.now == .screen, "and the end")
        // Allowed out of turn: the guide does not open a pane with nothing to do.
        var both = CageGuideSteps([.input, .screen], allowed: [:])!
        try expect(both.heard([.input: true, .screen: true]) && !both.next([.input: true, .screen: true]), "both at once")

        let suite = "cage-shell-test-" + UUID().uuidString, defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let quit = Date(timeIntervalSince1970: 1_798_894_381)
        CageGuideReturn.keep(nil, in: defaults, at: quit)
        try expect(CageGuideReturn.take(from: defaults, at: quit) == nil, "a quit without a guide")
        CageGuideReturn.keep("desktop-control", in: defaults, at: quit)
        try expect(CageGuideReturn.take(from: defaults, at: quit.addingTimeInterval(3)) == "desktop-control" && CageGuideReturn.take(from: defaults, at: quit.addingTimeInterval(4)) == nil, "back to the plugin, once")
        for late in [601, -5] as [TimeInterval] { CageGuideReturn.keep("x", in: defaults, at: quit); try expect(CageGuideReturn.take(from: defaults, at: quit.addingTimeInterval(late)) == nil, "a start \(late) s later is another one") }

        // What is seen of System Settings, and what becomes of the card.
        let begun = Date(timeIntervalSinceReferenceDate: 0), window = NSRect(x: 0, y: 0, width: 700, height: 500)
        var watch = CageGuideWatch(begun)
        func look(_ at: TimeInterval, runs: Bool = true, window there: NSRect? = window, inUse: Bool = true) -> CageGuideWatch.Doing { watch.look(begun.addingTimeInterval(at), runs: runs, window: there, inUse: inUse) }
        try expect(look(1, runs: false) == .hide && look(29, runs: false) == .hide && look(31, runs: false) == .end, "System Settings that never opens")
        watch = CageGuideWatch(begun)
        try expect(look(3) == .show(window) && look(3.1, window: nil) == .wait && look(3.3) == .show(window), "a window missing for a moment")
        try expect(look(5, inUse: false) == .wait && look(5.3, inUse: false) == .wait && look(5.5, inUse: false) == .hide && look(900, inUse: false) == .hide && look(901) == .show(window), "another App in front, for however long")
        try expect(look(1000, runs: false) == .hide && look(1059, runs: false) == .hide && look(1059.5) == .comeBack && look(1060) == .show(window), "closed and opened again")
        try expect(look(1100, runs: false) == .hide && look(1161, runs: false) == .end, "closed for good")
        watch = CageGuideWatch(begun); _ = look(1); _ = look(2, runs: false); watch.opens(begun.addingTimeInterval(50))
        try expect(look(70, runs: false) == .hide && look(129, runs: false) == .hide, "asked for again while it is closed")

        let big = (number: 1, frame: NSRect(x: 0, y: 0, width: 723, height: 592)), question = (number: 2, frame: NSRect(x: 0, y: 0, width: 900, height: 700)), small = (number: 3, frame: NSRect(x: 0, y: 0, width: 260, height: 180))
        func pick(_ windows: [(number: Int, frame: NSRect)], known: Int?, there: Bool = false) -> Int? { CageGuidePlace.pick(windows, known: known) { _ in there }?.number }
        try expect(pick([question, big], known: 1) == 1 && pick([small, big], known: nil) == 1 && pick([small], known: nil) == nil, "which window the card stands on")
        try expect(pick([question], known: 1, there: true) == nil && pick([question], known: 1) == 2, "its window is in the Dock, or gone")
        var spot = NSPoint(x: 900, y: 90), steps60 = 0
        let goal = NSPoint(x: 201, y: 333)
        while spot != goal && steps60 < 60 { let next = CageGuidePlace.step(from: spot, to: goal); try expect(next != spot, "the card stops at \(spot), short of \(goal)"); spot = next; steps60 += 1 }
        try expect(spot == goal && (5...20).contains(steps60), "the card takes \(steps60) steps")

        let process = CagePermissionGuide.settingsProcess
        try expect(process(7, nil, { _ in false }) == 7 && process(8, 7, { _ in true }) == 8, "System Settings as macOS lists it")
        try expect(process(nil, 7, { $0 == 7 }) == 7, "a list without it although it runs")
        try expect(process(nil, 7, { _ in false }) == nil && process(nil, nil, { _ in true }) == nil, "System Settings has ended")

        let screen = NSRect(x: 0, y: 80, width: 1440, height: 790), size = CageGuidePlace.size
        try expect(CageGuidePlace.origin(settings: NSRect(x: 300, y: 300, width: 715, height: 500), screen: screen) == NSPoint(x: 539, y: 185), "on the lower edge, by the right side")
        for settings in [NSRect(x: 300, y: 80, width: 715, height: 790), NSRect(x: -500, y: 300, width: 715, height: 500), NSRect(x: 1200, y: -300, width: 715, height: 500)] {
            try expect(screen.contains(NSRect(origin: CageGuidePlace.origin(settings: settings, screen: screen), size: size)), "wholly on the screen beside \(settings)")
        }
        try expect(CageGuidePlace.flipped(CGRect(x: 10, y: 30, width: 700, height: 500), firstScreenHeight: 900) == NSRect(x: 10, y: 370, width: 700, height: 500), "measured from the bottom")
        print("PASS: permission guide steps and place")
    }

    static func sessionEnd() throws {
        func quit(_ reason: AEEventID?, attribute: Bool = true, id: AEEventID = AEEventID(kAEQuitApplication)) -> NSAppleEventDescriptor {
            let event = NSAppleEventDescriptor(eventClass: AEEventClass(kCoreEventClass), eventID: id, targetDescriptor: nil, returnID: AEReturnID(kAutoGenerateReturnID), transactionID: AETransactionID(kAnyTransactionID))
            guard let reason else { return event }
            let value = NSAppleEventDescriptor(typeCode: reason)
            if attribute { event.setAttribute(value, forKeyword: AEKeyword(kAEQuitReason)) } else { event.setParam(value, forKeyword: AEKeyword(kAEQuitReason)) }
            return event
        }
        for reason in [kAEReallyLogOut, kAELogOut, kAERestart, kAEShutDown].map({ AEEventID($0) }) {
            try expect(CageBackend.endsSession(quit(reason)) && CageBackend.endsSession(quit(reason, attribute: false)), "a quit with the reason \(reason)")
        }
        for other in [nil, quit(nil), quit(AEEventID(kAEQuitAll)), quit(AEEventID(kAEShutDown), id: AEEventID(kAEOpenApplication))] {
            try expect(!CageBackend.endsSession(other), "\(String(describing: other)) ends the session")
        }
        try expect(CageBackend.quitSender(quit(nil)) == nil && CageBackend.quitSender(nil) == nil, "a quit that nobody sent")
        try expect(CageBackend.reopens("com.apple.settings.PrivacySecurity.extension") && !CageBackend.reopens("com.apple.dock") && !CageBackend.reopens("com.apple.loginwindow") && !CageBackend.reopens(nil), "only System Settings reopens the App")
        print("PASS: a quit at logout, restart and shutdown, and for a permission")
    }

    // As HostRefresh.cs: the page gets a whole rate, or null for none.
    static func hostRefresh() throws {
        for (hz, usable) in [(0, nil), (1, nil), (24, 24), (60, 60), (120, 120), (1000, 1000), (1001, nil)] as [(Int, Int?)] {
            try expect(CageHostRefresh.usable(hz) == usable, "\(hz) Hz")
        }
        try expect(CageHostRefresh.script(120) == "window.cageHostRefresh = 120; window.dispatchEvent(new Event('cage-host-refresh'));", CageHostRefresh.script(120))
        try expect(CageHostRefresh.script(nil).hasPrefix("window.cageHostRefresh = null; "), CageHostRefresh.script(nil))
        print("PASS: screen refresh rate for the page")
    }

    static func startupSplash() throws {
        let light = NSColor(srgbRed: 251 / 255, green: 250 / 255, blue: 247 / 255, alpha: 1), dark = NSColor(srgbRed: 30 / 255, green: 30 / 255, blue: 32 / 255, alpha: 1)
        try expect(CageStartupSplash.hex(light) == "#fbfaf7" && CageStartupSplash.hex(dark) == "#1e1e20", "the window's color is given in hex")
        try expect(!CageStartupSplash.isDark(light) && CageStartupSplash.isDark(dark), "light and dark are told apart")
        try expect(!CageStartupSplash.isDark(NSColor(srgbRed: 1, green: 0.2, blue: 0, alpha: 1)), "lightness as on Windows, not brightness")
        for (color, bars) in [(light, "#282828"), (dark, "#ece7df")] {
            let page = CageStartupSplash.html(color)
            try expect(page.contains("background: \(CageStartupSplash.hex(color));") && page.contains(".bar { fill: \(bars);") && !page.contains("{{"), "the page takes the window's colors")
        }
        let script = CageStartupSplash.handoffScript(dark, shown: Date(timeIntervalSince1970: 1_766_390_400.25))
        try expect(script == "window.cageStartupSplash = Object.freeze({background:\"#1e1e20\",dark:true,shown:1766390400250});", script)
        print("PASS: startup splash colors and hand-over")
    }

    static func workbenchStart() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent("cage-shell-test-" + UUID().uuidString)
        try CageUpdateFiles.privateDirectory(root)
        defer { try? FileManager.default.removeItem(at: root) }

        // A stand-in for the backend: the process and its output are real. It
        // runs once before it is used: macOS checks a new program the first
        // time, which can take longer than a deadline here.
        func backend(_ name: String, _ script: String) throws -> URL {
            let url = root.appendingPathComponent(name)
            try Data("#!/bin/sh\n[ \"$1\" = check ] && exit 0\necho 'private stderr' >&2\n\(script)\n".utf8).write(to: url)
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
            try Process.run(url, arguments: ["check"]).waitUntilExit()
            return url
        }
        func failure(_ executable: URL?, deadline: TimeInterval? = 20) -> CageBackend.Failure? {
            if case .failure(let failure) = CageBackend.desktop(executable, deadline: deadline) { return failure }
            return nil
        }

        for (name, script, expected) in [
            ("failed", "echo 'private stdout'; exit 23", "exit=23"),
            ("empty-failed", "exit 17", "exit=17"),
            ("spoof", "echo '{\"message\":\"private stdout\"}'; exit 11", "exit=11"),
            ("killed", "kill -9 $$", "signal=9"),
            ("invalid", "echo 'private stdout'", "stdout=invalid-json"),
            ("list", "echo '[]'", "stdout=invalid-json"),
            ("error-without-words", "echo '{\"status\":\"error\"}'", "stdout=invalid-json"),
            ("blank", "exit 0", "stdout=empty"),
            ("no-address", "echo '{\"status\":\"ready\"}'", "stdout=invalid-entry"),
            ("foreign-address", "echo '{\"status\":\"ready\",\"url\":\"http://example.com:80/#t\"}'", "stdout=invalid-entry"),
            ("other-scheme", "echo '{\"status\":\"ready\",\"url\":\"https://localhost:6060/#t\"}'", "stdout=invalid-entry"),
            ("no-port", "echo '{\"status\":\"ready\",\"url\":\"http://localhost/#t\"}'", "stdout=invalid-entry"),
            ("no-token", "echo '{\"status\":\"ready\",\"url\":\"http://localhost:6060/\"}'", "stdout=invalid-entry"),
            ("too-long", "echo '{\"status\":\"ready\",\"url\":\"http://localhost:6060/#t\",\"pad\":\"'\"$(head -c 70000 /dev/zero | tr '\\0' x)\"'\"}'", "stdout=invalid-json"),
        ] {
            let got = failure(try backend(name, script))
            try expect(got == .code(expected), "\(name): \(String(describing: got)), want \(expected)")
        }
        try expect(failure(nil) == .code("launch=missing"), "a missing component is named")
        guard case .code(let launch)? = failure(root.appendingPathComponent("absent")), launch.hasPrefix("launch="), Int(launch.dropFirst(7)) != nil else {
            throw CageUpdateError("TEST FAILED: a backend that cannot start gives its error number")
        }
        let structured = failure(try backend("structured", "echo '{\"status\":\"error\",\"message\":\"Keep this message\"}'; exit 7"))
        try expect(structured == .reported("Keep this message"), "the backend's own words are kept: \(String(describing: structured))")

        // The backend belongs to this process and uses the pinned profile.
        setenv("CLAUDE_CAGE_CONFIG", "/test/config.json", 1)
        defer { unsetenv("CLAUDE_CAGE_CONFIG") }
        guard case .success(let ready) = CageBackend.desktop(try backend("ready", "[ \"$1 $2 $3\" = 'desktop --json --existing' ] && [ \"$CAGE_DESKTOP_OWNER_PID $CLAUDE_CAGE_CONFIG\" = \"$PPID /test/config.json\" ] && echo '{\"status\":\"ready\",\"url\":\"http://localhost:6060/#test\"}'"), options: ["--existing"]) else {
            throw CageUpdateError("TEST FAILED: a valid entry is accepted")
        }
        try expect(ready.status == "ready" && ready.url?.absoluteString == "http://localhost:6060/#test", "entry: \(ready)")
        guard case .success(let pending) = CageBackend.desktop(try backend("pending", "echo '{\"status\":\"upgrade_pending\",\"message\":\"Save first\"}'")) else {
            throw CageUpdateError("TEST FAILED: a pending update is accepted")
        }
        try expect(pending.url == nil && pending.message == "Save first", "pending update: \(pending)")

        // A backend that never answers is stopped at the deadline, also one
        // that ignores the request, and one whose child keeps its output.
        for (name, script) in [
            ("silent", "echo $$ > '\(root.path)/silent.pid'; exec sleep 30"),
            ("stubborn", "echo $$ > '\(root.path)/stubborn.pid'; trap '' TERM; exec sleep 30"),
            ("held", "echo $$ > '\(root.path)/held.pid'; sleep 4 & exit 0"),
        ] {
            let executable = try backend(name, script), started = Date()
            try expect(failure(executable, deadline: 1) == .timedOut, "\(name): the deadline applies")
            try expect(Date().timeIntervalSince(started) < 3, "\(name): the wait ends at the deadline")
            let pid = pid_t((try? String(contentsOf: root.appendingPathComponent(name + ".pid"), encoding: .utf8))?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "") ?? 0
            try expect(pid > 0, "\(name): the stand-in ran")
            let gone = Date().addingTimeInterval(5)
            while kill(pid, 0) == 0 && Date() < gone { Thread.sleep(forTimeInterval: 0.05) }
            try expect(kill(pid, 0) != 0, "\(name): nothing of the backend's start stays behind")
        }
        try expect(CageBackend.limit([]) == 180 && CageBackend.limit(["--existing"]) == 180 && CageBackend.limit(["--complete-update"]) == 300, "the deadlines are those of the Windows app")
        print("PASS: workbench start: exits, signals, unusable output, launch failures, the backend's own message, valid entries and the deadline")
    }
}
