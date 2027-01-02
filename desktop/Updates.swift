import Cocoa
import CryptoKit
import Security
import Darwin

let cageUpdateBundleID = "io.github.lee-xeo.claude-cage"
// Pinned official Apple Developer ID Team for eligible unsigned source builds
// upgrading in-place to the official signed release. Signed installs always
// pin strictly to their own running Team ID.
let cageOfficialAppleTeamID = "WBR2J2NFHN"

enum CageProfile {
    static var clientOnly: Bool { Bundle.main.object(forInfoDictionaryKey: "CageClientOnly") as? Bool == true }
    static var intelMacTest: Bool { Bundle.main.bundleIdentifier == cageUpdateBundleID + ".intel-macos-test" }
    static func configURL() -> URL {
        if let path = ProcessInfo.processInfo.environment["CLAUDE_CAGE_CONFIG"], !path.isEmpty {
            return URL(fileURLWithPath: path).standardizedFileURL
        }
        if intelMacTest {
            return FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".claude-cage-intel-test/config.json")
        }
        return FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(clientOnly ? ".claude-cage/client/config.json" : ".claude-cage/config.json")
    }

    // Private downloads, plans and results of App updates.
    static var updates: URL { configURL().deletingLastPathComponent().appendingPathComponent("updates", isDirectory: true) }

    // Every helper and relaunched app inherits the same absolute profile, even
    // when its working directory differs from the original launch directory.
    static func pinEnvironment() { setenv("CLAUDE_CAGE_CONFIG", configURL().path, 1) }
}

final class CageUpdateValidation {
    private let lock = NSLock()
    private let completion = DispatchGroup()
    private var cancelled = false
    private var process: Process?

    init() { completion.enter() }
    func checkCancellation() throws {
        lock.lock(); defer { lock.unlock() }
        if cancelled { throw CageUpdateError("更新验证已取消") }
    }
    func start(_ value: Process) throws {
        lock.lock(); defer { lock.unlock() }
        if cancelled { throw CageUpdateError("更新验证已取消") }
        try value.run()
        process = value
    }
    func released(_ value: Process) {
        lock.lock(); defer { lock.unlock() }
        if process === value { process = nil }
    }
    func cancel() {
        lock.lock(); cancelled = true; let active = process; lock.unlock()
        if let active { CageUpdateFiles.stop(active) }
    }
    func finish() { completion.leave() }
    func wait() { completion.wait() }
}

/// Why something stopped. A failed update is worded from it: message is the
/// reason after 「原因是」, next what the user can do, raw the system's own words.
struct CageUpdateError: LocalizedError {
    static let downloadAgain = "重试更新，会重新下载安装包"
    static let replaceByHand = "从发布页下载安装包，替换当前应用"
    static let misplaced = CageUpdateError("Cage lite 不在“应用程序”文件夹里", next: "退出 Cage lite，把它拖到“应用程序”文件夹，再打开重试更新")
    private static let ends = CharacterSet(charactersIn: "。；").union(.whitespacesAndNewlines)

    let message: String
    let next: String
    let raw: String
    var errorDescription: String? { message }
    init(_ message: String, next: String = "重试更新", raw: String = "") {
        self.message = message; self.next = next
        // The card quotes one short line: the last.
        let line = raw.split(whereSeparator: \.isNewline).last { !$0.allSatisfy(\.isWhitespace) } ?? ""
        self.raw = String(line.prefix(120)).trimmingCharacters(in: Self.ends)
    }

    // An error of the system reads as the step it stopped. A full disk is named
    // whatever the step was.
    init(_ error: Error, during reason: String = "读写更新文件时出错", next: String = "重试更新") {
        if let known = error as? CageUpdateError { self = known; return }
        if (error as? CocoaError)?.code == .fileWriteOutOfSpace || (error as? POSIXError)?.code == .ENOSPC {
            self.init("磁盘空间不足", next: "腾出磁盘空间后重试更新"); return
        }
        self.init(reason, next: next, raw: error.localizedDescription)
    }

    // A failed update in the three-part wording the interface splits back
    // (ui/src/failure-text.mjs), as UpdateFailure in windows/UpdateInstaller.cs:
    // 「更新失败，原因是{reason}，{仍在用 / 已恢复 版本}（最后一条错误：{raw}）。解决建议：{next}。」
    func updateFailure(_ state: String) -> String {
        let reason = message.trimmingCharacters(in: Self.ends)
        // A space between Chinese and a Latin word or a number.
        let gap = reason.first.map { $0.isASCII && ($0.isLetter || $0.isNumber) } == true ? " " : ""
        return "更新失败，原因是" + gap + reason + (state.isEmpty ? "" : "，" + state) + (raw.isEmpty ? "" : "（最后一条错误：\(raw)）") + "。解决建议：" + next + "。"
    }
}

struct CageUpdatePlan: Codable {
    let version: String
    let team: String
    let target: String
    let candidate: String
    let backup: String
    let parentPID: Int32
    let resultPath: String
    let unsignedSource: Bool

    init(version: String, team: String, target: String, candidate: String, backup: String, parentPID: Int32, resultPath: String, unsignedSource: Bool = false) {
        self.version = version
        self.team = team
        self.target = target
        self.candidate = candidate
        self.backup = backup
        self.parentPID = parentPID
        self.resultPath = resultPath
        self.unsignedSource = unsignedSource
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        version = try container.decode(String.self, forKey: .version)
        team = try container.decode(String.self, forKey: .team)
        target = try container.decode(String.self, forKey: .target)
        candidate = try container.decode(String.self, forKey: .candidate)
        backup = try container.decode(String.self, forKey: .backup)
        parentPID = try container.decode(Int32.self, forKey: .parentPID)
        resultPath = try container.decode(String.self, forKey: .resultPath)
        unsignedSource = try container.decodeIfPresent(Bool.self, forKey: .unsignedSource) ?? false
    }
}

enum CageUpdateVersion {
    static func isNewer(_ candidate: String, than current: String) -> Bool {
        func parts(_ text: String) -> ([Int], [String])? {
            guard text.range(of: "^(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\\.[0-9A-Za-z-]+)*)?$", options: .regularExpression) != nil else { return nil }
            let sections = text.split(separator: "-", maxSplits: 1).map(String.init)
            let numbers = sections[0].split(separator: ".").compactMap { Int($0) }
            guard numbers.count == 3 else { return nil }
            let pre = sections.count == 2 ? sections[1].split(separator: ".").map(String.init) : []
            if pre.contains(where: { $0.count > 1 && $0.first == "0" && $0.allSatisfy(\.isNumber) }) { return nil }
            return (numbers, pre)
        }
        guard let (a, ap) = parts(candidate), let (b, bp) = parts(current) else { return false }
        for i in 0..<3 where a[i] != b[i] { return a[i] > b[i] }
        if ap.isEmpty || bp.isEmpty { return ap.isEmpty && !bp.isEmpty }
        for i in 0..<min(ap.count, bp.count) where ap[i] != bp[i] {
            let x = ap[i], y = bp[i], xn = x.allSatisfy(\.isNumber), yn = y.allSatisfy(\.isNumber)
            if xn && yn { return x.count == y.count ? x > y : x.count > y.count }
            if xn != yn { return !xn }
            return x > y
        }
        return ap.count > bp.count
    }
}

/// A time limit of an update. The time the Mac sleeps does not count.
struct CageUpdateDeadline {
    private let end: DispatchTime
    init(_ seconds: TimeInterval) { end = .now() + seconds }
    var remaining: TimeInterval {
        let now = DispatchTime.now()
        return now < end ? TimeInterval(end.uptimeNanoseconds - now.uptimeNanoseconds) / 1_000_000_000 : 0
    }
    var passed: Bool { remaining == 0 }
}

