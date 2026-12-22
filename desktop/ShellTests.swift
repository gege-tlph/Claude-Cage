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
        print("PASS: a quit at logout, restart and shutdown")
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
