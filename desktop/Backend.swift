import AppKit
import CoreServices

/// Asks the bundled backend for the workbench's address (`cage desktop --json`).
enum CageBackend {
    // As on Windows (Backend.cs). A command that stops the environment gets
    // longer: the controller waits up to four minutes for a VM that shuts
    // down within its own budget (#1051).
    static let startDeadline: TimeInterval = 180
    static let stopDeadline: TimeInterval = 300
    static func limit(_ options: [String]) -> TimeInterval { options.contains("--complete-update") ? stopDeadline : startDeadline }
    private static let replyLimit = 65536

    struct Entry {
        let status: String
        let url: URL?
        let message: String
    }

    // reported: the backend's own words, which its log already holds.
    // code: only the kind of failure and its number (upstream 66b28531). The
    // error itself and the backend's unparsed output can hold paths, so
    // neither is shown or logged.
    enum Failure: Error, Equatable {
        case reported(String)
        case code(String)
        case timedOut
    }

    // Whether macOS asks to quit because the user logs out, restarts or shuts down.
    static func endsSession(_ event: NSAppleEventDescriptor?) -> Bool {
        guard let event, event.eventClass == kCoreEventClass, event.eventID == kAEQuitApplication,
              let reason = event.attributeDescriptor(forKeyword: kAEQuitReason) ?? event.paramDescriptor(forKeyword: kAEQuitReason) else { return false }
        return [kAELogOut, kAEReallyLogOut, kAERestart, kAEShowRestartDialog, kAEShutDown, kAEShowShutdownDialog].contains { reason.typeCodeValue == OSType($0) || reason.enumCodeValue == OSType($0) }
    }

    // Who asks to quit, for a request that came as an Apple event: the App's
    // identifier, or the name of its program.
    static func quitSender(_ event: NSAppleEventDescriptor?) -> String? {
        guard let event, event.eventClass == kCoreEventClass, event.eventID == kAEQuitApplication,
              let pid = event.attributeDescriptor(forKeyword: AEKeyword(keySenderPIDAttr))?.int32Value, pid > 0 else { return nil }
        var path = [CChar](repeating: 0, count: 4096)
        return NSRunningApplication(processIdentifier: pid)?.bundleIdentifier
            ?? (proc_pidpath(pid, &path, UInt32(path.count)) > 0 ? URL(fileURLWithPath: String(cString: path)).lastPathComponent : nil)
    }

    // System Settings quits and reopens an App that was just allowed to see the
    // screen, when the user says so there.
    static func reopens(_ sender: String?) -> Bool {
        ["com.apple.settings.PrivacySecurity.extension", "SecurityPrivacyExtension", "com.apple.systempreferences"].contains(sender)
    }

    static func desktop(_ executable: URL?, options: [String] = [], deadline: TimeInterval? = nil) -> Result<Entry, Failure> {
        guard let executable else { return .failure(.code("launch=missing")) }
        let process = Process(), output = Pipe()
        process.executableURL = executable
        process.arguments = ["desktop", "--json"] + options
        var environment = ProcessInfo.processInfo.environment
        environment["CAGE_DESKTOP_OWNER_PID"] = String(ProcessInfo.processInfo.processIdentifier)
        process.environment = environment
        process.standardOutput = output
        process.standardError = FileHandle.nullDevice
        do { try process.run() } catch { return .failure(.code("launch=\((error as NSError).code)")) }

        // The wait ends at the deadline even when something the backend
        // started still holds its output open.
        var data = Data()
        let finished = DispatchSemaphore(value: 0)
        DispatchQueue.global(qos: .userInitiated).async {
            let read = (try? output.fileHandleForReading.readToEnd()) ?? Data()
            process.waitUntilExit()
            data = read
            finished.signal()
        }
        guard finished.wait(timeout: .now() + (deadline ?? limit(options))) == .success else {
            CageUpdateFiles.stop(process)
            return .failure(.timedOut)
        }
        return entry(data, exit: process.terminationStatus, signaled: process.terminationReason == .uncaughtSignal)
    }

    private static func entry(_ data: Data, exit: Int32, signaled: Bool) -> Result<Entry, Failure> {
        let reply = data.count <= replyLimit ? (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] : nil
        let status = reply?["status"] as? String ?? "", message = reply?["message"] as? String ?? ""
        if status == "error", !message.isEmpty { return .failure(.reported(message)) }
        if signaled || exit != 0 { return .failure(.code("\(signaled ? "signal" : "exit")=\(exit)")) }
        guard !status.isEmpty, status != "error" else { return .failure(.code(data.isEmpty ? "stdout=empty" : "stdout=invalid-json")) }
        if status == "upgrade_pending" { return .success(Entry(status: status, url: nil, message: message)) }
        guard let raw = reply?["url"] as? String, let url = URL(string: raw), url.scheme == "http", url.host == "localhost",
              url.port != nil, url.fragment?.isEmpty == false else { return .failure(.code("stdout=invalid-entry")) }
        return .success(Entry(status: status, url: url, message: ""))
    }
}
