import Cocoa

@main
enum UpdatesTests {
    static func expect(_ condition: @autoclosure () throws -> Bool, _ message: @autoclosure () -> String) throws {
        if try !condition() { throw CageUpdateError("TEST FAILED: " + message()) }
    }
    static func rejects(_ message: String, _ body: () throws -> Void) throws {
        var rejected = false
        do { try body() } catch { rejected = true }
        try expect(rejected, message)
    }
    static func main() throws {
        try expect(CageUpdateVersion.isNewer("0.2.0-alpha.10", than: "0.2.0-alpha.9"), "numeric prerelease ordering")
        try expect(CageUpdateVersion.isNewer("0.2.0", than: "0.2.0-alpha.10"), "stable promotion")
        for invalid in ["0.2.0-alpha.01", "../0.3.0", "1.0", "1.0.0/../../"] {
            try expect(!CageUpdateVersion.isNewer(invalid, than: "0.1.0"), "invalid version rejected")
        }
        try expect(!CageUpdateVersion.isNewer("0.2.0", than: "0.2.0"), "same version rejected")
        try expect(!CageUpdateVersion.isNewer("0.1.0", than: "0.2.0"), "downgrade rejected")

        let root = FileManager.default.temporaryDirectory.appendingPathComponent("cage-updates-test-" + UUID().uuidString)
        try CageUpdateFiles.privateDirectory(root)
        defer { try? FileManager.default.removeItem(at: root) }
        do {
            let saved = ProcessInfo.processInfo.environment["CLAUDE_CAGE_CONFIG"]
            let directory = FileManager.default.currentDirectoryPath
            defer {
                _ = FileManager.default.changeCurrentDirectoryPath(directory)
                if let saved { setenv("CLAUDE_CAGE_CONFIG", saved, 1) } else { unsetenv("CLAUDE_CAGE_CONFIG") }
            }
            setenv("CLAUDE_CAGE_CONFIG", "", 1)
            try expect(CageProfile.configURL() == FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".claude-cage/config.json"), "empty profile agrees with backend default")
            try expect(FileManager.default.changeCurrentDirectoryPath(root.path), "enter isolated launch directory")
            let launchDirectory = FileManager.default.currentDirectoryPath
            setenv("CLAUDE_CAGE_CONFIG", "selected profile/config.json", 1)
            CageProfile.pinEnvironment()
            let pinned = CageProfile.configURL()
            try expect(pinned.path == launchDirectory + "/selected profile/config.json", "relative profile pinned at launch")
            try expect(FileManager.default.changeCurrentDirectoryPath(directory), "simulate helper working directory")
            try expect(CageProfile.configURL() == pinned, "helper keeps original profile after cwd changes")
            let inherited = try CageUpdateFiles.run("/bin/sh", ["-c", "printf '%s' \"$CLAUDE_CAGE_CONFIG\""])
            try expect(String(data: inherited, encoding: .utf8) == pinned.path, "actual child process inherits absolute profile")
        }
        let personalFiles = [
            "account.json", "favorites.json", "projects.json", "appearance.json", "workbench.json",
            "state/lima/persistent/disk", "webview/data/Local Storage/leveldb/000001.log",
            "workspace/project.txt"
        ]
        let profile = root.appendingPathComponent("profile")
        var personalData: [String: Data] = [:]
        for name in personalFiles {
            let file = profile.appendingPathComponent(name)
            try CageUpdateFiles.privateDirectory(file.deletingLastPathComponent())
            let bytes = Data("Keep \(name): 历史、收藏和登录状态\n\0".utf8)
            try CageUpdateFiles.write(bytes, to: file)
            personalData[name] = bytes
        }
        func verifyPersonalData() throws {
            for (name, expected) in personalData {
                let actual = try Data(contentsOf: profile.appendingPathComponent(name))
                try expect(actual == expected, "application replacement or rollback changed personal data: \(name)")
            }
        }
        // A Mac without Apple's developer tools updates too: this names a folder without them.
        try withEnvironment(["DEVELOPER_DIR": root.path]) {
            try CageUpdateFiles.verifyArchitecture(URL(fileURLWithPath: CommandLine.arguments[0]))
        }
        let hashFile = root.appendingPathComponent("content")
        try CageUpdateFiles.write(Data("abc".utf8), to: hashFile)
        try rejects("non-Mach-O executable refused") { try CageUpdateFiles.verifyArchitecture(hashFile) }
        // The header of a program for the other processor.
        #if arch(x86_64)
        let other: [UInt32] = [0xfeedfacf, 0x0100000c, 0, 2, 0, 0, 0, 0]
        #else
        let other: [UInt32] = [0xfeedfacf, 0x01000007, 3, 2, 0, 0, 0, 0]
        #endif
        let foreign = root.appendingPathComponent("foreign")
        try other.withUnsafeBytes { try Data($0).write(to: foreign) }
        try rejects("a program for the other processor refused") { try CageUpdateFiles.verifyArchitecture(foreign) }

        // Why the backend stays, from its answer.
        let before = "请保存文件后确认停止环境并安装更新。终端任务会结束，项目和登录状态会保留。", stopFirst = "在工作台停止环境后重试更新"
        for (answer, reason, next) in [(before, "环境仍在运行", stopFirst), ("", "环境仍在运行", stopFirst), (before + "当前原因：环境仍在运行。", "环境仍在运行", stopFirst),
                                       (before + "当前原因：无法确认环境是否已停止。", "无法确认环境是否已停止", stopFirst),
                                       (before + "当前原因：代理尚未停止，未继续后台更新。", "代理尚未停止，未继续后台更新", "稍后重试更新")] {
            let refusal = CageUpdateFiles.refusal(answer)
            try expect(refusal.message == reason && refusal.next == next, "\(answer) reads as \(refusal)")
        }
        let hash = try CageUpdateFiles.digest(hashFile)
        try expect(hash == "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", "stream digest")
        let permissions = try FileManager.default.attributesOfItem(atPath: hashFile.path)
        try expect((permissions[.posixPermissions] as? NSNumber)?.intValue == 0o600, "private file mode")
        let escaped = root.appendingPathComponent("escaped.app")
        try CageUpdateFiles.privateDirectory(escaped)
        try FileManager.default.createSymbolicLink(at: escaped.appendingPathComponent("outside"), withDestinationURL: hashFile)
        try rejects("app symlink escape") { try CageUpdateFiles.validateTree(escaped) }

        let old = root.appendingPathComponent("Cage.app"), next = root.appendingPathComponent("next.app"), backup = root.appendingPathComponent("backup.app")
        for location in [old, next, backup] { try CageUpdateFiles.privateDirectory(location) }
        try Data("old".utf8).write(to: old.appendingPathComponent("marker"))
        try Data("old".utf8).write(to: backup.appendingPathComponent("marker"))
        try Data("new".utf8).write(to: next.appendingPathComponent("marker"))
        try CageUpdateFiles.replaceAndVerify(target: old, candidate: next, backup: backup, manager: .default) {
            let marker = try String(contentsOf: $0.appendingPathComponent("marker"), encoding: .utf8)
            try expect(marker == "new", "new content reaches final install path")
        }
        try verifyPersonalData()
        try CageUpdateFiles.restore(backup: backup, target: old, manager: .default)
        try verifyPersonalData()
        let restored = try String(contentsOf: old.appendingPathComponent("marker"), encoding: .utf8)
        try expect(restored == "old", "launch failure can restore original")
        try CageUpdateFiles.privateDirectory(next)
        try Data("invalid".utf8).write(to: next.appendingPathComponent("marker"))
        try rejects("post-install validation must roll back") {
            try CageUpdateFiles.replaceAndVerify(target: old, candidate: next, backup: backup, manager: .default) { _ in throw CageUpdateError("verification failed") }
        }
        let rollback = try String(contentsOf: old.appendingPathComponent("marker"), encoding: .utf8)
        try expect(rollback == "old", "failed validation leaves original installed")
        try verifyPersonalData()
        try CageUpdateFiles.privateDirectory(next)
        try Data("invalid-after-replace".utf8).write(to: next.appendingPathComponent("marker"))
        var replaced = false
        try rejects("post-install and rollback failure must remain a changed transaction") {
            try CageUpdateFiles.replaceAndVerify(target: old, candidate: next, backup: backup, manager: .default,
                onReplace: { replaced = true }, restoreOriginal: { throw CageUpdateError("injected restore I/O failure") }) { _ in
                    throw CageUpdateError("injected validation failure")
                }
        }
        try expect(replaced, "replacement must be recorded before validation or rollback can fail")
        let failedTarget = try String(contentsOf: old.appendingPathComponent("marker"), encoding: .utf8)
        let retainedBackup = try String(contentsOf: backup.appendingPathComponent("marker"), encoding: .utf8)
        try expect(failedTarget == "invalid-after-replace" && retainedBackup == "old", "double failure must retain the original backup and report the changed target")
        try CageUpdateFiles.restore(backup: backup, target: old, manager: .default)
        try verifyPersonalData()
        try rejects("unsigned application refused") { _ = try CageUpdateFiles.signingInfo(old, bundle: true) }
        do {
            _ = try CageUpdateFiles.signingInfo(old, bundle: true, currentApp: true)
            throw CageUpdateError("TEST FAILED: unsigned current app unexpectedly accepted")
        } catch {
            try expect(error.localizedDescription.contains("当前应用") && !error.localizedDescription.contains("新版"),
                       "unreadable current app signing failure must not blame the update package: \(error.localizedDescription)")
        }
        do {
            _ = try CageUpdateFiles.signingInfo(URL(fileURLWithPath: CommandLine.arguments[0]), bundle: false, currentApp: true)
            throw CageUpdateError("TEST FAILED: ad-hoc current binary unexpectedly accepted")
        } catch {
            try expect(error.localizedDescription.contains("当前应用") && error.localizedDescription.contains("状态码") && !error.localizedDescription.contains("新版"),
                       "ad-hoc current app signing failure must not blame the update package: \(error.localizedDescription)")
        }