/// A version written down in the updates folder, for later starts.
struct CageUpdateRecord {
    let url: URL
    // Whether it names version, or a later one.
    func holds(_ version: String) -> Bool {
        guard let file = try? FileHandle(forReadingFrom: url) else { return false }
        defer { try? file.close() }
        guard let data = try? file.read(upToCount: 256) else { return false }
        let recorded = String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
        return !recorded.isEmpty && (recorded == version || CageUpdateVersion.isNewer(recorded, than: version))
    }
    @discardableResult func write(_ version: String) -> Bool { (try? CageUpdateFiles.write(Data(version.utf8), to: url)) != nil }
    func clear() { try? FileManager.default.removeItem(at: url) }
}

enum CageUpdateFiles {
    static func parentHasExited(_ parentPID: pid_t) -> Bool {
        getppid() != parentPID
    }
    static func waitForParentExit(_ parentPID: pid_t, timeout: TimeInterval) -> Bool {
        let deadline = CageUpdateDeadline(timeout)
        while !parentHasExited(parentPID) && !deadline.passed {
            Thread.sleep(forTimeInterval: 0.05)
        }
        return parentHasExited(parentPID)
    }
    // An App can be replaced only by one on its own volume, and a home folder
    // can be on another. body gets app itself, or else a copy beside target.
    static func onVolume<T>(of target: URL, _ app: URL, _ body: (URL) throws -> T) throws -> T {
        let folder = target.deletingLastPathComponent()
        func volume(_ url: URL) -> NSObject? { (try? url.resourceValues(forKeys: [.volumeIdentifierKey]))?.volumeIdentifier as? NSObject }
        if let one = volume(app), let other = volume(folder), one.isEqual(other) { return try body(app) }
        let temporary = try FileManager.default.url(for: .itemReplacementDirectory, in: .userDomainMask, appropriateFor: folder, create: true)
        defer { try? FileManager.default.removeItem(at: temporary) }
        let copy = temporary.appendingPathComponent(app.lastPathComponent)
        try FileManager.default.copyItem(at: app, to: copy)
        return try body(copy)
    }
    static func restore(backup: URL, target: URL, manager: FileManager) throws {
        let copy = backup.deletingLastPathComponent().appendingPathComponent("restore-" + UUID().uuidString + ".app")
        try FileManager.default.copyItem(at: backup, to: copy)
        defer { try? FileManager.default.removeItem(at: copy) }
        try onVolume(of: target, copy) {
            if FileManager.default.fileExists(atPath: target.path) {
                _ = try manager.replaceItemAt(target, withItemAt: $0, backupItemName: nil, options: [.usingNewMetadataOnly])
            } else {
                try manager.moveItem(at: $0, to: target)
            }
        }
    }
    static func replaceAndVerify(target: URL, candidate: URL, backup: URL, manager: FileManager, onReplace: () -> Void = {}, restoreOriginal: (() throws -> Void)? = nil, verify: (URL) throws -> Void) throws {
        do {
            _ = try step("无法替换当前应用", next: CageUpdateError.replaceByHand) {
                try onVolume(of: target, candidate) { try manager.replaceItemAt(target, withItemAt: $0, backupItemName: nil, options: [.usingNewMetadataOnly]) }
            }
            onReplace()
            try verify(target)
        } catch {
            // The caller looks at what is installed now, also when this fails.
            if let restoreOriginal { try? restoreOriginal() }
            else { try? restore(backup: backup, target: target, manager: manager) }
            throw error
        }
    }
    // Runs one step of an update, whose system errors then read as reason.
    static func step<T>(_ reason: String, next: String = "重试更新", _ body: () throws -> T) throws -> T {
        do { return try body() } catch { throw CageUpdateError(error, during: reason, next: next) }
    }
    static func isPlainDirectory(_ url: URL) -> Bool {
        let values = try? url.resourceValues(forKeys: [.isSymbolicLinkKey, .isDirectoryKey])
        return values?.isDirectory == true && values?.isSymbolicLink != true
    }
    static func privateDirectory(_ url: URL) throws {
        try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
        guard isPlainDirectory(url) else { throw CageUpdateError("更新文件夹不是普通文件夹", next: "删除配置文件夹里的 updates 后重试更新") }
        try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
    }
    static func write(_ data: Data, to url: URL) throws {
        try data.write(to: url, options: .atomic)
        try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: url.path)
    }
    static func digest(_ url: URL, validation: CageUpdateValidation? = nil) throws -> String {
        let file = try FileHandle(forReadingFrom: url)
        defer { try? file.close() }
        var hash = SHA256()
        while let data = try file.read(upToCount: 1024 * 1024), !data.isEmpty { try validation?.checkCancellation(); hash.update(data: data) }
        return hash.finalize().map { String(format: "%02x", $0) }.joined()
    }
    static func stop(_ process: Process) {
        guard process.isRunning else { return }
        process.terminate()
        DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + 2) {
            if process.isRunning { Darwin.kill(process.processIdentifier, SIGKILL) }
        }
    }
    static func run(_ executable: String, _ arguments: [String], timeout: TimeInterval = 90, validation: CageUpdateValidation? = nil, failure: CageUpdateError = CageUpdateError("macOS 没有完成对新版的检查")) throws -> Data {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: executable)
        process.arguments = arguments
        let pipe = Pipe(); process.standardOutput = pipe; process.standardError = pipe
        let expiration = DispatchWorkItem { stop(process) }
        if let validation { try validation.start(process) } else { try process.run() }
        defer { validation?.released(process) }
        DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + timeout, execute: expiration)
        let data = pipe.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit(); expiration.cancel()
        try validation?.checkCancellation()
        guard process.terminationStatus == 0, data.count <= 1024 * 1024 else {
            throw CageUpdateError(failure.message, next: failure.next, raw: String(decoding: data.suffix(4096), as: UTF8.self))
        }
        return data
    }
    // Asks a backend to make way for an update: prepared once it has quit with
    // no environment running, stop_required while one runs, else its own message.
    static func handOff(_ cage: URL, stop: Bool = false, timeout: TimeInterval, validation: CageUpdateValidation? = nil) throws -> (status: String, message: String) {
        let process = Process()
        process.executableURL = cage
        process.arguments = ["prepare-update", "--json"] + (stop ? ["--stop"] : [])
        let output = Pipe(); process.standardOutput = output; process.standardError = FileHandle.nullDevice
        let unknown = CageUpdateError("无法确认环境已停止", next: "在工作台停止环境后重试更新")
        let expiration = DispatchWorkItem { CageUpdateFiles.stop(process) }
        do { if let validation { try validation.start(process) } else { try process.run() } }
        catch { throw CageUpdateError(error, during: unknown.message, next: unknown.next) }
        defer { validation?.released(process) }
        DispatchQueue.global(qos: .utility).asyncAfter(deadline: .now() + timeout, execute: expiration)
        let data = output.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit(); expiration.cancel()
        try validation?.checkCancellation()
        guard data.count <= 16384, let result = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any], let status = result["status"] as? String,
              status != "prepared" || process.terminationStatus == 0 else { throw unknown }
        return (status, result["message"] as? String ?? "")
    }
    // What keeps the backend from making way, from its answer stop_required. It
    // names the condition last (desktop.go, control_lifecycle.go), or none.
    static func refusal(_ message: String) -> CageUpdateError {
        let condition = message.range(of: "当前原因：").map { message[$0.upperBound...].trimmingCharacters(in: CharacterSet(charactersIn: "。")) } ?? ""
        let running = "环境仍在运行"
        if condition.isEmpty || condition == running { return CageUpdateError(running, next: "在工作台停止环境后重试更新") }
        return CageUpdateError(condition, next: condition.hasPrefix("无法确认环境") ? "在工作台停止环境后重试更新" : "稍后重试更新")
    }
    static func signingInfo(_ url: URL, bundle: Bool, expectedTeam: String? = nil, currentApp: Bool = false) throws -> String {
        var code: SecStaticCode?
        let next = currentApp ? CageUpdateError.replaceByHand : CageUpdateError.downloadAgain
        guard SecStaticCodeCreateWithPath(url as CFURL, [], &code) == errSecSuccess, let code else {
            throw CageUpdateError(currentApp ? "无法读取当前应用的 Apple 签名" : "无法读取新版的 Apple 签名", next: next)
        }
        var requirement: SecRequirement?
        let identity = bundle ? " and identifier \"\(cageUpdateBundleID)\"" : ""
        let team = expectedTeam.map { " and certificate leaf[subject.OU] = \"\($0)\"" } ?? ""
        let expression = "anchor apple generic and certificate 1[field.1.2.840.113635.100.6.2.6] exists and certificate leaf[field.1.2.840.113635.100.6.1.13] exists\(identity)\(team)"
        guard SecRequirementCreateWithString(expression as CFString, [], &requirement) == errSecSuccess else { throw CageUpdateError("macOS 无法检查 Apple 签名", next: "重新启动这台 Mac 后重试更新") }
        let flags = SecCSFlags(rawValue: kSecCSStrictValidate | kSecCSCheckAllArchitectures | kSecCSCheckNestedCode)
        let status = SecStaticCodeCheckValidity(code, flags, requirement)
        guard status == errSecSuccess else {
            throw CageUpdateError(currentApp ? "当前应用的 Apple 签名无法验证（状态码 \(status)）"
                : "新版的 Apple 签名无效，或发布者与当前应用不同（\(url.lastPathComponent)，状态码 \(status)）", next: next)
        }
        var information: CFDictionary?
        guard SecCodeCopySigningInformation(code, SecCSFlags(rawValue: kSecCSSigningInformation), &information) == errSecSuccess,
              let info = information as? [String: Any], let actual = info[kSecCodeInfoTeamIdentifier as String] as? String,
              actual.range(of: "^[A-Z0-9]{10}$", options: .regularExpression) != nil else { throw CageUpdateError(currentApp ? "当前应用的签名里没有发布者" : "新版的签名里没有发布者", next: next) }
        if let expectedTeam, actual != expectedTeam { throw CageUpdateError("新版的发布者与当前应用不同", next: next) }
        return actual
    }
    static func isInstalledApplicationsPath(_ url: URL) -> Bool {
        let resolved = url.resolvingSymlinksInPath().standardizedFileURL
        guard resolved.pathExtension == "app" else { return false }
        let parent = resolved.deletingLastPathComponent().resolvingSymlinksInPath().standardizedFileURL.path
        let systemApps = URL(fileURLWithPath: "/Applications", isDirectory: true).resolvingSymlinksInPath().standardizedFileURL.path
        let userApps = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Applications", isDirectory: true).resolvingSymlinksInPath().standardizedFileURL.path
        return parent == systemApps || parent == userApps
    }
    static func verifyUnsignedAppIdentity(_ url: URL, version: String? = nil) throws {
        guard isPlainDirectory(url), url.pathExtension == "app", let info = infoPlist(url),
              info["CFBundleIdentifier"] as? String == cageUpdateBundleID,
              info["CageClientOnly"] as? Bool != true,
              info["CFBundleExecutable"] as? String == "Cage",
              FileManager.default.isExecutableFile(atPath: url.appendingPathComponent("Contents/Resources/cage").path) else {
            throw CageUpdateError("当前应用不是完整的 Cage lite", next: CageUpdateError.replaceByHand)
        }
        if let version, info["CageVersion"] as? String != version {
            throw CageUpdateError("当前应用在更新期间变了", next: "重新启动 Cage lite 后重试更新")
        }
    }
    static func infoPlist(_ app: URL) -> [String: Any]? {
        guard let data = try? Data(contentsOf: app.appendingPathComponent("Contents/Info.plist")) else { return nil }
        return (try? PropertyListSerialization.propertyList(from: data, format: nil)) as? [String: Any]
    }
    static func verifyInstalledOriginal(_ url: URL, version: String, team: String, unsignedSource: Bool) throws {
        if unsignedSource {
            try verifyUnsignedAppIdentity(url, version: version)
        } else {
            try verifyApp(url, version: version, team: team, gatekeeper: false)
        }
    }
    // Not with lipo: without Apple's developer tools it only offers to install them.
    static func verifyArchitecture(_ executable: URL) throws {
        #if arch(x86_64)
        let architecture = kCFBundleExecutableArchitectureX86_64
        #else
        let architecture = kCFBundleExecutableArchitectureARM64
        #endif
        let supported = CFBundleCopyExecutableArchitecturesForURL(executable as CFURL) as? [Int] ?? []
        guard supported.contains(architecture) else { throw CageUpdateError("新版不支持这台 Mac 的处理器", next: "从发布页下载适合这台 Mac 的安装包") }
    }
    static func verifyApp(_ url: URL, version: String, team: String, gatekeeper: Bool = true, validation: CageUpdateValidation? = nil) throws {
        try validation?.checkCancellation()
        guard isPlainDirectory(url), url.pathExtension == "app", let info = infoPlist(url) else {
            throw CageUpdateError("安装包里没有完整的 Cage.app", next: CageUpdateError.downloadAgain)
        }
        guard info["CFBundleIdentifier"] as? String == cageUpdateBundleID,
              info["CageVersion"] as? String == version,
              info["CFBundleExecutable"] as? String == "Cage" else { throw CageUpdateError("安装包里的应用不是 Cage lite \(version)", next: CageUpdateError.downloadAgain) }
        if let minimum = info["LSMinimumSystemVersion"] as? String {
            let parts = minimum.split(separator: ".").compactMap { Int($0) }
            guard minimum.range(of: "^[0-9]+(\\.[0-9]+){0,2}$", options: .regularExpression) != nil,
                  (1...3).contains(parts.count), ProcessInfo.processInfo.isOperatingSystemAtLeast(OperatingSystemVersion(majorVersion: parts[0], minorVersion: parts.count > 1 ? parts[1] : 0, patchVersion: parts.count > 2 ? parts[2] : 0)) else { throw CageUpdateError("\(version) 需要 macOS \(minimum) 或更新的系统", next: "先更新 macOS，再重试更新") }
        }
        _ = try signingInfo(url, bundle: true, expectedTeam: team)
        try verifyArchitecture(url.appendingPathComponent("Contents/MacOS/Cage"))
        for name in ["cage", "mihomo", "CageUpdateInstaller"] {
            let nested = url.appendingPathComponent("Contents/Resources/\(name)")
            guard FileManager.default.fileExists(atPath: nested.path) else { throw CageUpdateError("安装包里的应用缺少组件 \(name)", next: CageUpdateError.downloadAgain) }
            _ = try signingInfo(nested, bundle: false, expectedTeam: team)
        }
        if gatekeeper { _ = try run("/usr/sbin/spctl", ["--assess", "--type", "execute", "--verbose=2", url.path], validation: validation,
                                    failure: CageUpdateError("新版没有通过 macOS 的安全检查", next: CageUpdateError.downloadAgain)) }
        try validation?.checkCancellation()
    }
    static func validateTree(_ app: URL, validation: CageUpdateValidation? = nil) throws {
        let base = app.resolvingSymlinksInPath().path + "/"
        guard let items = FileManager.default.enumerator(at: app, includingPropertiesForKeys: [.isRegularFileKey, .fileSizeKey, .isSymbolicLinkKey], options: []) else { throw CageUpdateError("无法检查新版的内容", next: CageUpdateError.downloadAgain) }
        var total: Int64 = 0
        var count = 0
        for case let entry as URL in items {
            try validation?.checkCancellation()
            count += 1
            guard count <= 50000, entry.resolvingSymlinksInPath().path.hasPrefix(base) else { throw CageUpdateError("新版的文件过多，或链接到应用之外", next: CageUpdateError.downloadAgain) }
            let values = try entry.resourceValues(forKeys: [.isRegularFileKey, .fileSizeKey])
            if values.isRegularFile == true { total += Int64(values.fileSize ?? 0) }
            guard total <= 1024 * 1024 * 1024 else { throw CageUpdateError("新版超过 1 GB", next: CageUpdateError.downloadAgain) }
        }
    }
    static func withMountedImage<T>(archive: URL, directory: URL, validation: CageUpdateValidation? = nil, body: (URL) throws -> T) throws -> T {
        let mount = directory.appendingPathComponent("mount", isDirectory: true)
        try privateDirectory(mount)
        defer {
            if (try? run("/usr/bin/hdiutil", ["detach", mount.path], timeout: 30)) == nil {
                _ = try? run("/usr/bin/hdiutil", ["detach", "-force", mount.path], timeout: 30)
            }
        }
        _ = try run("/usr/bin/hdiutil", ["attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", mount.path, archive.path], validation: validation,
                    failure: CageUpdateError("macOS 打不开下载的安装包", next: CageUpdateError.downloadAgain))
        try validation?.checkCancellation()
        return try body(mount)
    }
    // verify checks the App inside the image and again its copy in directory.
    static func extract(archive: URL, hash: String, directory: URL, validation: CageUpdateValidation? = nil, verify: (URL) throws -> Void) throws {
        guard try digest(archive, validation: validation) == hash else { throw CageUpdateError("安装包下载后发生了变化", next: CageUpdateError.downloadAgain) }
        try withMountedImage(archive: archive, directory: directory, validation: validation) { mount in
            let source = mount.appendingPathComponent("Cage.app", isDirectory: true)
            try verify(source)
            let target = directory.appendingPathComponent("Cage.app", isDirectory: true)
            _ = try run("/usr/bin/ditto", [source.path, target.path], validation: validation,
                        failure: CageUpdateError("无法从安装包取出应用", next: "检查磁盘空间后重试更新"))
            try verify(target)
        }
    }
    // The App can be replaced without asking for an administrator.
    static func isReplaceable(_ app: URL) -> Bool {
        FileManager.default.isWritableFile(atPath: app.deletingLastPathComponent().path) && FileManager.default.isWritableFile(atPath: app.path)
    }
    // What an installation adds beside the downloaded App: the previous App, the
    // helper and its plan.
    // The copy of CageUpdateInstaller that runs. The Dock calls a program
    // without a bundle by the name of its file.
    static let helperName = "Cage lite"
    static func removePreparation(_ directory: URL) {
        for name in ["previous", "install.json", helperName, "CageUpdateInstaller"] {
            try? FileManager.default.removeItem(at: directory.appendingPathComponent(name))
        }
    }
}

