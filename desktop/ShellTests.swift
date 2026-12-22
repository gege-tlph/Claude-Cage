import Foundation

@main
enum ShellTests {
    static func expect(_ condition: Bool, _ message: String) throws {
        if !condition { throw CageUpdateError("TEST FAILED: " + message) }
    }

    static func main() throws {
        try workbenchStart()
    }

    static func workbenchStart() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent("cage-shell-test-" + UUID().uuidString)
        try CageUpdateFiles.privateDirectory(root)
        defer { try? FileManager.default.removeItem(at: root) }

        // A stand-in for the backend: the process and its output are real.
        func backend(_ name: String, _ script: String) throws -> URL {
            let url = root.appendingPathComponent(name)
            try Data("#!/bin/sh\necho 'private stderr' >&2\n\(script)\n".utf8).write(to: url)
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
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

        guard case .success(let ready) = CageBackend.desktop(try backend("ready", "[ \"$1 $2 $3\" = 'desktop --json --existing' ] && [ -n \"$CAGE_DESKTOP_OWNER_PID\" ] && echo '{\"status\":\"ready\",\"url\":\"http://localhost:6060/#test\"}'"), options: ["--existing"]) else {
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
            ("stubborn", "echo $$ > '\(root.path)/stubborn.pid'; trap '' TERM; while :; do sleep 0.2; done"),
            ("held", "echo $$ > '\(root.path)/held.pid'; sleep 4 & exit 0"),
        ] {
            let started = Date()
            try expect(failure(try backend(name, script), deadline: 1) == .timedOut, "\(name): the deadline applies")
            try expect(Date().timeIntervalSince(started) < 3, "\(name): the wait ends at the deadline")
            let pid = pid_t((try? String(contentsOf: root.appendingPathComponent(name + ".pid"), encoding: .utf8))?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "") ?? 0
            try expect(pid > 0, "\(name): the stand-in ran")
            let gone = Date().addingTimeInterval(5)
            while kill(pid, 0) == 0 && Date() < gone { Thread.sleep(forTimeInterval: 0.05) }
            try expect(kill(pid, 0) != 0, "\(name): nothing of the backend's start stays behind")
        }
        try expect(CageBackend.startDeadline == 180 && CageBackend.stopDeadline == 300, "the deadlines are those of the Windows app")
        print("PASS: workbench start: exits, signals, unusable output, launch failures, the backend's own message, valid entries and the deadline")
    }
}