        // Kernel process exit monitor must detect a real process exiting without AppKit KVO.
        do {
            let child = Process()
            child.executableURL = URL(fileURLWithPath: "/bin/sleep")
            child.arguments = ["5"]
            try child.run()
            let monitor = CageUpdateProcessMonitor(pid: child.processIdentifier)
            try expect(!monitor.hasExited, "running process reported as exited")
            child.terminate()
            child.waitUntilExit()
            try expect(monitor.waitForExit(timeout: 3), "kqueue process monitor did not detect process exit")
            try expect(monitor.hasExited, "exited monitor stayed false")
            // A new version that ends at once has no process ID left to watch.
            try expect(CageUpdateProcessMonitor(pid: -1).waitForExit(timeout: 1), "a process already gone was waited for")
            try expect(!CageUpdateFiles.parentHasExited(getppid()), "live parent reported as exited")
        }

        // A real child that ignores SIGTERM must not keep cancellation pending.
        let running = root.appendingPathComponent("validation-running")
        let task = CageUpdateValidation()
        DispatchQueue.global().async {
            defer { task.finish() }
            _ = try? CageUpdateFiles.run("/bin/sh", ["-c", "trap '' TERM; touch \"$1\"; exec /bin/sleep 30", "validation", running.path], validation: task)
        }
        let startedDeadline = Date().addingTimeInterval(5)
        while !FileManager.default.fileExists(atPath: running.path) && Date() < startedDeadline { Thread.sleep(forTimeInterval: 0.01) }
        try expect(FileManager.default.fileExists(atPath: running.path), "real validation child started")
        let cancelledAt = Date()
        task.cancel(); task.wait()
        try expect(Date().timeIntervalSince(cancelledAt) < 5, "unresponsive verification process is killed and joined")

        // Mount only this test's own tiny image. Cancellation inside the real
        // mount scope must still execute hdiutil detach before completion.
        let contents = root.appendingPathComponent("image-source")
        try CageUpdateFiles.privateDirectory(contents)
        try Data("fixture".utf8).write(to: contents.appendingPathComponent("marker"))
        let archive = root.appendingPathComponent("fixture.dmg")
        _ = try CageUpdateFiles.run("/usr/bin/hdiutil", ["create", "-size", "20m", "-fs", "HFS+", "-volname", "CageUpdateQA", "-srcfolder", contents.path, archive.path])
        let mountTask = CageUpdateValidation()
        try rejects("cancelled mounted verification") {
            try CageUpdateFiles.withMountedImage(archive: archive, directory: root.appendingPathComponent("verification"), validation: mountTask) { mount in
                try expect(FileManager.default.fileExists(atPath: mount.appendingPathComponent("marker").path), "test image mounted")
                mountTask.cancel()
                try mountTask.checkCancellation()
            }
        }
        mountTask.finish(); mountTask.wait()
        // The App on another volume than the profile with the download.
        let disk = root.appendingPathComponent("volume.dmg"), volume = root.appendingPathComponent("volume", isDirectory: true)
        try CageUpdateFiles.privateDirectory(volume)
        _ = try CageUpdateFiles.run("/usr/bin/hdiutil", ["create", "-size", "20m", "-fs", "HFS+", "-volname", "CageUpdateQA2", disk.path])
        _ = try CageUpdateFiles.run("/usr/bin/hdiutil", ["attach", "-nobrowse", "-noautoopen", "-mountpoint", volume.path, disk.path])
        do {
            defer { _ = try? CageUpdateFiles.run("/usr/bin/hdiutil", ["detach", "-force", volume.path]) }
            let away = volume.appendingPathComponent("Cage.app")
            func marker(_ app: URL) -> String? { try? String(contentsOf: app.appendingPathComponent("marker"), encoding: .utf8) }
            try FileManager.default.copyItem(at: backup, to: away)
            try CageUpdateFiles.privateDirectory(next)
            try Data("new".utf8).write(to: next.appendingPathComponent("marker"))
            try CageUpdateFiles.replaceAndVerify(target: away, candidate: next, backup: backup, manager: .default) { try expect(marker($0) == "new", "the new App did not reach the other volume") }
            try CageUpdateFiles.restore(backup: backup, target: away, manager: .default)
            try expect(marker(away) == "old", "the previous App did not get back to the other volume")
            try FileManager.default.removeItem(at: away)
            try CageUpdateFiles.restore(backup: backup, target: away, manager: .default)
            try expect(marker(away) == "old" && marker(backup) == "old", "a missing App was not restored on the other volume")
        }
        let mounts = try CageUpdateFiles.run("/usr/bin/hdiutil", ["info", "-plist"])
        let info = try PropertyListSerialization.propertyList(from: mounts, format: nil) as? [String: Any]
        let images = info?["images"] as? [[String: Any]] ?? []
        try expect(!images.contains(where: { $0["image-path"] as? String == archive.path }), "cancellation detached its own image")

        // A just-installed instance can be rolled back natively until the
        // trusted workbench explicitly confirms its API initialization.
        let savedEnvironment = ProcessInfo.processInfo.environment
        let confirmation = UUID().uuidString
        setenv("CAGE_UPDATE_CONFIRMATION", confirmation, 1)
        setenv("CLAUDE_CAGE_CONFIG", root.appendingPathComponent("profile/config.json").path, 1)
        defer {
            for key in ["CAGE_UPDATE_CONFIRMATION", "CLAUDE_CAGE_CONFIG"] {
                if let value = savedEnvironment[key] { setenv(key, value, 1) } else { unsetenv(key) }
            }
        }
        let updater = CageAppUpdater(bundleURL: old, onChange: { _ in }, quit: {}, reconnect: {})
        try expect(updater.awaitingInitialWorkbench, "newly installed uninitialized window permits native rollback termination")
        updater.markLaunchReady()
        try expect(!updater.awaitingInitialWorkbench, "initialized workbench keeps ordinary quit confirmation")
        try expect(FileManager.default.fileExists(atPath: root.appendingPathComponent("profile/updates/launch-\(confirmation).json").path), "explicit workbench readiness writes installer acknowledgement")