/// An advisory lock on a folder. The system releases it when its holder ends,
/// however that happens.
final class CageUpdateLock {
    private let descriptor: Int32

    // Nothing when another process holds it. deinit runs then too, and closes.
    init?(_ directory: URL) {
        descriptor = open(directory.path, O_RDONLY | O_CLOEXEC)
        guard descriptor >= 0, flock(descriptor, LOCK_EX | LOCK_NB) == 0 else { return nil }
    }
    deinit { if descriptor >= 0 { close(descriptor) } }

    // Two processes that ask at the same moment do not meet each other.
    static func isHeld(_ directory: URL) -> Bool {
        let descriptor = open(directory.path, O_RDONLY | O_CLOEXEC)
        guard descriptor >= 0 else { return false }
        defer { close(descriptor) }
        return flock(descriptor, LOCK_SH | LOCK_NB) != 0 && errno == EWOULDBLOCK
    }
}

/// While the update helper's window shows an update in progress, the helper
/// holds the updates folder. A start of the App then brings that window forward
/// and ends: it must neither run from the App being replaced nor become a
/// second one.
enum CageUpdateHandoff {
    static let show = Notification.Name(cageUpdateBundleID + ".show-update")
    // Tells the updates of two profiles apart.
    static var profile: String { CageProfile.updates.resolvingSymlinksInPath().path }

