import Cocoa
import Darwin

@main
final class CageUpdateInstaller: NSObject, NSApplicationDelegate {
    private var plan: CageUpdatePlan!
    private var directory: URL!
    private var manager = FileManager.default
    private var committed = false
    private var didReplace = false
    private var packageRejected = false
    private var originalVersion = ""
    // Held while the files in directory are needed.
    private var filesLock: CageUpdateLock?
    // The window belongs to the main thread. The work only tells it what
    // happens: a slow window, or none, changes nothing about the update.
    private var window: CageUpdateWindow?
    private var step = CageUpdateStep.backup
    private var ended = false
    // Held while the window shows the update in progress (CageUpdateHandoff).
    private var startsLock: CageUpdateLock?
    private var dock = false

    static func main() {
        CageProfile.pinEnvironment()
        let app = NSApplication.shared
        let delegate = CageUpdateInstaller(); app.delegate = delegate
        app.setActivationPolicy(.accessory)
        withExtendedLifetime(delegate) { app.run() }
    }
    func applicationDidFinishLaunching(_ notification: Notification) {
        DispatchQueue.global(qos: .userInitiated).async {
            do {
                try self.readPlan()
                DispatchQueue.main.async {
                    if CageUpdateFiles.isReplaceable(URL(fileURLWithPath: self.plan.target)) { self.prepare() }
                    else {
                        NSWorkspace.shared.requestAuthorization(to: .replaceFile) { authorization, _ in
                            DispatchQueue.main.async {
                                guard let authorization else { self.finishBeforeCommit(CageUpdateError("没有得到替换应用的许可", next: "重试更新，并在 macOS 询问时允许")); return }
                                self.manager = FileManager(authorization: authorization)
                                self.prepare()
                            }
                        }
                    }
                }
            } catch { self.finishBeforeCommit(error) }
        }
    }
    private func readPlan() throws {
        let invalid = CageUpdateError("更新任务无效", next: "重新启动 Cage lite 后重试更新")
        guard CommandLine.arguments.count == 2 else { throw invalid }
        let location = URL(fileURLWithPath: CommandLine.arguments[1]).resolvingSymlinksInPath()
        directory = location.deletingLastPathComponent()
        guard let attributes = try? FileManager.default.attributesOfItem(atPath: directory.path),
              (attributes[.ownerAccountID] as? NSNumber)?.uint32Value == getuid(),
              ((attributes[.posixPermissions] as? NSNumber)?.intValue ?? 0) & 0o077 == 0,
              let data = try? Data(contentsOf: location), data.count <= 16384,
              let read = try? JSONDecoder().decode(CageUpdatePlan.self, from: data) else { throw invalid }
        plan = read
        filesLock = CageUpdateLock(directory)
        guard plan.parentPID == getppid(), let running = NSRunningApplication(processIdentifier: plan.parentPID),
              running.bundleURL?.resolvingSymlinksInPath().path == plan.target else { throw CageUpdateError("无法确认发起更新的进程", next: "重新启动 Cage lite 后重试更新") }
        let selfURL = URL(fileURLWithPath: CommandLine.arguments[0]).resolvingSymlinksInPath()
        let expectedTeam = plan.unsignedSource ? cageOfficialAppleTeamID : try CageUpdateFiles.signingInfo(selfURL, bundle: false, currentApp: true)
        guard plan.team == expectedTeam else { throw CageUpdateError("新版的发布者与当前应用不同", next: CageUpdateError.downloadAgain) }
        let target = URL(fileURLWithPath: plan.target)
        guard URL(fileURLWithPath: plan.candidate).resolvingSymlinksInPath().path == directory.appendingPathComponent("Cage.app").path,
              plan.backup == directory.appendingPathComponent("previous/" + target.lastPathComponent).path,
              plan.resultPath == directory.deletingLastPathComponent().appendingPathComponent("last-result.json").path,
              selfURL.deletingLastPathComponent() == directory else { throw invalid }
        guard target == target.resolvingSymlinksInPath(), target.pathExtension == "app", !target.path.hasPrefix("/Volumes/"),
              !plan.unsignedSource || CageUpdateFiles.isInstalledApplicationsPath(target) else { throw CageUpdateError.misplaced }
        if plan.unsignedSource { try CageUpdateFiles.verifyUnsignedAppIdentity(target) }
        else { _ = try CageUpdateFiles.signingInfo(target, bundle: true, expectedTeam: expectedTeam, currentApp: true) }
        guard let current = CageUpdateFiles.infoPlist(target)?["CageVersion"] as? String else { throw CageUpdateError("当前应用不是完整的 Cage lite", next: CageUpdateError.replaceByHand) }
        // Another copy was installed while this App ran.
        guard CageUpdateVersion.isNewer(plan.version, than: current) else { throw CageUpdateError("已安装 \(current)，不需要这次更新", next: "重新启动 Cage lite") }
        originalVersion = current
        do { try CageUpdateFiles.verifyApp(URL(fileURLWithPath: plan.candidate), version: plan.version, team: expectedTeam) }
        catch { packageRejected = true; throw error }
    }
    private func prepare() {
        openWindow()
        DispatchQueue.global(qos: .userInitiated).async {
            do {
                try self.backUp()
                self.show(.stopEnvironment)
                self.send(["status": "ready"])
                let command = FileHandle.standardInput.readDataToEndOfFile()
                guard command == Data("COMMIT\n".utf8) else { self.exitHelper(); return }
                self.committed = true
                self.show(.install)
                // NSRunningApplication.isTerminated does not refresh reliably in
                // an accessory helper without KVO; reparenting is kernel-atomic.
                guard CageUpdateFiles.waitForParentExit(self.plan.parentPID, timeout: 90) else { throw CageUpdateError("Cage lite 90 秒内没有退出", next: "重新启动 Cage lite 后重试更新") }
                DispatchQueue.main.async { self.inDock(true); self.window?.raise() }
                try self.replace()
                DispatchQueue.main.async { self.openInstalled() }
            } catch {
                guard self.committed else { self.finishBeforeCommit(error); return }
                if self.didReplace || CageUpdateFiles.parentHasExited(self.plan.parentPID) { self.recover(CageUpdateError(error)) }
                // The original App is still running and nothing was replaced.
                else { self.finish(CageUpdateError(error), restored: false) }
            }
        }
    }
    private func backUp() throws {
        let target = URL(fileURLWithPath: plan.target), backup = URL(fileURLWithPath: plan.backup)
        try CageUpdateFiles.step("无法备份当前应用", next: "检查磁盘空间和目录权限后重试更新，或用完整安装包更新") {
            try? FileManager.default.removeItem(at: backup.deletingLastPathComponent())
            try CageUpdateFiles.privateDirectory(backup.deletingLastPathComponent())
            try FileManager.default.copyItem(at: target, to: backup)
        }
        if plan.unsignedSource { try CageUpdateFiles.verifyUnsignedAppIdentity(backup, version: originalVersion) }
        else { _ = try CageUpdateFiles.signingInfo(backup, bundle: true, expectedTeam: plan.team, currentApp: true) }
    }
    private func replace() throws {
        let target = URL(fileURLWithPath: plan.target)
        let candidate = URL(fileURLWithPath: plan.candidate)
        if plan.unsignedSource {
            try CageUpdateFiles.verifyUnsignedAppIdentity(target, version: originalVersion)
        } else {
            _ = try CageUpdateFiles.signingInfo(target, bundle: true, expectedTeam: plan.team, currentApp: true)
        }
        try CageUpdateFiles.verifyApp(candidate, version: plan.version, team: plan.team)
        try CageUpdateFiles.replaceAndVerify(target: target, candidate: candidate, backup: URL(fileURLWithPath: plan.backup), manager: manager, onReplace: { self.didReplace = true }) {
            try CageUpdateFiles.verifyApp($0, version: plan.version, team: plan.team)
        }
    }
    private func openInstalled() {
        show(.startNew)
        let configuration = NSWorkspace.OpenConfiguration()
        configuration.activates = true
        configuration.createsNewApplicationInstance = true
        let token = UUID().uuidString
        var environment = inheritedProfile(); environment["CAGE_UPDATE_CONFIRMATION"] = token
        configuration.environment = environment
        NSWorkspace.shared.openApplication(at: URL(fileURLWithPath: plan.target), configuration: configuration) { app, error in
            guard error == nil, let app else { self.recover(CageUpdateError("\(self.plan.version) 无法启动", raw: error?.localizedDescription ?? "")); return }
            // The new version's own icon is there now.
            DispatchQueue.main.async { self.inDock(false) }
            let monitor = CageUpdateProcessMonitor(pid: app.processIdentifier)
            let acknowledgement = URL(fileURLWithPath: self.plan.resultPath).deletingLastPathComponent().appendingPathComponent("launch-\(token).json")
            DispatchQueue.global(qos: .utility).async {
                let deadline = CageUpdateDeadline(120)
                while !monitor.hasExited && !deadline.passed {
                    if let data = try? Data(contentsOf: acknowledgement), data.count < 1024,
                       let value = try? JSONSerialization.jsonObject(with: data) as? [String: String], value["version"] == self.plan.version {
                        try? FileManager.default.removeItem(at: acknowledgement)
                        self.succeed(); return
                    }
                    Thread.sleep(forTimeInterval: 0.2)
                }
                if monitor.hasExited { self.recover(CageUpdateError("\(self.plan.version) 启动后就退出了")); return }
                DispatchQueue.main.async { _ = app.terminate() }
                let reason = "\(self.plan.version) 启动后 2 分钟内没有完成启动确认"
                // One that hangs before its first window has nothing to lose.
                if !monitor.waitForExit(timeout: 10), !app.isFinishedLaunching { _ = app.forceTerminate() }
                if monitor.waitForExit(timeout: 5) { self.recover(CageUpdateError(reason)) }
                // It asks before it quits: its window works and may be in use.
                else { self.finish(CageUpdateError(reason, next: "重新启动 Cage lite"), restored: false, version: self.plan.version) }
            }
        }
    }
    private func inheritedProfile() -> [String: String] {
        if let path = ProcessInfo.processInfo.environment["CLAUDE_CAGE_CONFIG"] { return ["CLAUDE_CAGE_CONFIG": path] }
        return [:]
    }
    private func recover(_ failure: CageUpdateError) {
        DispatchQueue.main.async { self.window?.setStatus(CageLanguage.format("正在恢复 {0}", self.originalVersion)) }
        DispatchQueue.global(qos: .userInitiated).async {
            let target = URL(fileURLWithPath: self.plan.target), backup = URL(fileURLWithPath: self.plan.backup)
            func verifyOriginal(_ app: URL) throws {
                try CageUpdateFiles.verifyInstalledOriginal(app, version: self.originalVersion, team: self.plan.team, unsignedSource: self.plan.unsignedSource)
            }
            var backupIntact = false
            do {
                let originalIntact = (try? verifyOriginal(target)) != nil
                let replaced = self.didReplace || !originalIntact
                if replaced {
                    try verifyOriginal(backup); backupIntact = true
                    // A failed target may contain invalid executables. Use only
                    // the verified original controller to release the backend.
                    // It also stops an environment the new version started.
                    let answer = try CageUpdateFiles.handOff(backup.appendingPathComponent("Contents/Resources/cage"), stop: true, timeout: 300)
                    guard answer.status == "prepared" else { throw CageUpdateError("backend not released: " + answer.message) }
                    if !originalIntact { try CageUpdateFiles.restore(backup: backup, target: target, manager: self.manager) }
                    try verifyOriginal(target)
                }
                self.finish(failure, restored: replaced)
            } catch { self.finishIncomplete(failure, recovery: CageUpdateError(error), backup: backupIntact ? backup : nil) }
        }
    }
    private func succeed() {
        record(success: true, message: "Cage lite 已更新至 \(plan.version)")
        try? FileManager.default.removeItem(at: directory)
        DispatchQueue.main.async {
            self.endProgress()
            if let window = self.window { window.hide { self.exitHelper() } } else { self.exitHelper() }
        }
    }