        let probeBundle = root.appendingPathComponent("retry-protocol.app")
        let resources = probeBundle.appendingPathComponent("Contents/Resources")
        try CageUpdateFiles.privateDirectory(resources)
        let countFile = root.appendingPathComponent("retry-invocations")
        let retryAt = ISO8601DateFormatter().string(from: Date().addingTimeInterval(3600))
        let script = "#!/bin/sh\nprintf x >> '\(countFile.path)'\nprintf '%s\\n' '{\"phase\":\"failed\",\"message\":\"limited\",\"retryable\":true,\"retryAt\":\"\(retryAt)\"}'\nexit 1\n"
        let probe = resources.appendingPathComponent("cage")
        try Data(script.utf8).write(to: probe)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: probe.path)
        // The Intel test bundle has its own identity and never uses the public
        // update channel. A released Intel bundle uses it like Apple Silicon.
        do {
            let manualBundle = root.appendingPathComponent("manual.intel-macos-test.app")
            let manualResources = manualBundle.appendingPathComponent("Contents/Resources")
            try CageUpdateFiles.privateDirectory(manualResources)
            try FileManager.default.copyItem(at: probe, to: manualResources.appendingPathComponent("cage"))
            let info: [String: Any] = ["CFBundleIdentifier": cageUpdateBundleID + ".intel-macos-test", "CFBundlePackageType": "APPL", "CageVersion": "0.0.0"]
            let plist = try PropertyListSerialization.data(fromPropertyList: info, format: .xml, options: 0)
            try plist.write(to: manualBundle.appendingPathComponent("Contents/Info.plist"))
            let manual = CageAppUpdater(bundleURL: manualBundle, onChange: { _ in }, quit: {}, reconnect: {})
            for action in ["check", "install", "status"] {
                try expect(manual.handle(action)["phase"] as? String == "manual", "Intel test bundle uses independent package updates")
            }
            try expect(!FileManager.default.fileExists(atPath: countFile.path), "Intel test bundle launched the public update channel")
        }
        var received: [String: Any] = [:]
        let limited = CageAppUpdater(bundleURL: probeBundle, onChange: { received = $0 }, quit: {}, reconnect: {})
        _ = limited.handle("check")
        let deadline = Date().addingTimeInterval(5)
        while received["phase"] as? String != "failed" && Date() < deadline { _ = RunLoop.current.run(mode: .default, before: Date().addingTimeInterval(0.01)) }
        // Drain the process-exit callback as well as the streamed failed state.
        _ = RunLoop.current.run(mode: .default, before: Date().addingTimeInterval(0.1))
        try expect(limited.handle("status")["retryAt"] as? String == retryAt, "native process-exit handling retained server retry deadline")
        _ = limited.handle("check"); _ = limited.handle("install")
        let invocationData = try Data(contentsOf: countFile)
        try expect(String(data: invocationData, encoding: .utf8) == "x", "native menu or install bypassed cooldown")
        print("PASS: native update failure retained retry deadline and blocked early check/install")

        // Unsigned / source-built macOS bundles installed in /Applications or ~/Applications
        // can upgrade in-place to the pinned official signed release; all other unsigned
        // builds stay on manual update without downloading. Signed bundles keep strict same-team updates.
        do {
            let homeApps = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Applications/Cage.app")
            try expect(CageUpdateFiles.isInstalledApplicationsPath(URL(fileURLWithPath: "/Applications/Cage.app")), "/Applications/Cage.app must be recognized")
            try expect(CageUpdateFiles.isInstalledApplicationsPath(homeApps), "~/Applications/Cage.app must be recognized")
            try expect(!CageUpdateFiles.isInstalledApplicationsPath(root.appendingPathComponent("_output/Cage.app")), "local _output build must not be treated as installed")
            try expect(!CageUpdateFiles.isInstalledApplicationsPath(URL(fileURLWithPath: "/Volumes/Cage/Cage.app")), "DMG volume path must not be treated as installed")
            try expect(!CageUpdateFiles.isInstalledApplicationsPath(URL(fileURLWithPath: "/Applications/Nested/Cage.app")), "nested directory under /Applications must not be treated as installed")

            let legacyPlanJSON = Data("""
            {"version":"0.2.1","team":"WBR2J2NFHN","target":"/Applications/Cage.app","candidate":"/tmp/Cage.app","backup":"/tmp/previous.app","parentPID":1,"resultPath":"/tmp/last-result.json"}
            """.utf8)
            let legacyPlan = try JSONDecoder().decode(CageUpdatePlan.self, from: legacyPlanJSON)
            try expect(!legacyPlan.unsignedSource, "legacy update plan without unsignedSource must default to false")
            let upgradePlan = CageUpdatePlan(version: "0.2.1", team: cageOfficialAppleTeamID, target: "/Applications/Cage.app", candidate: "/tmp/Cage.app", backup: "/tmp/previous.app", parentPID: 1, resultPath: "/tmp/last-result.json", unsignedSource: true)
            let roundTripped = try JSONDecoder().decode(CageUpdatePlan.self, from: try JSONEncoder().encode(upgradePlan))
            try expect(roundTripped.unsignedSource, "unsignedSource flag must round-trip through CageUpdatePlan")

            let validUnsigned = root.appendingPathComponent("valid-unsigned.app")
            let validUnsignedResources = validUnsigned.appendingPathComponent("Contents/Resources")
            try CageUpdateFiles.privateDirectory(validUnsignedResources)
            let validInfo: [String: Any] = [
                "CFBundleIdentifier": cageUpdateBundleID,
                "CFBundleExecutable": "Cage",
                "CageVersion": "0.2.0",
            ]
            try PropertyListSerialization.data(fromPropertyList: validInfo, format: .xml, options: 0).write(to: validUnsigned.appendingPathComponent("Contents/Info.plist"))
            let validControl = validUnsignedResources.appendingPathComponent("cage")
            try Data("#!/bin/sh\nexit 0\n".utf8).write(to: validControl)
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: validControl.path)
            try CageUpdateFiles.verifyUnsignedAppIdentity(validUnsigned, version: "0.2.0")
            try rejects("unsigned identity version mismatch rejected") {
                try CageUpdateFiles.verifyUnsignedAppIdentity(validUnsigned, version: "0.1.9")
            }
            let wrongIDInfo: [String: Any] = [
                "CFBundleIdentifier": "com.example.fork",
                "CFBundleExecutable": "Cage",
                "CageVersion": "0.2.0",
            ]
            try PropertyListSerialization.data(fromPropertyList: wrongIDInfo, format: .xml, options: 0).write(to: validUnsigned.appendingPathComponent("Contents/Info.plist"))
            try rejects("custom fork bundle ID rejected for unsigned official upgrade") {
                try CageUpdateFiles.verifyUnsignedAppIdentity(validUnsigned)
            }

            let eligibilityBundle = root.appendingPathComponent("eligibility.app")
            let eligibilityResources = eligibilityBundle.appendingPathComponent("Contents/Resources")
            try CageUpdateFiles.privateDirectory(eligibilityResources)
            let requestsFile = root.appendingPathComponent("eligibility-requests")
            let phaseFile = root.appendingPathComponent("eligibility-phase")
            let fixtureScript = """
            #!/bin/sh
            printf '%s\\n' "$2" >> '\(requestsFile.path)'
            phase="$(cat '\(phaseFile.path)')"
            if [ "$2" = "download" ] && [ "$phase" != "manual" ]; then
              printf '%s\\n' '{"phase":"failed","message":"download-invoked","retryable":true,"retryAt":""}'
              exit 1
            fi
            printf '{"phase":"%s","latestVersion":"99.0.0","message":"fixture","retryable":false,"retryAt":""}\\n' "$phase"
            """
            let fixtureCage = eligibilityResources.appendingPathComponent("cage")
            try Data(fixtureScript.utf8).write(to: fixtureCage)
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: fixtureCage.path)

            func exercise(_ operation: String, backendPhase: String, team: String?, allowUnsignedUpgrade: Bool = false, expectedArg: String, expectedPhase: String) throws -> [String: Any] {
                try? FileManager.default.removeItem(at: requestsFile)
                try Data(backendPhase.utf8).write(to: phaseFile)
                var seenPhases: [String] = []
                let candidate = CageAppUpdater(bundleURL: eligibilityBundle, onChange: { next in
                    if let p = next["phase"] as? String { seenPhases.append(p) }
                }, quit: {}, reconnect: {}, readTeam: {
                    if let team { return team }
                    throw CageUpdateError("unsigned fixture")
                }, canUpgradeUnsigned: { allowUnsignedUpgrade })
                _ = candidate.handle(operation)
                let end = Date().addingTimeInterval(5)
                while Date() < end {
                    if let phase = candidate.handle("status")["phase"] as? String, phase == expectedPhase { break }
                    _ = RunLoop.current.run(mode: .default, before: Date().addingTimeInterval(0.01))
                }
                _ = RunLoop.current.run(mode: .default, before: Date().addingTimeInterval(0.1))
                let recorded = (try? String(contentsOf: requestsFile, encoding: .utf8)) ?? ""
                try expect(recorded == expectedArg + "\n", "unexpected backend op for \(operation)/\(backendPhase): got \(recorded)")
                let finalState = candidate.handle("status")
                try expect(finalState["phase"] as? String == expectedPhase, "expected phase \(expectedPhase), got \(String(describing: finalState["phase"]))")
                if team == nil && !allowUnsignedUpgrade && backendPhase == "available" {
                    try expect(!seenPhases.contains("available") && !seenPhases.contains("downloading"), "ineligible unsigned macOS build exposed automatic install")
                }
                if backendPhase == "manual" {
                    try expect(seenPhases == ["checking", "manual"], "a release without a Mac installer went through \(seenPhases)")
                }
                return finalState
            }

            for op in ["check", "install"] {
                let st = try exercise(op, backendPhase: "available", team: nil, allowUnsignedUpgrade: false, expectedArg: "check", expectedPhase: "manual")
                try expect(st["latestVersion"] as? String == "99.0.0", "unsigned manual update lost latestVersion")
                try expect((st["message"] as? String)?.contains("官方发布页") == true, "unsigned manual update omitted release guidance")
                try expect(st["officialUpgrade"] as? Bool != true, "manual update must not advertise officialUpgrade")
            }
            _ = try exercise("check", backendPhase: "current", team: nil, allowUnsignedUpgrade: false, expectedArg: "check", expectedPhase: "current")

            let unsignedUpgradeCheck = try exercise("check", backendPhase: "available", team: nil, allowUnsignedUpgrade: true, expectedArg: "check", expectedPhase: "available")
            try expect(unsignedUpgradeCheck["officialUpgrade"] as? Bool == true, "eligible unsigned macOS build must mark officialUpgrade on available")
            _ = try exercise("install", backendPhase: "available", team: nil, allowUnsignedUpgrade: true, expectedArg: "download", expectedPhase: "failed")
            let unsignedUpgradeCurrent = try exercise("check", backendPhase: "current", team: nil, allowUnsignedUpgrade: true, expectedArg: "check", expectedPhase: "current")
            try expect(unsignedUpgradeCurrent["officialUpgrade"] as? Bool != true, "current phase must clear officialUpgrade")

            let signedCheck = try exercise("check", backendPhase: "available", team: "WBR2J2NFHN", allowUnsignedUpgrade: true, expectedArg: "check", expectedPhase: "available")
            try expect(signedCheck["officialUpgrade"] as? Bool != true, "signed macOS build must not mark officialUpgrade")
            _ = try exercise("install", backendPhase: "available", team: "WBR2J2NFHN", allowUnsignedUpgrade: true, expectedArg: "download", expectedPhase: "failed")

            // The backend answers "manual" itself, and ends normally, when the
            // newer release has no installer for this Mac.
            for (team, eligible) in [(nil, false), (nil, true), ("WBR2J2NFHN", true)] as [(String?, Bool)] {
                for op in ["check", "install"] {
                    let downloads = op == "install" && (team != nil || eligible)
                    let st = try exercise(op, backendPhase: "manual", team: team, allowUnsignedUpgrade: eligible, expectedArg: downloads ? "download" : "check", expectedPhase: "manual")
                    try expect(st["latestVersion"] as? String == "99.0.0", "release without a Mac installer lost its version")
                    try expect(st["message"] as? String == "fixture", "the backend's reason was replaced: \(String(describing: st["message"]))")
                    try expect(st["officialUpgrade"] as? Bool != true, "a release without a Mac installer must not advertise officialUpgrade")
                }
            }
            print("PASS: macOS updater unsigned manual fallback, eligible official upgrade, signed download eligibility, and a newer release without a Mac installer")
        }

        try limits(in: root)
        try quitBeforeConfirmation(in: root)
        try keptDownloads(in: root)
        try heldStarts(in: root)
        try helperWindow(in: root)
        try helperRefusals(in: root)
        try wording()
        print("PASS: time limits and recorded versions, a quit before the confirmation, kept downloads and installation at start, held starts, update window, and failure wording")

        if CommandLine.arguments.count == 2 {
            let signed = URL(fileURLWithPath: CommandLine.arguments[1])
            let team = try CageUpdateFiles.signingInfo(signed, bundle: true)
            let version = Bundle(url: signed)?.object(forInfoDictionaryKey: "CageVersion") as? String ?? ""
            try CageUpdateFiles.verifyApp(signed, version: version, team: team, gatekeeper: false)
            try rejects("different publisher refused") { _ = try CageUpdateFiles.signingInfo(signed, bundle: true, expectedTeam: "AAAAAAAAAA") }
            let tampered = root.appendingPathComponent("tampered.app")
            try FileManager.default.copyItem(at: signed, to: tampered)
            let plist = tampered.appendingPathComponent("Contents/Info.plist")
            try Data("tampered".utf8).write(to: plist)
            try rejects("real signature tampering refused") { _ = try CageUpdateFiles.signingInfo(tampered, bundle: true, expectedTeam: team) }
            print("PASS: real App architecture and Developer ID signature, wrong publisher, and tampered App checks")
        }
        print("PASS: absolute profile inheritance, personal data preservation, versions, containment, replacement/double-failure rollback, process cancellation, and temporary image cleanup")
    }
}