    // The helper's own start of the new version carries this token.
    static var confirmation: String? {
        guard let token = ProcessInfo.processInfo.environment["CAGE_UPDATE_CONFIRMATION"], UUID(uuidString: token) != nil else { return nil }
        return token
    }
    // Called before anything else of the App runs. True: this start ends here.
    static func bringForward() -> Bool {
        guard confirmation == nil, CageUpdateLock.isHeld(CageProfile.updates) else { return false }
        DistributedNotificationCenter.default().postNotificationName(show, object: profile, userInfo: nil, deliverImmediately: true)
        return true
    }
}

/// A verified download in its own folder of updates. Its record outlives this
/// App, for the next start (installAtStart) or a later click.
struct CagePreparedUpdate: Codable, Equatable {
    let folder: String
    let version: String
    let team: String
    let unsignedSource: Bool
    // Tried at start, or there when an update failed: only a click installs it.
    var tried = false

    static func record(in updates: URL) -> URL { updates.appendingPathComponent("install-at-start.json") }
    // The name a verification gives its folder. Nothing else is ever used or removed.
    static func isFolder(_ name: String) -> Bool {
        name.hasPrefix("verified-") && UUID(uuidString: String(name.dropFirst("verified-".count))) != nil
    }
    func directory(in updates: URL) -> URL { updates.appendingPathComponent(folder, isDirectory: true) }
    func app(in updates: URL) -> URL { directory(in: updates).appendingPathComponent("Cage.app", isDirectory: true) }

    // Only says that the download is there. It is verified again before use.
    static func load(from updates: URL) -> CagePreparedUpdate? {
        guard let file = try? FileHandle(forReadingFrom: record(in: updates)) else { return nil }
        defer { try? file.close() }
        guard let data = try? file.read(upToCount: 16384), let update = try? JSONDecoder().decode(CagePreparedUpdate.self, from: data),
              isFolder(update.folder), CageUpdateFiles.isPlainDirectory(update.directory(in: updates)),
              CageUpdateFiles.isPlainDirectory(update.app(in: updates)) else { return nil }
        return update
    }
    func save(in updates: URL) throws { try CageUpdateFiles.write(JSONEncoder().encode(self), to: Self.record(in: updates)) }
}

/// Watches one process ID via kqueue EVFILT_PROC/NOTE_EXIT so background
/// helpers never rely on cached NSRunningApplication.isTerminated state.
final class CageUpdateProcessMonitor {
    private let pid: pid_t
    private var kq: Int32
    private var exited: Bool

    init(pid: pid_t) {
        self.pid = pid
        // An NSRunningApplication whose process has already ended has none: -1.
        guard pid > 0 else { kq = -1; exited = true; return }
        let fd = kqueue()
        self.kq = fd
        self.exited = false
        guard fd >= 0 else {
            self.exited = kill(pid, 0) != 0 && errno == ESRCH
            return
        }
        var change = kevent(
            ident: UInt(pid),
            filter: Int16(EVFILT_PROC),
            flags: UInt16(EV_ADD | EV_ENABLE | EV_ONESHOT),
            fflags: UInt32(NOTE_EXIT),
            data: 0,
            udata: nil
        )
        let rc = kevent(fd, &change, 1, nil, 0, nil)
        if rc < 0 && errno == ESRCH {
            self.exited = true
            close(fd)
            self.kq = -1
        }
    }

    deinit {
        if kq >= 0 { close(kq) }
    }

    var hasExited: Bool {
        if exited { return true }
        if kq < 0 {
            if kill(pid, 0) != 0 && errno == ESRCH { exited = true }
            return exited
        }
        var event = kevent()
        var zero = timespec(tv_sec: 0, tv_nsec: 0)
        let n = kevent(kq, nil, 0, &event, 1, &zero)
        if n > 0 || (kill(pid, 0) != 0 && errno == ESRCH) {
            exited = true
            close(kq)
            kq = -1
        }
        return exited
    }

    func waitForExit(timeout: TimeInterval) -> Bool {
        let deadline = CageUpdateDeadline(timeout)
        while !hasExited {
            let remaining = deadline.remaining
            if remaining == 0 { break }
            if kq >= 0 {
                let slice = min(remaining, 0.25)
                let secs = Int(slice)
                let nsecs = Int((slice - Double(secs)) * 1_000_000_000)
                var ts = timespec(tv_sec: secs, tv_nsec: max(0, nsecs))
                var event = kevent()
                let n = kevent(kq, nil, 0, &event, 1, &ts)
                if n > 0 {
                    exited = true
                    close(kq)
                    kq = -1
                    return true
                }
            } else {
                Thread.sleep(forTimeInterval: min(remaining, 0.05))
            }
        }
        return hasExited
    }
}