    // An App that can be opened is in place. The window keeps the result and
    // offers to open it; without a window it opens at once.
    private func finish(_ failure: CageUpdateError, restored: Bool, version: String? = nil) {
        let message = failure.updateFailure((restored ? "已恢复 " : "仍在用 ") + (version ?? originalVersion))
        record(success: false, message: message)
        if version == nil { cleanFailedTask() }
        DispatchQueue.main.async {
            self.endProgress()
            let result = restored ? CageLanguage.format("已恢复 {0}", self.originalVersion) : CageLanguage.format("已保留 {0}", version ?? self.originalVersion)
            guard let window = self.window else {
                // One that still runs shows the failure itself when it is started again.
                let running = version != nil || !CageUpdateFiles.parentHasExited(self.plan.parentPID)
                if running { self.exitHelper() } else { self.openApp(result, message, newInstance: true) }
                return
            }
            window.fail(result, detail: message, button: CageLanguage.text("打开 Cage lite")) {
                window.hide()
                // By then it may have been opened another way.
                self.openApp(result, message, newInstance: false)
            }
            self.showResult()
        }
    }
    // No App known to work is in place. The backup is, unless it changed too.
    private func finishIncomplete(_ failure: CageUpdateError, recovery: CageUpdateError, backup: URL?) {
        let target = URL(fileURLWithPath: plan.target)
        let next = backup.map { "退出 Cage lite，用备份 \($0.path) 替换 \(target.path)" } ?? "从发布页下载安装包，重新安装 Cage lite"
        let message = CageUpdateError(failure.message, next: next, raw: recovery.raw).updateFailure("自动恢复未完成")
        record(success: false, message: message, recovery: recovery.message)
        DispatchQueue.main.async {
            self.endProgress()
            let result = CageLanguage.text("恢复未完成")
            let folder = FileManager.default.displayName(atPath: target.deletingLastPathComponent().path)
            let note = backup == nil ? CageLanguage.text("从发布页下载安装包，重新安装 Cage lite。") : CageLanguage.format("退出 Cage lite，把备份拖到“{0}”文件夹，替换那里的应用。", folder)
            guard let window = self.window else { self.alert(result, note + "\n\n" + message); self.exitHelper(); return }
            window.fail(result, detail: message, note: note, button: backup == nil ? CageLanguage.text("确定") : CageLanguage.text("在访达中显示备份")) {
                if let backup { NSWorkspace.shared.activateFileViewerSelecting([backup]) } else { self.exitHelper() }
            }
            self.showResult()
        }
    }
    private func openApp(_ result: String, _ message: String, newInstance: Bool) {
        let configuration = NSWorkspace.OpenConfiguration()
        configuration.activates = true
        configuration.createsNewApplicationInstance = newInstance
        configuration.environment = inheritedProfile()
        NSWorkspace.shared.openApplication(at: URL(fileURLWithPath: plan.target), configuration: configuration) { app, _ in
            DispatchQueue.main.async {
                if app == nil { self.alert(result, message) }
                self.exitHelper()
            }
        }
    }
    private func alert(_ title: String, _ message: String) {
        let alert = NSAlert(); alert.messageText = title; alert.informativeText = message; alert.runModal()
    }