extension UpdatesTests {
    // Runs the main thread, where the updater reports, until condition holds.
    static func wait(for what: String, seconds: TimeInterval = 20, until condition: () -> Bool) throws {
        let end = Date().addingTimeInterval(seconds)
        while !condition() && Date() < end { _ = RunLoop.current.run(mode: .default, before: Date().addingTimeInterval(0.01)) }
        try expect(condition(), "timed out waiting for " + what)
    }
    static func script(_ text: String, at url: URL) throws {
        try CageUpdateFiles.privateDirectory(url.deletingLastPathComponent())
        try Data(("#!/bin/sh\n" + text).utf8).write(to: url)
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
    }
    static func withEnvironment(_ values: [String: String?], _ body: () throws -> Void) rethrows {
        let saved = ProcessInfo.processInfo.environment
        for (key, value) in values { if let value { setenv(key, value, 1) } else { unsetenv(key) } }
        defer { for key in values.keys { if let value = saved[key] { setenv(key, value, 1) } else { unsetenv(key) } } }
        try body()
    }

    static func limits(in root: URL) throws {
        let limit = CageUpdateDeadline(0.2)
        try expect(!limit.passed && limit.remaining > 0 && limit.remaining <= 0.2, "a limit that starts passed: \(limit.remaining)")
        Thread.sleep(forTimeInterval: 0.25)
        try expect(limit.passed && limit.remaining == 0 && CageUpdateDeadline(0).passed, "a limit that does not end")

        let folder = root.appendingPathComponent("records")
        try CageUpdateFiles.privateDirectory(folder)
        let record = CageUpdateRecord(url: folder.appendingPathComponent("version.txt"))
        try expect(!record.holds("0.3.5"), "a version that was never written down")
        try expect(record.write("0.3.5") && record.holds("0.3.5") && record.holds("0.3.4") && !record.holds("0.3.6") && !record.holds("0.4.0-alpha.1"), "the version written down, and those before it")
        try Data("0.3.5\n".utf8).write(to: record.url)
        try expect(record.holds("0.3.5"), "a line end after the version")
        for text in ["", "not a version", String(repeating: "9", count: 4096)] {
            try Data(text.utf8).write(to: record.url)
            try expect(!record.holds("0.3.5"), "a damaged record: \(text.prefix(20))")
        }
        record.clear()
        try expect(!record.holds("0.3.5"), "a record that was cleared")
        try expect(!CageUpdateRecord(url: folder.appendingPathComponent("missing/version.txt")).write("0.3.5"), "a record that could not be written")
    }

    // A quit before the update helper has the new version's confirmation waits
    // for it, but not for one that will not come.
    static func quitBeforeConfirmation(in root: URL) throws {
        let profile = root.appendingPathComponent("confirmation/config.json"), token = UUID().uuidString
        try withEnvironment(["CLAUDE_CAGE_CONFIG": profile.path, "CAGE_UPDATE_CONFIRMATION": token]) {
            func updater() -> CageAppUpdater { CageAppUpdater(bundleURL: root, onChange: { _ in }, quit: {}, reconnect: {}) }
            func waits(_ seconds: TimeInterval, _ went: () -> Bool) -> Bool {
                let end = Date().addingTimeInterval(seconds)
                while !went() && Date() < end { _ = RunLoop.current.run(mode: .default, before: Date().addingTimeInterval(0.01)) }
                return !went()
            }
            let starting = updater()
            var quit = false, failed = false
            try expect(starting.confirmationSettling && starting.awaitingInitialWorkbench, "a new version counts as confirmed")
            starting.whenConfirmationSettles(failed: { failed }) { quit = true }
            try expect(waits(0.5) { quit }, "a quit did not wait for the confirmation")
            // The start fails: the helper may restore the previous version.
            failed = true
            try expect(!waits(5) { quit }, "a quit waited for a start that failed")
            quit = false
            starting.whenConfirmationSettles(failed: { true }) { quit = true }
            try expect(quit, "a quit after a failed start was put off")
            quit = false; failed = false
            starting.whenConfirmationSettles(failed: { failed }) { quit = true }
            starting.markLaunchReady()
            try expect(FileManager.default.fileExists(atPath: CageProfile.updates.appendingPathComponent("launch-\(token).json").path) && CageUpdateHandoff.confirmation == nil, "the start was not confirmed")
            try expect(waits(1) { quit } && starting.confirmationSettling, "a quit went on before the helper could read the confirmation")
            try expect(!waits(5) { quit } && !starting.confirmationSettling, "a quit still waits after the confirmation")

            // No confirmation: over before the helper has the App quit.
            setenv("CAGE_UPDATE_CONFIRMATION", token, 1)
            let hanging = updater(); hanging.confirmationLimit = 0.5; quit = false
            hanging.whenConfirmationSettles(failed: { false }) { quit = true }
            try expect(!waits(5) { quit } && hanging.awaitingInitialWorkbench, "a quit waited on for a start that hangs")
            unsetenv("CAGE_UPDATE_CONFIRMATION")
            try expect(!updater().confirmationSettling, "a usual start waits for a confirmation")
        }
    }