/// Owns update state for one native window. All state transitions run on main.
final class CageAppUpdater {
    private static let unsignedManualMessage = "无法自动更新，原因是当前程序未签名或签名无法验证。下一步：从官方发布页下载安装包，退出 Cage lite 后替换原应用（配置、项目和环境磁盘会保留）。"
    private let bundleURL: URL
    private let root: URL
    private let onChange: ([String: Any]) -> Void
    private let quit: () -> Void
    private let reconnect: () -> Void
    private let readTeam: () throws -> String
    private let canUpgradeUnsigned: () -> Bool
    private let verifyApp: (URL, String, String, CageUpdateValidation) throws -> Void
    private let verifyHelper: (URL, String) throws -> Void
    // A message for the diagnostic log, and whether it reports an error.
    private let report: (String, Bool) -> Void
    private var state: [String: Any]
    private var worker: Process?
    private var validationTask: CageUpdateValidation?
    private var installer: Process?
    private var installerInput: Pipe?
    private var prepared: CagePreparedUpdate?
    // The download on record, offered or not; prepared is the one offered.
    private var kept: CagePreparedUpdate?
    // Folders and confirmations of earlier runs, listed before this one adds any.
    private var leftovers: [URL] = []
    // Set while an update downloaded before this start is being installed.
    private var atStart: ((Bool) -> Void)?
    private var startDeadline: DispatchWorkItem?
    // The start waits this long at most, then the workbench opens.
    var startLimit: TimeInterval = 180
    private var generation = 0
    private var launchAcknowledged = false
    private var workbenchInitialized = false
    // The version this App installed by itself once, at whatever step that
    // ended, or whose installation failed however it was started. Later starts
    // leave it downloaded for a click; only a newer one installs by itself.
    private let autoInstalled: CageUpdateRecord
    // The version whose installer was downloaded and did not check out: the page
    // downloads it again only on a click (app-updates.jsx).
    private let refused: CageUpdateRecord
    // The update helper gives a new version two minutes to confirm its start,
    // then has it quit: a quit waits for the confirmation for less than that.
    var confirmationLimit: TimeInterval = 110 { didSet { confirmBy = CageUpdateDeadline(confirmationLimit) } }
    private var confirmBy = CageUpdateDeadline(110)
    private var confirmationRead: CageUpdateDeadline?
    private var waitingForTermination = false
    private var installationCommitted = false

    init(bundleURL: URL, onChange: @escaping ([String: Any]) -> Void, quit: @escaping () -> Void, reconnect: @escaping () -> Void, readTeam: (() throws -> String)? = nil, canUpgradeUnsigned: (() -> Bool)? = nil,
         verifyApp: ((URL, String, String, CageUpdateValidation) throws -> Void)? = nil, verifyHelper: ((URL, String) throws -> Void)? = nil, report: @escaping (String, Bool) -> Void = { _, _ in }) {
        let resolved = bundleURL.resolvingSymlinksInPath()
        self.bundleURL = resolved
        self.onChange = onChange; self.quit = quit; self.reconnect = reconnect
        self.readTeam = readTeam ?? { try CageUpdateFiles.signingInfo(resolved, bundle: true, currentApp: true) }
        self.canUpgradeUnsigned = canUpgradeUnsigned ?? {
            guard ProcessInfo.processInfo.environment["CAGE_DISABLE_OFFICIAL_UPGRADE"] != "1" else { return false }
            guard CageUpdateFiles.isInstalledApplicationsPath(resolved) else { return false }
            return (try? CageUpdateFiles.verifyUnsignedAppIdentity(resolved)) != nil
        }
        self.verifyApp = verifyApp ?? { app, version, team, validation in
            try CageUpdateFiles.validateTree(app, validation: validation)
            try CageUpdateFiles.verifyApp(app, version: version, team: team, validation: validation)
        }
        self.verifyHelper = verifyHelper ?? { helper, team in
            _ = try CageUpdateFiles.signingInfo(helper, bundle: false, expectedTeam: team, currentApp: true)
        }
        self.report = report
        root = CageProfile.updates
        autoInstalled = CageUpdateRecord(url: root.appendingPathComponent("auto-install.txt"))
        refused = CageUpdateRecord(url: root.appendingPathComponent("download-refused.txt"))
        let version = Bundle(url: bundleURL)?.object(forInfoDictionaryKey: "CageVersion") as? String ?? "开发版本"
        state = ["phase": "idle", "currentVersion": version, "message": ""]
        let resultURL = root.appendingPathComponent("last-result.json")
        if let data = try? Data(contentsOf: resultURL), data.count < 16384,
           let result = try? JSONSerialization.jsonObject(with: data) as? [String: Any] {
            let message = result["message"] as? String ?? "", failed = result["success"] as? Bool == false
            state["message"] = message
            if failed {
                state["phase"] = "failed"; state["retryable"] = true
                // Going back drops its download: one that crashes would be
                // fetched and installed again at every start.
                if let version = result["version"] as? String { autoInstalled.write(version) }
            }
            report((failed ? "Update failed: " : "Update result: ") + message, failed)
            keepResult(resultURL)
        }
        if let update = CagePreparedUpdate.load(from: root), CageUpdateVersion.isNewer(update.version, than: version) {
            // While a helper installs it, it is not this App's to touch.
            if !CageUpdateLock.isHeld(update.directory(in: root)) {
                kept = update
                // Not installed again by itself after a failed update.
                if state["phase"] as? String == "failed" { remember(update, tried: true) }
            }
        } else { try? FileManager.default.removeItem(at: CagePreparedUpdate.record(in: root)) }
        leftovers = findLeftovers()
    }
    // Shown once, kept for diagnosis (the last ten), as on Windows.
    private func keepResult(_ result: URL) {
        let results = root.appendingPathComponent("results", isDirectory: true)
        let time = DateFormatter()
        time.locale = Locale(identifier: "en_US_POSIX"); time.timeZone = TimeZone(identifier: "UTC"); time.dateFormat = "yyyyMMdd-HHmmss-SSS"
        do {
            try CageUpdateFiles.privateDirectory(results)
            try FileManager.default.moveItem(at: result, to: results.appendingPathComponent(time.string(from: Date()) + ".json"))
            let old = try FileManager.default.contentsOfDirectory(at: results, includingPropertiesForKeys: nil).filter { $0.pathExtension == "json" }
            for url in old.sorted(by: { $0.lastPathComponent > $1.lastPathComponent }).dropFirst(10) { try FileManager.default.removeItem(at: url) }
        } catch { try? FileManager.default.removeItem(at: result) }
    }
    private func findLeftovers() -> [URL] {
        guard CageUpdateFiles.isPlainDirectory(root) else { return [] }
        return ((try? FileManager.default.contentsOfDirectory(at: root, includingPropertiesForKeys: nil)) ?? []).filter {
            let name = $0.lastPathComponent
            return CagePreparedUpdate.isFolder(name) && name != kept?.folder || name.hasPrefix("launch-") && name.hasSuffix(".json")
        }
    }
    // Once the workbench works, no backup of another App is needed either. A
    // helper that still runs, such as one showing its result, keeps its files.
    private func removeLeftovers() {
        let found = leftovers.filter { $0.lastPathComponent != kept?.folder }
        leftovers = []
        guard !found.isEmpty else { return }
        DispatchQueue.global(qos: .utility).async {
            if found.contains(where: CageUpdateLock.isHeld) { return }
            for url in found { try? FileManager.default.removeItem(at: url) }
        }
    }
    @discardableResult private func remember(_ update: CagePreparedUpdate, tried: Bool) -> Bool {
        var update = update; update.tried = tried
        if let old = kept, old.folder != update.folder { removeFolder(old) }
        kept = update
        return (try? update.save(in: root)) != nil
    }
    private func removeFolder(_ update: CagePreparedUpdate) {
        let directory = update.directory(in: root)
        DispatchQueue.global(qos: .utility).async { try? FileManager.default.removeItem(at: directory) }
    }
    // A download that did not check out goes; the next one starts afresh, and
    // not by itself, only to fail again.
    private func discardPrepared() {
        guard let update = prepared else { return }
        refused.write(update.version)
        prepared = nil; kept = nil
        try? FileManager.default.removeItem(at: CagePreparedUpdate.record(in: root))
        removeFolder(update)
    }
    func handle(_ operation: String) -> [String: Any] {
        if Bundle(url: bundleURL)?.bundleIdentifier == cageUpdateBundleID + ".intel-macos-test" {
            if state["phase"] as? String != "manual" {
                change(["phase": "manual", "message": "Intel 测试版通过独立测试包更新。"])
            }
            return state
        }
        if Bundle(url: bundleURL)?.object(forInfoDictionaryKey: "CageClientOnly") as? Bool == true {
            if state["phase"] as? String != "manual" || operation != "status" {
                change(["phase": "manual", "message": "轻量客户端使用独立安装包更新；连接配置会保留，云端任务不受影响。"])
            }
            return state
        }
        let busy = ["checking", "downloading", "downloaded", "verifying", "installing"].contains(state["phase"] as? String ?? "")
        if ["check", "install"].contains(operation), let value = state["retryAt"] as? String,
           let date = ISO8601DateFormatter().date(from: value), date > Date() { return state }
        switch operation {
        case "status": break
        case "check": if !busy && worker == nil && validationTask == nil && installer == nil && prepared == nil { startDownload(checkOnly: true) }
        case "install":
            if !busy && worker == nil && validationTask == nil && installer == nil {
                // Downloaded before this start and still the version on offer.
                if prepared == nil, let kept, kept.version == state["latestVersion"] as? String { prepared = kept }
                if prepared != nil { offerPrepared() }
                else { startDownload(checkOnly: false) }
            }
        case "complete":
            if !busy && worker == nil && validationTask == nil && installer == nil && prepared != nil { beginInstallation() }
        case "cancel":
            if installer == nil && state["phase"] as? String != "installing" { generation += 1; if let worker { CageUpdateFiles.stop(worker) }; validationTask?.cancel(); change(["phase": prepared == nil ? "available" : "ready", "message": "更新已暂停，可稍后重试", "retryable": true]) }
        default: break
        }
        return state
    }
    private func offerPrepared() {
        guard let prepared else { return }
        change(["phase": "ready", "message": "更新已下载，请保存工作并手动停止环境后安装", "retryable": true, "officialUpgrade": prepared.unsignedSource])
    }
    func cancelForTermination() {
        generation += 1
        startDeadline?.cancel(); atStart = nil
        if let worker { CageUpdateFiles.stop(worker) }
        validationTask?.cancel()
        try? installerInput?.fileHandleForWriting.close()
        if !installationCommitted, let installer { CageUpdateFiles.stop(installer) }
    }
    func prepareForTermination(_ completion: @escaping () -> Void) -> Bool {
        if installationCommitted { return false }
        if waitingForTermination { return true }
        let download = worker, validation = validationTask, helper = installer
        let directory = prepared?.directory(in: root)
        cancelForTermination()
        // A verified download stays, for the next start.
        guard download != nil || validation != nil || helper != nil else { return false }
        waitingForTermination = true
        change(["message": "正在取消更新并清理临时文件…"])
        DispatchQueue.global(qos: .utility).async {
            download?.waitUntilExit()
            validation?.wait()
            helper?.waitUntilExit()
            if helper != nil, let directory { CageUpdateFiles.removePreparation(directory) }
            DispatchQueue.main.async { self.waitingForTermination = false; completion() }
        }
        return true
    }
    // Starting the controller now would race the stop and installation.
    var installing: Bool { state["phase"] as? String == "installing" }