    // The installed backend gives the interface language, before anything changes.
    private func openWindow() {
        let target = URL(fileURLWithPath: plan.target), versions = originalVersion + "  →  " + plan.version
        DispatchQueue.global(qos: .userInitiated).async {
            CageLanguage.refresh(target.appendingPathComponent("Contents/Resources/cage"))
            DispatchQueue.main.async {
                guard !self.ended else { return }
                // The appearance chosen in the App, as Cage.swift applies it.
                let mode = UserDefaults(suiteName: cageUpdateBundleID)?.dictionary(forKey: "cage.windowAppearance")?["mode"] as? String ?? "system"
                NSApp.appearance = mode == "system" ? nil : NSAppearance(named: mode == "dark" ? .darkAqua : .aqua)
                let icon = NSWorkspace.shared.icon(forFile: target.path)
                NSApp.applicationIconImage = icon
                let window = CageUpdateWindow(versions: versions, icon: icon) { self.exitHelper() }
                self.window = window
                window.show(self.step)
                self.startsLock = CageUpdateLock(CageProfile.updates)
                DistributedNotificationCenter.default().addObserver(forName: CageUpdateHandoff.show, object: CageUpdateHandoff.profile, queue: .main) { _ in
                    if self.startsLock != nil { window.raise() }
                }
                // The App is still there, waiting for this helper.
                window.present()
            }
        }
    }
    private func show(_ step: CageUpdateStep) {
        DispatchQueue.main.async {
            self.step = step; self.window?.show(step)
            if self.dock { CageDockMark.show(progress: step.progress) }
        }
    }
    // The App's icon leaves the Dock with the App, while its update goes on:
    // this helper keeps one there, with the progress. Without a window there
    // would be nothing behind it.
    private func inDock(_ shown: Bool) {
        guard shown != dock, window != nil else { return }
        dock = shown
        CageDockMark.show(progress: shown ? step.progress : nil)
        NSApp.setActivationPolicy(shown ? .regular : .accessory)
    }
    // From here a start of the App runs as usual.
    private func endProgress() { ended = true; startsLock = nil }
    // The result waits in the window: an icon to find it by, without the
    // progress, that bounces once if another App is in front.
    private func showResult() {
        // One that still runs has its own icon.
        if !NSWorkspace.shared.runningApplications.contains(where: { $0.bundleURL?.resolvingSymlinksInPath().path == plan.target }) { inDock(true) }
        CageDockMark.show(progress: nil)
        window?.raise()
        NSApp.requestUserAttention(.informationalRequest)
    }

