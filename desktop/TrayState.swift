import Foundation

// The environment as the menu bar icon and its menu's header show it. error is
// a real one: the page cannot reach the backend, or the page itself broke.
enum TrayEnvironment: String { case unknown, running, stopped, starting, stopping, busy, error }

// What the menu's update row does: check in 设置 → 关于, show the version
// found there, or open the release page in the browser.
enum TrayUpdate { case check, show, releasePage }

// The menu bar icon (CageTrayIcon draws it).
enum TrayIcon: CaseIterable { case running, stopped, busy, error, update, approval }

// What the page says about the environment (trayState, ui/src/tray-state.mjs).
// workbench: the page takes 启动/停止环境, 关于 and 检查更新.
// outage: the environment runs, but its network closed by itself.
struct TrayReport {
    static let none = TrayReport([:])
    let environment: TrayEnvironment
    let status: String
    let network: String
    let workbench: Bool
    let outage: Bool

    init(_ body: [String: Any]) {
        func short(_ key: String) -> String { String((body[key] as? String ?? "").prefix(80)) }
        environment = TrayEnvironment(rawValue: body["environment"] as? String ?? "") ?? .unknown
        status = short("status")
        network = short("network")
        workbench = body["workbench"] as? Bool ?? false
        outage = body["outage"] as? Bool ?? false
    }
}

// What the menu bar icon shows, from its two sources, as on Windows
// (desktop/windows/TrayState.cs):
//  - the page says how the environment is, and takes that back when it goes
//    (ui/src/tray-state.mjs); a new document starts with nothing said.
//  - the window says what it shows. What a page says counts only while the
//    window shows that page: under the connecting or error screen an old page
//    can still run and report, but nobody can see it or its confirmation.
// The error mark goes up with an error and down when that error is over: the
// page says something else, or the window shows the page or has the backend's
// answer. Trying again does not take it down by itself.
struct TrayState {
    private var report = TrayReport.none
    private var pageShown = false, failed = false

    // The page's questions, which go with it as what it said does. Under the
    // window's own screen nobody can answer one, so none is marked.
    private var questions = CageWaitingQuestions()
    var asks: Bool { pageShown && questions.marked }
    // Returns whether one is new and the user has not seen it come.
    mutating func ask(_ ids: [String], inFront: Bool) -> Bool { questions.report(ids, inFront: inFront) && pageShown }
    mutating func left(inFront: Bool) { questions.left(inFront: inFront) }

    private var current: TrayReport { pageShown ? report : .none }

    var environment: TrayEnvironment { current.environment }
    var workbench: Bool { current.workbench }
    var outage: Bool { current.outage && environment == .running }

    // The state in words; without a page, the window's word for that. Empty
    // when the page has nothing to say.
    func status(disconnected: String) -> String {
        guard pageShown else { return disconnected }
        return report.network.isEmpty ? report.status : report.status + " · " + report.network
    }

    // The menu bar icon's words: the state, or the question that waits while the
    // window is closed (waiting: its name). Trouble is named with the question.
    func tip(disconnected: String, waiting: String, windowShown: Bool) -> String {
        let status = status(disconnected: disconnected)
        guard asks, !windowShown else { return status }
        return !status.isEmpty && (outage || environment == .error) ? status + " · " + waiting : waiting
    }

    // The workbench's command for the menu's 启动环境 / 停止环境, nil while
    // there is nothing to start or stop.
    var environmentCommand: String? {
        guard workbench else { return nil }
        switch environment {
        case .running: return "stopEnvironment"
        case .stopped: return "startEnvironment"
        default: return nil
        }
    }

    // A menu row does what it said when the menu opened, or nothing once that
    // no longer holds: never the opposite command.
    func stillOffered(_ command: String?) -> String? { command == environmentCommand ? command : nil }

    // Updates are shown by the workbench. Without it, when an update may be
    // what is needed, the row opens the release page.
    func update(newerRelease: Bool) -> TrayUpdate { !workbench ? .releasePage : newerRelease ? .show : .check }

    // The same rule: the browser needs no workbench, so the release page still
    // opens when one came up meanwhile. The others need it, and never turn
    // into the browser when it went.
    func stillOffered(_ update: TrayUpdate) -> TrayUpdate? { update == .releasePage || workbench ? update : nil }

    // windowShown: the Dock icon alone carries the questions' mark then. A
    // question can be answered for a short time only, so it comes before an
    // outage, which has the error's mark and is checked again by itself; the
    // environment still runs then, so its command stays.
    func icon(newerRelease: Bool, windowShown: Bool = true) -> TrayIcon {
        if failed || environment == .error { return .error }
        if asks && !windowShown { return .approval }
        if outage { return .error }
        switch environment {
        case .error: return .error
        case .starting, .stopping, .busy: return .busy
        case _ where newerRelease: return .update
        case .stopped: return .stopped
        case .running, .unknown: return .running
        }
    }

    // The newer release to offer: one that was found stays while it is checked
    // again and when a check or a download fails, until the App is current.
    static func newerRelease(known: String?, phase: String?, latest: String?) -> String? {
        if phase == "current" { return nil }
        let found = ["available", "ready", "manual", "downloading", "downloaded", "verifying", "installing"]
        guard let phase, found.contains(phase), let latest, !latest.isEmpty else { return known }
        return latest
    }

    // Whether the App can install that release. One it cannot, such as a release
    // for Windows only, is named in the menu; the icon goes on showing the
    // environment, since nothing done here would clear the mark.
    static func installable(known: Bool, phase: String?) -> Bool {
        switch phase {
        case "manual", "current": return false
        case "available", "ready", "downloading", "downloaded", "verifying", "installing": return true
        default: return known
        }
    }

    mutating func pageSays(_ value: TrayReport) { report = value }

    // The page is being replaced: what it said goes with it.
    mutating func pageLeaves() { report = .none; questions.clear() }

    mutating func showPage() { pageShown = true; failed = false }

    mutating func showConnecting() { pageShown = false; pageLeaves() }

    // The backend answered, but with something to decide first (a pending update).
    mutating func showChoice() { showConnecting(); failed = false }

    mutating func showError() { showConnecting(); failed = true }
}