    // An App whose backend and helper are scripts. Nothing here can carry an
    // Apple signature, so the reading of the publisher and the verification of
    // the download are given; everything else is what the App runs.
    static func keptDownloads(in root: URL) throws {
        let manager = FileManager.default
        let app = root.appendingPathComponent("kept/Applications/Cage.app"), profile = root.appendingPathComponent("kept/profile")
        let updates = profile.appendingPathComponent("updates")
        let calls = root.appendingPathComponent("kept/calls"), committed = root.appendingPathComponent("kept/committed")
        let environment = root.appendingPathComponent("kept/environment"), helperAnswer = root.appendingPathComponent("kept/helper")
        let offered = root.appendingPathComponent("kept/offered"), image = root.appendingPathComponent("kept/Cage.dmg")
        try CageUpdateFiles.privateDirectory(app.appendingPathComponent("Contents"))
        // A profile moved to another disk, with a link in its place.
        try CageUpdateFiles.privateDirectory(root.appendingPathComponent("kept/disk/profile"))
        try manager.createSymbolicLink(at: profile, withDestinationURL: root.appendingPathComponent("kept/disk/profile"))
        let info: [String: Any] = ["CFBundleIdentifier": cageUpdateBundleID, "CFBundleExecutable": "Cage", "CageVersion": "0.3.4"]
        try PropertyListSerialization.data(fromPropertyList: info, format: .xml, options: 0).write(to: app.appendingPathComponent("Contents/Info.plist"))
        let source = root.appendingPathComponent("kept/image")
        try CageUpdateFiles.privateDirectory(source.appendingPathComponent("Cage.app/Contents"))
        try Data("as downloaded".utf8).write(to: source.appendingPathComponent("Cage.app/Contents/marker"))
        _ = try CageUpdateFiles.run("/usr/bin/hdiutil", ["create", "-size", "20m", "-fs", "HFS+", "-volname", "CageUpdateQA", "-srcfolder", source.path, image.path])
        try script("""
        printf '%s\\n' "$*" >> '\(calls.path)'
        case "$1" in
        prepare-update) cat '\(environment.path)' ;;
        app-update)
          if [ "$2 $(cat '\(offered.path)')" = 'download discarded' ]; then
            printf '{"phase":"failed","latestVersion":"0.3.6","message":"fixture","discarded":true}\\n'; exit 1
          elif [ "$2" = download ]; then
            mkdir -p '\(updates.path)/download-resume' && cp '\(image.path)' '\(updates.path)/download-resume/Cage.dmg'
            printf '{"phase":"downloaded","latestVersion":"%s","archivePath":"%s","sha256":"%s"}\\n' "$(cat '\(offered.path)')" '\(updates.path)/download-resume/Cage.dmg' '\(try CageUpdateFiles.digest(image))'
          else printf '{"phase":"available","latestVersion":"%s"}\\n' "$(cat '\(offered.path)')"; fi ;;
        esac
        """, at: app.appendingPathComponent("Contents/Resources/cage"))
        try script("""
        echo helper >> '\(calls.path)'
        cat '\(helperAnswer.path)'
        cat > '\(committed.path)'
        """, at: app.appendingPathComponent("Contents/Resources/CageUpdateInstaller"))
        func set(_ url: URL, _ text: String) throws { try Data((text + "\n").utf8).write(to: url) }
        let stopped = #"{"status":"prepared"}"#, running = #"{"status":"stop_required","message":"环境仍在运行。"}"#, ready = #"{"status":"ready"}"#

        var states: [[String: Any]] = [], reports: [String] = [], errors: [Bool] = [], quits = 0, reconnects = 0, team: String? = "TEAMTEAM01", accepts = true
        let autoInstalled = CageUpdateRecord(url: updates.appendingPathComponent("auto-install.txt")), refused = CageUpdateRecord(url: updates.appendingPathComponent("download-refused.txt"))
        var previous: CageAppUpdater?
        // What still runs for an updater that has ended its operation.
        func working(_ updater: CageAppUpdater) -> [String] {
            Mirror(reflecting: updater).children.compactMap { child in
                ["worker", "validationTask", "installer"].contains(child.label ?? "") && !Mirror(reflecting: child.value).children.isEmpty ? child.label : nil
            }
        }
        // A start of the App, as Cage.swift makes it. All of the App before it
        // has ended by then.
        func start() throws -> CageAppUpdater {
            if let previous, !previous.installing { try wait(for: "the App before to end") { working(previous).isEmpty } }
            states = []; reports = []; errors = []; quits = 0; reconnects = 0
            try? manager.removeItem(at: calls); try? manager.removeItem(at: committed)
            let updater = CageAppUpdater(bundleURL: app, onChange: { states.append($0) }, quit: { quits += 1 }, reconnect: { reconnects += 1 }, readTeam: {
                guard let team else { throw CageUpdateError("no publisher") }
                return team
            }, canUpgradeUnsigned: { false }, verifyApp: { app, _, _, _ in
                let marker = try? String(contentsOf: app.appendingPathComponent("Contents/marker"), encoding: .utf8)
                guard accepts, marker == "as downloaded" else { throw CageUpdateError("安装包里没有完整的 Cage.app", next: CageUpdateError.downloadAgain) }
            }, verifyHelper: { _, _ in }, report: { reports.append($0); errors.append($1) })
            previous = updater
            return updater
        }
        func phase(_ updater: CageAppUpdater) -> String { updater.handle("status")["phase"] as? String ?? "" }
        func message(_ updater: CageAppUpdater) -> String { updater.handle("status")["message"] as? String ?? "" }
        func called() -> [String] { ((try? String(contentsOf: calls, encoding: .utf8)) ?? "").split(separator: "\n").map(String.init) }
        func kept() -> CagePreparedUpdate? { CagePreparedUpdate.load(from: updates) }
        func folders() -> [String] { ((try? manager.contentsOfDirectory(atPath: updates.path)) ?? []).filter { $0.hasPrefix("verified-") } }
        func atStart(_ updater: CageAppUpdater) throws -> Bool {
            var result: Bool?
            updater.installAtStart { result = $0 }
            try wait(for: "the start") { result != nil }
            return result!
        }
        // What the workbench asks for, once nothing of the App is busy.
        func ask(_ updater: CageAppUpdater, _ operation: String) throws {
            try wait(for: "\(operation) to be possible") { working(updater).isEmpty }
            _ = updater.handle(operation)
        }
        func download(_ updater: CageAppUpdater) throws {
            try ask(updater, "install")
            try wait(for: "a verified download, not \(message(updater))", seconds: 60) { phase(updater) == "ready" }
        }
        // What an earlier run left of a download, without the disk image.
        func keep(_ version: String, marker: String = "as downloaded") throws -> CagePreparedUpdate {
            let update = CagePreparedUpdate(folder: "verified-" + UUID().uuidString, version: version, team: team!, unsignedSource: false)
            try CageUpdateFiles.privateDirectory(update.app(in: updates).appendingPathComponent("Contents"))
            try Data(marker.utf8).write(to: update.app(in: updates).appendingPathComponent("Contents/marker"))
            try update.save(in: updates)
            return update
        }

        try withEnvironment(["CLAUDE_CAGE_CONFIG": profile.appendingPathComponent("config.json").path, "CAGE_UPDATE_CONFIRMATION": nil]) {
            try set(environment, stopped); try set(helperAnswer, ready); try set(offered, "0.3.5")
            // Nothing kept: the start goes on at once.
            var went: Bool?
            try start().installAtStart { went = $0 }
            try expect(went == false && called().isEmpty && states.isEmpty, "a start without a kept download did something")

            // A download that is ready stays when the App quits.
            var updater = try start()
            try download(updater)
            guard let first = kept() else { throw CageUpdateError("TEST FAILED: a verified download was not recorded") }
            try expect(first.version == "0.3.5" && first.team == team && !first.unsignedSource && !first.tried, "the record lost what was verified: \(first)")
            try expect(JSONDecoder().decode(CagePreparedUpdate.self, from: JSONEncoder().encode(first)) == first, "the record does not round-trip")
            let mode = try manager.attributesOfItem(atPath: CagePreparedUpdate.record(in: updates).path)[.posixPermissions] as? NSNumber
            try expect(mode?.intValue == 0o600, "the record is not private")
            try expect(!updater.prepareForTermination {}, "quitting waited for a download that stays")
            try expect(manager.fileExists(atPath: first.app(in: updates).path) && kept() == first, "quitting dropped a verified download")
            try expect(!manager.fileExists(atPath: updates.appendingPathComponent("download-resume").path), "the disk image was left behind")

            // A running environment is left alone. The update stays on offer,
            // also without a network, and the next start tries again.
            try set(environment, running)
            updater = try start()
            try expect(try !atStart(updater), "an update was installed while the environment runs")
            try expect(called() == ["prepare-update --json"], "a running environment was more than asked: \(called())")
            try expect(phase(updater) == "ready" && updater.handle("status")["latestVersion"] as? String == "0.3.5" && !updater.installing, "the update is not on offer: \(updater.handle("status"))")
            try expect(kept() == first && !states.contains { $0["phase"] as? String == "failed" }, "waiting for the environment spent the attempt")
            try expect(reports == ["Update 0.3.5 not installed at start: 环境仍在运行"] && errors == [false], "waiting is logged as an error: \(reports)")
            // A click then says why, and what to do.
            try ask(updater, "complete")
            try wait(for: "the refusal") { phase(updater) == "failed" }
            try expect(message(updater) == "更新失败，原因是环境仍在运行。解决建议：在工作台停止环境后重试更新。", message(updater))
            try expect(reconnects == 0, "the workbench was restarted while its backend runs")
            try set(environment, #"{"status":"error","message":"后台无法连接，但仍有环境进程。请恢复工作台连接并保存停止后再更新。"}"#)
            try expect(updater.progress == nil, "a failed installation stays on the Dock icon")
            try ask(updater, "install")
            try expect(phase(updater) == "ready", "a retry does not offer the download again")
            try ask(updater, "complete")
            try wait(for: "the backend's refusal") { phase(updater) == "failed" }
            try expect(message(updater) == "后台无法连接，但仍有环境进程。请恢复工作台连接并保存停止后再更新。", "the backend's own sentence was changed: \(message(updater))")
            // An installation that failed after a click is not tried at start either.
            try expect(kept()?.tried == true && autoInstalled.holds("0.3.5"), "a failed installation is tried again by itself")
            try first.save(in: updates); autoInstalled.clear()
            try wait(for: "the helper's files to go") { (try? manager.contentsOfDirectory(atPath: first.directory(in: updates).path)) == ["Cage.app"] || (try? manager.contentsOfDirectory(atPath: first.directory(in: updates).path).sorted()) == ["Cage.app", "mount"] }

            // The environment stopped: the start installs the update.
            try set(environment, stopped)
            updater = try start()
            var taken: Bool?
            updater.installAtStart { taken = $0 }
            try expect(updater.installing && taken == nil, "the backend could start during the installation")
            try expect(updater.progress == 0, "the Dock icon as an installation begins: \(String(describing: updater.progress))")
            try wait(for: "the installer to take over") { taken != nil }
            try expect(taken == true && quits == 1 && updater.installing, "the installer did not take over: \(reports)")
            try expect(updater.progress == 0.5 && CageUpdateStep.install.progress == 0.5 && CageUpdateStep.stopEnvironment.progress == 0.25, "the helper does not go on where the App stops")
            try wait(for: "the commit") { (try? String(contentsOf: committed, encoding: .utf8)) == "COMMIT\n" }
            try expect(called() == ["prepare-update --json", "helper", "prepare-update --json"], "unexpected steps: \(called())")
            let plan = try JSONDecoder().decode(CageUpdatePlan.self, from: Data(contentsOf: first.directory(in: updates).appendingPathComponent("install.json")))
            let directory = first.directory(in: updates.resolvingSymlinksInPath())
            try expect(plan.version == "0.3.5" && plan.team == team && plan.target == app.resolvingSymlinksInPath().path && plan.candidate == directory.appendingPathComponent("Cage.app").path
                && plan.backup == directory.appendingPathComponent("previous/Cage.app").path && plan.parentPID == getpid(), "the helper was given another task: \(plan)")
            try expect(!updater.prepareForTermination {}, "a committed installation was canceled")

            // That attempt told nothing, as when the Mac lost power: the next
            // start leaves the update to a click, and downloads nothing again.
            try expect(kept()?.tried == true && autoInstalled.holds("0.3.5"), "an attempt at start was not recorded")
            updater = try start()
            went = nil; updater.installAtStart { went = $0 }
            try expect(went == false && called().isEmpty && phase(updater) == "idle", "an attempt at start was repeated by itself")
            try ask(updater, "check")
            try wait(for: "the check") { phase(updater) == "available" }
            try ask(updater, "install")
            try expect(phase(updater) == "ready", "the kept download is not offered: \(phase(updater))")
            try expect(called() == ["app-update check"] && folders() == [first.folder], "a kept download was fetched again: \(called())")

            // A failed update shows once, stays for diagnosis, and is not
            // repeated by itself either.
            var again = first; try again.save(in: updates)
            for day in 10...21 { try CageUpdateFiles.privateDirectory(updates.appendingPathComponent("results")); try Data().write(to: updates.appendingPathComponent("results/202612\(day)-000000-000.json")) }
            let failure = "更新失败，原因是 0.3.5 无法启动，已恢复 0.3.4。解决建议：重试更新。"
            try CageUpdateFiles.write(JSONSerialization.data(withJSONObject: ["success": false, "message": failure]), to: updates.appendingPathComponent("last-result.json"))
            updater = try start()
            try expect(phase(updater) == "failed" && message(updater) == failure && reports == ["Update failed: " + failure] && errors == [true], "the failure is not shown: \(reports)")
            try expect(try !atStart(updater) && called().isEmpty && kept()?.tried == true && manager.fileExists(atPath: first.app(in: updates).path), "a failed update was installed again by itself, or its download dropped")
            let results = try manager.contentsOfDirectory(atPath: updates.appendingPathComponent("results").path)
            try expect(results.count == 10 && !results.contains("20261210-000000-000.json") && !manager.fileExists(atPath: updates.appendingPathComponent("last-result.json").path), "results are not kept, or pile up: \(results)")
            try expect(phase(try start()) == "idle", "a failure was shown twice")

            // A helper that refuses. At start the workbench opens with the
            // reason, and a retry has the update on offer, as after a click.
            let refusal = "更新失败，原因是更新任务无效，仍在用 0.3.4。解决建议：重新启动 Cage lite 后重试更新。"
            again.tried = false; try again.save(in: updates)
            try set(helperAnswer, #"{"status":"error","reason":"更新任务无效","next":"重新启动 Cage lite 后重试更新"}"#)
            updater = try start()
            try expect(try !atStart(updater) && phase(updater) == "failed" && message(updater) == refusal && kept()?.tried == true, "a refused update at start: \(states.last ?? [:])")
            try expect(reports == ["Update 0.3.5 not installed at start: 更新任务无效"] && errors == [true], "the log does not say what stopped the update: \(reports)")
            try ask(updater, "install")
            try expect(phase(updater) == "ready", "a retry does not offer the download again: \(phase(updater))")
            try ask(updater, "complete")
            try wait(for: "the refusal") { phase(updater) == "failed" }
            try expect(message(updater) == refusal, message(updater))

            // One that never answers does not keep the workbench from opening.
            try Data().write(to: helperAnswer); again.tried = false; try again.save(in: updates)
            updater = try start(); updater.startLimit = 2
            let began = Date()
            try expect(try !atStart(updater) && Date().timeIntervalSince(began) < 10 && phase(updater) == "failed" && message(updater).hasPrefix("更新失败，原因是安装准备超时，") && kept()?.tried == true, "a start waited for a helper that hangs")
            try expect(reports.last?.hasSuffix("安装准备超时") == true && quits == 0, "\(reports)")
            try wait(for: "the helper to end") { manager.fileExists(atPath: committed.path) == false || (try? Data(contentsOf: committed).isEmpty) == true }
            try set(helperAnswer, ready)

            // Quitting meanwhile neither starts the backend nor drops the download.
            again.tried = false; try again.save(in: updates); try Data().write(to: helperAnswer)
            updater = try start(); went = nil
            updater.installAtStart { went = $0 }
            try wait(for: "the helper") { called().contains("helper") }
            var terminated = false
            try expect(updater.prepareForTermination { terminated = true }, "quitting did not wait for the helper")
            try wait(for: "the end of the helper") { terminated }
            previous = nil
            try expect(went == nil && kept() != nil && !manager.fileExists(atPath: first.directory(in: updates).appendingPathComponent(CageUpdateFiles.helperName).path), "quitting during an installation at start: \(String(describing: went))")
            try set(helperAnswer, ready)

            // The helper's own start of the new version leaves everything alone.
            again.tried = false; try again.save(in: updates)
            try withEnvironment(["CAGE_UPDATE_CONFIRMATION": UUID().uuidString]) {
                try expect(try !atStart(try start()) && called().isEmpty && kept() == again, "the helper's start touched the kept download")
            }
            // Becoming the official build is explained and confirmed first.
            try CagePreparedUpdate(folder: first.folder, version: "0.3.5", team: cageOfficialAppleTeamID, unsignedSource: true).save(in: updates)
            try expect(try !atStart(try start()) && called().isEmpty && kept()?.tried == false, "a source build was replaced without a word")
            try again.save(in: updates)
            // An App that only an administrator can replace waits for the click too.
            try manager.setAttributes([.posixPermissions: 0o500], ofItemAtPath: app.deletingLastPathComponent().path)
            defer { try? manager.setAttributes([.posixPermissions: 0o700], ofItemAtPath: app.deletingLastPathComponent().path) }
            try expect(try !atStart(try start()) && called().isEmpty && kept() == again, "a start would ask for a password")
            try manager.setAttributes([.posixPermissions: 0o700], ofItemAtPath: app.deletingLastPathComponent().path)
            // An unknown publisher says nothing about the download.
            team = nil
            try expect(try !atStart(try start()) && kept() == again, "a download went, or was spent, because this App's own signature cannot be read")
            // Another publisher does: the download goes.
            team = "OTHERTEAM1"
            updater = try start()
            try expect(try !atStart(updater) && kept() == nil && phase(updater) == "failed" && !called().contains("helper"), "a download for another publisher was kept")
            try wait(for: "its folder to go") { folders().isEmpty }
            team = "TEAMTEAM01"

            // Files that changed since: refused before the helper sees them. The
            // page does not download that version again by itself, a newer one yes.
            refused.clear()
            _ = try keep("0.3.5", marker: "changed by another program")
            updater = try start()
            try expect(try !atStart(updater) && kept() == nil && phase(updater) == "failed" && !called().contains("helper"), "a changed download was installed")
            try wait(for: "the changed files to go") { folders().isEmpty }
            for (version, expected) in [("0.3.5", true), ("0.3.4", true), ("0.3.6", false)] {
                try set(offered, version)
                updater = try start()
                try ask(updater, "check")
                try wait(for: "the check") { phase(updater) == "available" }
                try expect(updater.handle("status")["downloadRefused"] as? Bool == expected, "\(version) after a refused 0.3.5: \(updater.handle("status"))")
            }
            try set(offered, "0.3.5")
            // The same after a click, and the retry downloads it again.
            again = try keep("0.3.5", marker: "changed by another program"); again.tried = true; try again.save(in: updates)
            updater = try start()
            try ask(updater, "check")
            try wait(for: "the check") { phase(updater) == "available" }
            try ask(updater, "install")
            try expect(phase(updater) == "ready", "the kept download is not offered: \(phase(updater))")
            try ask(updater, "complete")
            try wait(for: "the refusal") { phase(updater) == "failed" }
            try expect(message(updater) == "更新失败，原因是安装包里没有完整的 Cage.app，仍在用 0.3.4。解决建议：重试更新，会重新下载安装包。" && kept() == nil, message(updater))
            try ask(updater, "install")
            try wait(for: "another download") { called().last == "app-update download" }
            var ended = false
            if updater.prepareForTermination({ ended = true }) { try wait(for: "the download to end", seconds: 60) { ended } }
            previous = nil

            // A newer version replaces the one that waits.
            let waiting = try keep("0.3.5")
            try set(offered, "0.3.6")
            updater = try start()
            try ask(updater, "check")
            try wait(for: "the newer version") { updater.handle("status")["latestVersion"] as? String == "0.3.6" && phase(updater) == "available" }
            try download(updater)
            try expect(kept()?.version == "0.3.6" && kept()?.folder != waiting.folder, "the newer version was not downloaded")
            try expect(kept()?.tried == false && !refused.holds("0.3.5"), "a download that checked out is not installed at the next start, or still counts as refused")
            try wait(for: "the older download to go") { folders() == [kept()!.folder] }

            // Downloads that do not check out: here, and by the backend's own word.
            try manager.removeItem(at: CagePreparedUpdate.record(in: updates))
            for (what, offer) in [("the App in it", "0.3.6"), ("its digest", "discarded")] {
                refused.clear()
                try set(offered, offer)
                accepts = offer == "discarded"
                updater = try start()
                try ask(updater, "install")
                try wait(for: "the refusal", seconds: 60) { phase(updater) == "failed" }
                // The backend's word is taken once it has ended.
                try wait(for: "a download refused for \(what) not to be fetched again at every start") { refused.holds("0.3.6") }
                try expect(kept() == nil, "a download refused for \(what) was kept")
            }
            accepts = true
            // Quitting in the middle says nothing about the download.
            refused.clear(); try set(offered, "0.3.6")
            updater = try start()
            try ask(updater, "install")
            try wait(for: "the verification", seconds: 60) { phase(updater) == "verifying" }
            var stoppedVerifying = false
            try expect(updater.prepareForTermination { stoppedVerifying = true }, "quitting did not wait for the verification")
            try wait(for: "the end of the verification", seconds: 60) { stoppedVerifying }
            _ = RunLoop.current.run(mode: .default, before: Date().addingTimeInterval(0.2))
            previous = nil
            try expect(!refused.holds("0.3.6"), "a canceled verification counts as a refused download")

            // A version that crashed when it was opened: going back dropped its
            // download. The workbench fetches it again, and only a click installs it.
            try CageUpdateFiles.write(JSONSerialization.data(withJSONObject: ["success": false, "message": failure, "version": "0.3.7"]), to: updates.appendingPathComponent("last-result.json"))
            try set(offered, "0.3.7")
            updater = try start()
            try download(updater)
            try expect(kept()?.version == "0.3.7" && kept()?.tried == true, "a version that failed here is installed again by itself")
            updater = try start()
            try expect(try !atStart(updater) && !called().contains("helper"), "a version that failed here was installed again at the next start")

            // Records that do not hold are dropped, and nothing outside is touched.
            let outside = root.appendingPathComponent("kept/verified-" + UUID().uuidString)
            try CageUpdateFiles.privateDirectory(outside.appendingPathComponent("Cage.app"))
            let linked = "verified-" + UUID().uuidString
            try manager.createSymbolicLink(at: updates.appendingPathComponent(linked), withDestinationURL: outside)
            for folder in ["../" + outside.lastPathComponent, linked, "verified-", "verified-x", "elsewhere", "verified-" + UUID().uuidString] {
                try CagePreparedUpdate(folder: folder, version: "9.9.9", team: team!, unsignedSource: false).save(in: updates)
                updater = try start()
                try expect(try !atStart(updater) && called().isEmpty && !manager.fileExists(atPath: CagePreparedUpdate.record(in: updates).path), "a record of \(folder) was used")
            }
            try Data("{not json".utf8).write(to: CagePreparedUpdate.record(in: updates))
            try expect(try !atStart(try start()) && !manager.fileExists(atPath: CagePreparedUpdate.record(in: updates).path), "a damaged record was used")
            // As after the update, or a newer version installed by hand.
            let old = folders().first { $0 != linked }!
            for version in ["0.3.4", "0.3.3"] {
                try CagePreparedUpdate(folder: old, version: version, team: team!, unsignedSource: false).save(in: updates)
                try expect(try !atStart(try start()) && called().isEmpty && !manager.fileExists(atPath: CagePreparedUpdate.record(in: updates).path), "\(version) was kept for a start of 0.3.4")
            }

            // What earlier runs left goes once the workbench works, but not
            // while a helper needs it or a new version is unconfirmed.
            let backup = "verified-" + UUID().uuidString, acknowledgement = "launch-" + UUID().uuidString + ".json"
            try CageUpdateFiles.privateDirectory(updates.appendingPathComponent(backup + "/previous/Cage.app"))
            try Data().write(to: updates.appendingPathComponent(acknowledgement))
            try CageUpdateFiles.privateDirectory(updates.appendingPathComponent("download-resume"))
            try Data("half".utf8).write(to: updates.appendingPathComponent("download-resume/Cage.dmg.0123456789abcdef.part"))
            try CageUpdateFiles.privateDirectory(updates.appendingPathComponent("verified-by-someone"))
            func entries() -> [String] { ((try? manager.contentsOfDirectory(atPath: updates.path)) ?? []).sorted() }
            let before = entries()
            try withEnvironment(["CAGE_UPDATE_CONFIRMATION": UUID().uuidString]) { try start().markLaunchReady() }
            var helper = CageUpdateLock(updates.appendingPathComponent(backup))
            try expect(helper != nil, "a folder cannot be held")
            try start().markLaunchReady()
            _ = RunLoop.current.run(mode: .default, before: Date().addingTimeInterval(0.3))
            try expect(Set(before).isSubset(of: entries()), "files in use were removed: \(entries())")
            helper = nil
            updater = try start()
            updater.markLaunchReady()
            try wait(for: "leftovers to go, not \(entries())") { entries().filter { !$0.hasSuffix(".txt") } == ["download-resume", "results", "verified-by-someone"] }
            try expect(manager.fileExists(atPath: outside.appendingPathComponent("Cage.app").path), "a link led the cleanup outside")
        }
    }

    // A start of the App while the helper's window shows an update.
    static func heldStarts(in root: URL) throws {
        let updates = root.appendingPathComponent("held/updates")
        try withEnvironment(["CLAUDE_CAGE_CONFIG": root.appendingPathComponent("held/config.json").path, "CAGE_UPDATE_CONFIRMATION": nil]) {
            try expect(!CageUpdateHandoff.bringForward(), "a start ended without an updates folder")
            try CageUpdateFiles.privateDirectory(updates)
            try expect(!CageUpdateHandoff.bringForward(), "a start ended without an update")
            var shown = 0
            let observer = DistributedNotificationCenter.default().addObserver(forName: CageUpdateHandoff.show, object: CageUpdateHandoff.profile, queue: .main) { _ in shown += 1 }
            defer { DistributedNotificationCenter.default().removeObserver(observer) }
            var update = CageUpdateLock(updates)
            try expect(CageUpdateLock(updates) == nil && CageUpdateLock(root.appendingPathComponent("nowhere")) == nil, "two updates hold one folder")
            try expect(CageUpdateHandoff.bringForward(), "a start went on while an update runs")
            try wait(for: "the update window to be asked for") { shown == 1 }
            try withEnvironment(["CAGE_UPDATE_CONFIRMATION": UUID().uuidString]) {
                try expect(!CageUpdateHandoff.bringForward(), "the helper's own start of the new version ended")
            }
            // Held by another process, which ends without letting go.
            update = nil
            try expect(update == nil && !CageUpdateHandoff.bringForward(), "a finished update still holds starts")
        }
    }

    static func helperWindow(in root: URL) throws {
        let backend = root.appendingPathComponent("language/cage")
        try script(#"printf '{"active":"en","messages":{"备份":"Back Up","安装":"Install","失败":"Failed","已完成":"Done","等待":"Waiting"}}'"#, at: backend)
        CageLanguage.refresh(backend)
        try expect(CageLanguage.text("备份") == "Back Up", "the given backend's language was not used")
        // One that hangs, and one that ignores the request to end and leaves a child with its output.
        for hung in ["exec /bin/sleep 30", "trap '' TERM; /bin/sleep 30 & wait"] {
            try script(hung, at: backend)
            let began = Date()
            CageLanguage.refresh(backend, limit: 2)
            try expect(Date().timeIntervalSince(began) < 6 && CageLanguage.text("备份") == "Back Up", "a backend that hangs kept the window from opening: \(hung)")
        }

        var closed = 0, pressed = 0
        let shown = CageUpdateWindow(versions: "0.3.4  →  0.3.5", icon: nil) { closed += 1 }
        func rows(_ view: NSView) -> [String] { view.accessibilityRole() == .staticText && !(view is NSTextField) ? [view.accessibilityValue() as? String ?? ""] : view.subviews.flatMap(rows) }
        func button(_ view: NSView) -> NSButton? { (view as? NSButton) ?? view.subviews.lazy.compactMap(button).first }
        let content = shown.window.contentView!, height = shown.window.frame.height, top = shown.window.frame.maxY
        try expect(rows(content) == ["Back Up 进行中", "停止环境 Waiting", "Install Waiting", "启动新版 Waiting"], "\(rows(content))")
        try expect(!shown.window.styleMask.contains(.closable) && !shown.window.styleMask.contains(.miniaturizable) && button(content)?.isHidden == true, "a running update can be closed")
        shown.show(.install)
        shown.fail("Restored 0.3.4", detail: "x", button: "Open") { pressed += 1 }
        try expect(rows(content) == ["Back Up Done", "停止环境 Done", "Install Failed", "启动新版 Waiting"], "\(rows(content))")
        shown.window.layoutIfNeeded()
        try expect(shown.window.frame.height > height && shown.window.frame.maxY == top && shown.window.styleMask.contains(.closable), "the result has no room, or cannot be closed")
        button(content)?.performClick(nil)
        shown.window.close()
        try expect(pressed == 1 && closed == 1, "the button or closing did nothing: \(pressed) \(closed)")
    }

    // The real helper answers what the App reads, and ends by itself, for a
    // task that is damaged or not its caller's (scripts/test-app-updates.sh).
    static func helperRefusals(in root: URL) throws {
        guard let built = ProcessInfo.processInfo.environment["CAGE_TEST_UPDATE_HELPER"] else { return }
        let directory = root.appendingPathComponent("refusals")
        try CageUpdateFiles.privateDirectory(directory)
        let helper = directory.appendingPathComponent("CageUpdateInstaller"), task = directory.appendingPathComponent("install.json")
        try FileManager.default.copyItem(at: URL(fileURLWithPath: built), to: helper)
        func answer(_ arguments: [String]) throws -> [String: Any] {
            let output = try CageUpdateFiles.run(helper.path, arguments, timeout: 30)
            return try JSONSerialization.jsonObject(with: output) as? [String: Any] ?? [:]
        }
        func refuses(_ arguments: [String], _ reason: String, _ what: String) throws {
            let given = try answer(arguments)
            try expect(given["status"] as? String == "error" && given["reason"] as? String == reason && given["next"] as? String == "重新启动 Cage lite 后重试更新" && given["rejected"] as? Bool == false, "\(what): \(given)")
        }
        try refuses([], "更新任务无效", "no task")
        try refuses([task.path], "更新任务无效", "a missing task")
        try CageUpdateFiles.write(Data("{".utf8), to: task)
        try refuses([task.path], "更新任务无效", "a damaged task")
        let plan = CageUpdatePlan(version: "0.3.5", team: "TEAMTEAM01", target: "/Applications/Cage.app", candidate: directory.appendingPathComponent("Cage.app").path,
            backup: directory.appendingPathComponent("previous/Cage.app").path, parentPID: getpid(), resultPath: root.appendingPathComponent("last-result.json").path)
        try CageUpdateFiles.write(JSONEncoder().encode(plan), to: task)
        try refuses([task.path], "无法确认发起更新的进程", "a task of a process that is no App")
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: directory.path)
        try refuses([task.path], "更新任务无效", "a task others can read")
        try expect(!FileManager.default.fileExists(atPath: plan.backup), "a refused task changed something")
    }

    // The same texts as in ui/src/update-failure-mac.test.mjs.
    static func wording() throws {
        for (error, state, text) in [
            (CageUpdateError("0.3.5 启动后 2 分钟内没有完成启动确认"), "已恢复 0.3.4", "更新失败，原因是 0.3.5 启动后 2 分钟内没有完成启动确认，已恢复 0.3.4。解决建议：重试更新。"),
            (CageUpdateError("新版的 Apple 签名无效，或发布者与当前应用不同（Cage.app，状态码 -67050）", next: CageUpdateError.downloadAgain), "仍在用 0.3.4",
             "更新失败，原因是新版的 Apple 签名无效，或发布者与当前应用不同（Cage.app，状态码 -67050），仍在用 0.3.4。解决建议：重试更新，会重新下载安装包。"),
            (CageUpdateError("无法替换当前应用", next: CageUpdateError.replaceByHand, raw: "cp: error\nOperation not permitted. 不允许的操作。\n"), "仍在用 0.3.4",
             "更新失败，原因是无法替换当前应用，仍在用 0.3.4（最后一条错误：Operation not permitted. 不允许的操作）。解决建议：从发布页下载安装包，替换当前应用。"),
            (CageUpdateError("环境仍在运行。", next: "在工作台停止环境后重试更新"), "", "更新失败，原因是环境仍在运行。解决建议：在工作台停止环境后重试更新。"),
        ] { try expect(error.updateFailure(state) == text, error.updateFailure(state)) }
        // A step names itself, unless its own error already does; a full disk is
        // named whatever the step.
        func thrown(_ error: Error) -> CageUpdateError {
            do { try CageUpdateFiles.step("无法备份当前应用", next: "x") { throw error } } catch { return CageUpdateError(error) }
            return CageUpdateError("nothing thrown")
        }
        let denied = thrown(CocoaError(.fileWriteNoPermission))
        try expect(denied.message == "无法备份当前应用" && denied.next == "x" && !denied.raw.isEmpty, "\(denied)")
        try expect(thrown(CageUpdateError("更新任务无效")).message == "更新任务无效", "a reason was replaced")
        try expect(thrown(CocoaError(.fileWriteOutOfSpace)).message == "磁盘空间不足" && thrown(POSIXError(.ENOSPC)).message == "磁盘空间不足", "a full disk is not named")
        // The tools' own last line is quoted.
        do {
            _ = try CageUpdateFiles.run("/bin/sh", ["-c", "echo first; echo 'source=Unnotarized Developer ID'; exit 3"], failure: CageUpdateError("新版没有通过 macOS 的安全检查"))
            throw CageUpdateError("TEST FAILED: a failed tool passed")
        } catch { try expect((error as? CageUpdateError)?.raw == "source=Unnotarized Developer ID", "\(error)") }
    }
}