    private func record(success: Bool, message: String, recovery: String = "") {
        var result: [String: Any] = ["success": success, "message": message, "version": plan.version]
        // Only for whoever diagnoses it.
        if !recovery.isEmpty { result["recovery"] = recovery }
        guard let data = try? JSONSerialization.data(withJSONObject: result) else { return }
        try? CageUpdateFiles.write(data, to: URL(fileURLWithPath: plan.resultPath))
    }
    // The original App is in place, so its backup goes. A download that was not
    // used stays for the next attempt.
    private func cleanFailedTask() {
        if FileManager.default.fileExists(atPath: plan.candidate) { CageUpdateFiles.removePreparation(directory) }
        else { try? FileManager.default.removeItem(at: directory) }
        filesLock = nil
    }
    private func finishBeforeCommit(_ error: Error) {
        let failure = CageUpdateError(error)
        send(["status": "error", "reason": failure.message, "next": failure.next, "raw": failure.raw, "rejected": packageRejected])
        exitHelper()
    }
    private func send(_ value: [String: Any]) {
        if var data = try? JSONSerialization.data(withJSONObject: value) { data.append(10); try? FileHandle.standardOutput.write(contentsOf: data) }
    }
    private func exitHelper() { DispatchQueue.main.async { NSApp.terminate(nil) } }
}