    /// Installs an update that was downloaded before this start, before the
    /// workbench opens: only while no environment runs, and each version once.
    /// It is verified again on this Mac first. completion(true): the installer
    /// takes over and this App quits; completion(false): the start goes on, with
    /// the reason shown when the attempt failed, and the update still downloaded
    /// if it checks out. Not called when the App is quit meanwhile.
    func installAtStart(_ completion: @escaping (Bool) -> Void) {
        let bundle = Bundle(url: bundleURL)
        let ownPackage = bundle?.bundleIdentifier == cageUpdateBundleID + ".intel-macos-test" || bundle?.object(forInfoDictionaryKey: "CageClientOnly") as? Bool == true
        // Two things wait for a click: a source build becoming the official one,
        // which the workbench explains first, and an administrator's password.
        guard let update = kept, !update.tried, !update.unsignedSource, CageUpdateFiles.isReplaceable(bundleURL),
              !ownPackage, CageUpdateHandoff.confirmation == nil, prepared == nil, worker == nil, validationTask == nil, installer == nil, !waitingForTermination else { completion(false); return }
        prepared = update
        atStart = completion
        generation += 1; let operation = generation
        // The workbench has not asked for the version yet.
        change(["phase": "installing", "message": "正在准备安装更新", "retryable": false, "latestVersion": update.version, "officialUpgrade": update.unsignedSource])
        let deadline = DispatchWorkItem { [weak self] in
            guard let self, self.atStart != nil else { return }
            self.generation += 1
            self.validationTask?.cancel()
            self.stopInstallation(CageUpdateError("安装准备超时"))
        }
        startDeadline = deadline
        DispatchQueue.main.asyncAfter(deadline: .now() + startLimit, execute: deadline)
        validate { task in
            let answer = try? CageUpdateFiles.handOff(self.cage, timeout: self.startLimit, validation: task)
            DispatchQueue.main.async {
                guard self.generation == operation else { return }
                // An environment that runs, or may run, is left alone.
                guard answer?.status == "prepared" else {
                    let cause = answer?.status == "stop_required" ? CageUpdateFiles.refusal(answer?.message ?? "") : CageUpdateError("无法确认环境已停止", raw: answer?.message ?? "")
                    self.stopInstallation(cause, again: true); return
                }
                // Recorded first: an attempt that ends this App is not repeated.
                if self.autoInstalled.write(update.version), self.remember(update, tried: true) { self.beginInstallation() }
                else { self.stopInstallation(CageUpdateError("读写更新文件时出错"), again: true) }
            }
        }
    }
    var awaitingInitialWorkbench: Bool { CageUpdateHandoff.confirmation != nil && !workbenchInitialized }
    // The helper takes a new version that ends before its start is confirmed for
    // one that crashed, and restores the previous one. It looks for the
    // confirmation five times a second.
    var confirmationSettling: Bool {
        if let confirmationRead { return !confirmationRead.passed }
        return CageUpdateHandoff.confirmation != nil && !confirmBy.passed
    }
    // A quit asked for meanwhile goes on once that is over. At once when the new
    // version did not start (failed): the helper can restore the previous one.
    func whenConfirmationSettles(failed: @escaping () -> Bool, _ completion: @escaping () -> Void) {
        guard confirmationSettling, !failed() else { completion(); return }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.1) { [weak self] in self?.whenConfirmationSettles(failed: failed, completion) }
    }
    func markLaunchReady() {
        workbenchInitialized = true
        if CageUpdateHandoff.confirmation == nil { removeLeftovers() }
        guard !launchAcknowledged, let token = CageUpdateHandoff.confirmation,
              let data = try? JSONSerialization.data(withJSONObject: ["version": state["currentVersion"] as? String ?? ""]) else { return }
        do {
            try CageUpdateFiles.privateDirectory(root)
            try CageUpdateFiles.write(data, to: root.appendingPathComponent("launch-\(token).json"))
            launchAcknowledged = true
            confirmationRead = CageUpdateDeadline(2)
            // An App opened from here, also by the next update's helper, would
            // inherit the token and take itself for this new version.
            unsetenv("CAGE_UPDATE_CONFIRMATION")
            change(["phase": "current", "message": "Cage lite 已更新至 \(state["currentVersion"] as? String ?? "")"])
        } catch {
            // The helper sees no confirmation and restores the previous version.
            confirmationRead = CageUpdateDeadline(0)
            failure(CageUpdateError("无法保存启动确认，稍后会恢复旧版", next: "检查磁盘空间后重试更新").updateFailure(""))
        }
    }
    // How far the installation has come, for the Dock icon; nil while none runs.
    // The App does the first two of the four steps that the update window
    // names, and its helper the others (UpdateInstaller.swift).
    private(set) var progress: Double?
    private func change(_ values: [String: Any], progress: Double? = nil) {
        if let phase = values["phase"] as? String { self.progress = phase == "installing" ? progress ?? 0 : nil }
        if values["phase"] as? String == "current" {
            state.removeValue(forKey: "latestVersion")
            state["officialUpgrade"] = false
        } else if values["phase"] as? String == "manual" {
            state["officialUpgrade"] = false
        }
        for (key, value) in values { state[key] = value }
        onChange(state)
    }
    private func failure(_ message: String, retryAt: String = "") { change(["phase": "failed", "message": message, "retryable": true, "retryAt": retryAt]) }
    private func failure(_ error: Error) {
        let error = CageUpdateError(error)
        // These say what goes on already; the version in use would only confuse.
        let alone = ["不需要这次更新", "环境仍在运行"].contains { error.message.hasSuffix($0) }
        failure(error.updateFailure(alone ? "" : "仍在用 \(state["currentVersion"] as? String ?? "")"))
    }
    // Runs work off the main thread, where a quit can cancel and await it.
    private func validate(_ work: @escaping (CageUpdateValidation) -> Void) {
        let task = CageUpdateValidation()
        validationTask = task
        DispatchQueue.global(qos: .userInitiated).async {
            work(task)
            task.finish()
            DispatchQueue.main.async { if self.validationTask === task { self.validationTask = nil } }
        }
    }
    private var cage: URL { bundleURL.appendingPathComponent("Contents/Resources/cage") }
    private func resolveUpdatePublisher() -> (team: String, unsignedSource: Bool)? {
        if let ownTeam = try? readTeam() { return (ownTeam, false) }
        if canUpgradeUnsigned() { return (cageOfficialAppleTeamID, true) }
        return nil
    }
    private func startDownload(checkOnly: Bool) {
        generation += 1; let operation = generation
        change(["phase": "checking", "message": "正在检查更新", "receivedBytes": 0, "totalBytes": 0, "retryable": false, "retryAt": ""])
        // Signed installs pin strictly to their own Team ID. Eligible unsigned
        // source builds installed under /Applications or ~/Applications may
        // upgrade in-place to the pinned official signed release; all other
        // unsigned builds fall back to manual download without auto-replacing.
        DispatchQueue.global(qos: .utility).async {
            let resolved = self.resolveUpdatePublisher()
            let team = resolved?.team
            let unsignedSource = resolved?.unsignedSource ?? false
            DispatchQueue.main.async {
                guard self.generation == operation, !self.waitingForTermination else { return }
                let process = Process(); process.executableURL = self.cage; process.arguments = ["app-update", checkOnly || team == nil ? "check" : "download"]
                let pipe = Pipe(); process.standardOutput = pipe; process.standardError = FileHandle.nullDevice
                self.worker = process
                do { try process.run() } catch { self.worker = nil; self.failure(CageUpdateError(error, during: "无法启动更新检查", next: CageUpdateError.replaceByHand)); return }
                DispatchQueue.global(qos: .utility).async {
                    var pending = Data(); var last: [String: Any]?
                    while true {
                        let chunk = pipe.fileHandleForReading.availableData
                        if chunk.isEmpty { break }
                        pending.append(chunk)
                        if pending.count > 65536 { process.terminate(); break }
                        while let end = pending.firstIndex(of: 10) {
                            let line = pending.prefix(upTo: end); pending.removeSubrange(...end)
                            guard let value = try? JSONSerialization.jsonObject(with: line) as? [String: Any] else { continue }
                            last = value
                            var visible = value; visible.removeValue(forKey: "archivePath"); visible.removeValue(forKey: "sha256")
                            if team == nil && visible["phase"] as? String == "available" {
                                visible["phase"] = "manual"
                                visible["message"] = Self.unsignedManualMessage
                                visible["retryable"] = false
                                visible["retryAt"] = ""
                                visible["officialUpgrade"] = false
                            } else if ["current", "manual"].contains(visible["phase"] as? String ?? "") {
                                // The backend's own "manual": a newer release it
                                // cannot install here. Its message says why.
                                visible["officialUpgrade"] = false
                            } else {
                                visible["officialUpgrade"] = unsignedSource
                                if visible["phase"] as? String == "available", let version = visible["latestVersion"] as? String {
                                    visible["downloadRefused"] = self.refused.holds(version)
                                }
                            }
                            DispatchQueue.main.async { if self.generation == operation { self.change(visible) } }
                        }
                    }
                    process.waitUntilExit()
                    let result = last
                    DispatchQueue.main.async {
                        if self.worker === process { self.worker = nil }
                        if result?["discarded"] as? Bool == true, let version = result?["latestVersion"] as? String { self.refused.write(version) }
                        guard self.generation == operation else { return }
                        if process.terminationStatus != 0 {
                            if result?["phase"] as? String == "failed", let message = result?["message"] as? String { self.failure(message, retryAt: result?["retryAt"] as? String ?? "") }
                            else { self.failure(CageUpdateError("更新程序没有返回结果")) }
                        } else if !checkOnly, team != nil, let result, result["phase"] as? String == "downloaded" {
                            self.verifyDownload(result, operation: operation)
                        }
                    }
                }
            }
        }
    }
    private func verifyDownload(_ result: [String: Any], operation: Int) {
        guard let path = result["archivePath"] as? String, let hash = result["sha256"] as? String,
              let version = result["latestVersion"] as? String, hash.range(of: "^[0-9a-f]{64}$", options: .regularExpression) != nil else { failure(CageUpdateError("下载没有得到有效的安装包")); return }
        let archive = URL(fileURLWithPath: path).resolvingSymlinksInPath()
        guard archive.path.hasPrefix(root.resolvingSymlinksInPath().path + "/download-"), archive.lastPathComponent == "Cage.dmg" else { failure(CageUpdateError("安装包不在 Cage lite 的下载文件夹里")); return }
        change(["phase": "verifying", "message": "正在验证 Apple 签名和应用内容", "retryable": false])
        validate { task in
            let folder = "verified-" + UUID().uuidString
            let directory = self.root.appendingPathComponent(folder, isDirectory: true)
            do {
                try task.checkCancellation()
                guard let publisher = self.resolveUpdatePublisher() else {
                    try? FileManager.default.removeItem(at: archive.deletingLastPathComponent())
                    DispatchQueue.main.async {
                        if self.generation == operation {
                            self.change(["phase": "manual", "message": Self.unsignedManualMessage, "retryable": false, "retryAt": ""])
                        }
                    }
                    return
                }
                try CageUpdateFiles.privateDirectory(directory)
                try CageUpdateFiles.extract(archive: archive, hash: hash, directory: directory, validation: task) {
                    try self.verifyApp($0, version, publisher.team, task)
                }
                try task.checkCancellation()
                try? FileManager.default.removeItem(at: archive.deletingLastPathComponent())
                let update = CagePreparedUpdate(folder: folder, version: version, team: publisher.team, unsignedSource: publisher.unsignedSource)
                DispatchQueue.main.async {
                    if self.generation != operation { try? FileManager.default.removeItem(at: directory); return }
                    self.prepared = update
                    self.refused.clear()
                    self.remember(update, tried: self.autoInstalled.holds(version))
                    self.validationTask = nil
                    self.offerPrepared()
                }
            } catch {
                try? FileManager.default.removeItem(at: directory)
                try? FileManager.default.removeItem(at: archive.deletingLastPathComponent())
                DispatchQueue.main.async {
                    guard self.generation == operation else { return }
                    self.refused.write(version)
                    self.failure(error)
                }
            }
        }
    }
    private func beginInstallation() {
        guard let prepared, installer == nil else { return }
        change(["phase": "installing", "message": "正在准备安装更新", "retryable": false, "officialUpgrade": prepared.unsignedSource])
        let operation = generation
        validate { task in
            var rejected = false, again = false
            do {
                let location = self.bundleURL.path
                guard self.bundleURL.pathExtension == "app", !location.hasPrefix("/Volumes/"), !location.contains("/AppTranslocation/"),
                      !prepared.unsignedSource || (prepared.team == cageOfficialAppleTeamID && CageUpdateFiles.isInstalledApplicationsPath(self.bundleURL)) else { throw CageUpdateError.misplaced }
                if prepared.unsignedSource { try CageUpdateFiles.verifyUnsignedAppIdentity(self.bundleURL) }
                // The download may be from an earlier run: the publisher this
                // App pins now decides, and its files are checked again.
                guard let publisher = self.resolveUpdatePublisher() else {
                    again = true
                    throw CageUpdateError("无法读取当前应用的 Apple 签名", next: CageUpdateError.replaceByHand)
                }
                do {
                    guard publisher == (prepared.team, prepared.unsignedSource) else { throw CageUpdateError("新版的发布者与当前应用不同", next: CageUpdateError.downloadAgain) }
                    try self.verifyApp(prepared.app(in: self.root), prepared.version, prepared.team, task)
                } catch { rejected = true; throw error }
                // The helper compares these with its own resolved location.
                let root = self.root.resolvingSymlinksInPath(), directory = prepared.directory(in: root)
                let helper = directory.appendingPathComponent(CageUpdateFiles.helperName)
                let planURL = directory.appendingPathComponent("install.json")
                try CageUpdateFiles.step("安装程序准备失败") {
                    CageUpdateFiles.removePreparation(directory)
                    try FileManager.default.copyItem(at: self.bundleURL.appendingPathComponent("Contents/Resources/CageUpdateInstaller"), to: helper)
                    if !prepared.unsignedSource { try self.verifyHelper(helper, prepared.team) }
                    let plan = CageUpdatePlan(version: prepared.version, team: prepared.team, target: self.bundleURL.path, candidate: prepared.app(in: root).path,
                        backup: directory.appendingPathComponent("previous/" + self.bundleURL.lastPathComponent).path, parentPID: ProcessInfo.processInfo.processIdentifier,
                        resultPath: root.appendingPathComponent("last-result.json").path, unsignedSource: prepared.unsignedSource)
                    try CageUpdateFiles.write(JSONEncoder().encode(plan), to: planURL)
                }
                try task.checkCancellation()
                DispatchQueue.main.async { if self.generation == operation { self.launchInstaller(helper: helper, plan: planURL, operation: operation) } }
            } catch { DispatchQueue.main.async { if self.generation == operation { self.stopInstallation(error, rejected: rejected, again: again) } } }
        }
    }
    private func launchInstaller(helper: URL, plan: URL, operation: Int) {
        let process = Process(); process.executableURL = helper; process.arguments = [plan.path]
        let input = Pipe(), output = Pipe(); process.standardInput = input; process.standardOutput = output; process.standardError = FileHandle.nullDevice
        // Writing to a helper that has ended is an error here, not the end of this App.
        _ = fcntl(input.fileHandleForWriting.fileDescriptor, F_SETNOSIGPIPE, 1)
        do { try process.run() } catch { stopInstallation(CageUpdateError(error, during: "无法启动安装程序", next: CageUpdateError.replaceByHand)); return }
        installer = process; installerInput = input
        DispatchQueue.global(qos: .userInitiated).async {
            var data = Data()
            while data.count < 16384 {
                let byte = output.fileHandleForReading.readData(ofLength: 1)
                if byte.isEmpty || byte == Data([10]) { break }
                data.append(byte)
            }
            let response = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any]
            DispatchQueue.main.async {
                guard self.generation == operation, self.installer === process, !self.waitingForTermination else { return }
                if response?["status"] as? String == "ready" { self.prepareEnvironment(operation); return }
                let error = (response?["reason"] as? String).map { CageUpdateError($0, next: response?["next"] as? String ?? "重试更新", raw: response?["raw"] as? String ?? "") }
                self.stopInstallation(error ?? CageUpdateError("安装程序准备失败"), rejected: response?["rejected"] as? Bool == true)
            }
        }
    }
    private func abortInstaller() {
        try? installerInput?.fileHandleForWriting.close()
        installerInput = nil
        if let helper = installer, let directory = helper.executableURL?.deletingLastPathComponent() {
            CageUpdateFiles.stop(helper)
            DispatchQueue.global(qos: .utility).async {
                helper.waitUntilExit()
                CageUpdateFiles.removePreparation(directory)
                DispatchQueue.main.async { if self.installer === helper { self.installer = nil } }
            }
        }
    }
    // The installation ends before its commit: the original App stays. The
    // reason shows, and only a click tries again. again: something other than
    // the update kept it from starting, such as a running environment. At start
    // the workbench then opens with the update on offer, and the next start
    // tries too. rejected: the download did not check out and goes. shown: a
    // whole message in place of the reason's.
    private func stopInstallation(_ error: Error, shown: String = "", rejected: Bool = false, again: Bool = false, reconnect: Bool = false) {
        abortInstaller()
        let update = prepared
        if let update, !again { autoInstalled.write(update.version); remember(update, tried: true) }
        if rejected { discardPrepared() }
        guard let finish = atStart else {
            if shown.isEmpty { failure(error) } else { failure(shown) }
            if reconnect { self.reconnect() }
            return
        }
        startDeadline?.cancel(); atStart = nil
        let cause = CageUpdateError(error)
        report("Update \(update?.version ?? "") not installed at start: " + cause.message + (cause.raw.isEmpty ? "" : " (\(cause.raw))"), !again)
        if again, let prepared {
            autoInstalled.clear()
            remember(prepared, tried: false)
            offerPrepared()
        } else if shown.isEmpty { failure(error) } else { failure(shown) }
        finish(false)
    }
    private func prepareEnvironment(_ operation: Int) {
        change(["phase": "installing", "message": "正在确认环境已停止"], progress: 0.25)
        validate { task in
            let answer = Result { try CageUpdateFiles.handOff(self.cage, timeout: 180, validation: task) }
            DispatchQueue.main.async {
                guard self.generation == operation, !self.waitingForTermination else { return }
                switch answer {
                case .success(let (status, _)) where status == "prepared":
                    do {
                        guard self.installer?.isRunning == true, let input = self.installerInput?.fileHandleForWriting else { throw CageUpdateError("安装程序已退出") }
                        try CageUpdateFiles.step("安装程序已退出") { try input.write(contentsOf: Data("COMMIT\n".utf8)); try input.close() }
                    } catch { self.stopInstallation(error, reconnect: true); return }
                    self.installationCommitted = true
                    self.change(["phase": "installing", "message": "正在安装并重启 Cage lite"], progress: 0.5)
                    self.startDeadline?.cancel()
                    let finish = self.atStart; self.atStart = nil
                    finish?(true)
                    self.quit()
                case .success(let (status, message)) where status == "stop_required":
                    self.stopInstallation(CageUpdateFiles.refusal(message), again: true)
                case .success(let (_, message)):
                    // The backend words its own refusals.
                    self.stopInstallation(CageUpdateError("无法确认环境已停止", next: "在工作台停止环境后重试更新", raw: message), shown: message)
                case .failure(let error): self.stopInstallation(error)
                }
            }
        }
    }
}
