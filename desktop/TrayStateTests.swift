import Foundation

// The menu bar icon's state: what the page says counts only while the window
// shows it. The cases of desktop/windows.tests/TrayStateTests.cs.
@main
enum TrayStateTests {
    private struct Failure: Error { let message: String }
    private static var assertions = 0

    private static func check(_ condition: Bool, _ message: String) throws {
        assertions += 1
        if !condition { throw Failure(message: "TEST FAILED: " + message) }
    }
    private static func says(_ environment: String, workbench: Bool = true, status: String = "状态", network: String = "") -> TrayReport {
        TrayReport(["environment": environment, "status": status, "network": network, "workbench": workbench])
    }
    private static func shown(_ report: TrayReport) -> TrayState {
        var state = TrayState()
        state.showConnecting(); state.pageLeaves(); state.pageSays(report); state.showPage()
        return state
    }
    private static func nothing(_ state: TrayState, _ icon: TrayIcon, _ when: String) throws {
        try check(state.environment == .unknown, "an old environment state " + when)
        try check(state.environmentCommand == nil && !state.workbench, "commands offered " + when)
        try check(state.status(disconnected: "未连接") == "未连接", "an old state named " + when)
        try check(state.icon(newerRelease: false) == icon, "icon \(state.icon(newerRelease: false)) " + when)
    }

    static func main() {
        do {
            try pages()
            try window()
            try menu()
            try updateRow()
            try releases()
            print("PASS: Mac menu bar state, \(assertions) assertions")
        } catch {
            FileHandle.standardError.write(Data("\((error as? Failure)?.message ?? "\(error)")\n".utf8))
            exit(1)
        }
    }

    private static func pages() throws {
        try nothing(TrayState(), .running, "before anything is shown")

        // Each environment state: its icon and the command offered.
        let states: [(String, TrayEnvironment, TrayIcon, String?)] = [
            ("running", .running, .running, "stopEnvironment"),
            ("stopped", .stopped, .stopped, "startEnvironment"),
            ("starting", .starting, .busy, nil),
            ("stopping", .stopping, .busy, nil),
            ("busy", .busy, .busy, nil),
            ("error", .error, .error, nil),
            ("unknown", .unknown, .running, nil),
            ("other", .unknown, .running, nil),
        ]
        for (name, environment, icon, command) in states {
            let state = shown(says(name))
            try check(state.environment == environment && state.icon(newerRelease: false) == icon && state.environmentCommand == command, "the state of " + name)
            try check(state.icon(newerRelease: true) == (icon == .error || icon == .busy ? icon : .update), "a newer release with " + name)
            try check(shown(says(name, workbench: false)).environmentCommand == nil, "a command for a page without the workbench: " + name)
        }
        try check(shown(says("running", status: "运行中", network: "外网已放行")).status(disconnected: "未连接") == "运行中 · 外网已放行", "network after the state")
        try check(shown(says("running", status: "运行中")).status(disconnected: "未连接") == "运行中", "state without the network")
        try check(shown(says("unknown", workbench: false, status: "已锁定")).status(disconnected: "未连接") == "已锁定", "the lock screen's own state")
        try check(shown(.none).status(disconnected: "未连接") == "", "a page that says nothing was named 未连接")
        try check(shown(says("running", status: String(repeating: "长", count: 200))).status(disconnected: "").count == 80, "long state not cut")
        // The body comes from the page as it is.
        let odd = shown(TrayReport(["environment": 1, "status": ["运行中"], "network": NSNull(), "workbench": "true"]))
        try check(odd.environment == .unknown && odd.status(disconnected: "未连接") == "" && !odd.workbench, "a body of other types")

        // A page can report before its load finishes, and again once shown.
        var early = TrayState()
        early.showConnecting(); early.pageLeaves(); early.pageSays(says("running"))
        try nothing(early, .running, "from a page not shown yet")
        early.showPage()
        try check(early.environmentCommand == "stopEnvironment", "a report made while loading was lost")

        // Navigating or reloading by itself, the page takes its state along.
        var moved = shown(says("running"))
        moved.pageLeaves()
        try check(moved.environment == .unknown && !moved.workbench && moved.status(disconnected: "未连接") == "", "state kept after the page left")
        moved.pageSays(says("stopped"))
        try check(moved.environmentCommand == "startEnvironment", "the new page's state")
    }

    private static func window() throws {
        // Reconnecting, reloading the interface and a pending update.
        let screens: [(inout TrayState) -> Void] = [{ $0.showConnecting() }, { $0.showChoice() }]
        for show in screens {
            var state = shown(says("running"))
            show(&state)
            try nothing(state, .running, "under the window's own screen")
            state.pageSays(says("running"))
            try nothing(state, .running, "from a page under the window's own screen")
        }

        // The error screen: a page that recovers under it neither clears the
        // mark nor offers 停止环境, whose confirmation nobody could see.
        var failed = shown(says("running"))
        failed.showError()
        try nothing(failed, .error, "on the error screen")
        failed.pageSays(says("running"))
        try nothing(failed, .error, "from a page under the error screen")
        failed.showConnecting()
        try nothing(failed, .error, "while trying again")
        failed.showError()
        try nothing(failed, .error, "after failing again")
        failed.showConnecting(); failed.pageLeaves()
        // Opened, with a page that has no environment state (locked).
        failed.pageSays(says("unknown", workbench: false, status: "已锁定"))
        failed.showPage()
        try check(failed.icon(newerRelease: false) == .running && failed.status(disconnected: "未连接") == "已锁定", "the error mark stayed after the page opened")
        failed.showError(); failed.showChoice()
        try nothing(failed, .running, "with a pending update after an error")

        // A page's own error is over when it says something else.
        var lost = shown(says("error", status: "连接中断"))
        try check(lost.icon(newerRelease: true) == .error && lost.status(disconnected: "未连接") == "连接中断" && lost.environmentCommand == nil && lost.workbench, "a lost connection")
        lost.pageSays(says("running"))
        try check(lost.icon(newerRelease: false) == .running && lost.environmentCommand == "stopEnvironment", "the error mark stayed after reconnecting")
    }

    private static func menu() throws {
        // The menu is open while the state changes: its row does what it says
        // or nothing, and never the opposite.
        var menu = shown(says("running"))
        var offered = menu.environmentCommand
        try check(menu.stillOffered(offered) == "stopEnvironment", "停止环境 did nothing")
        for next in ["stopped", "starting", "stopping", "busy", "error", "unknown"] {
            menu.pageSays(says(next))
            try check(menu.stillOffered(offered) == nil, "停止环境 acted once the environment was " + next)
        }
        menu.pageSays(says("running"))
        menu.showError()
        try check(menu.stillOffered(offered) == nil, "停止环境 acted on a page under the error screen")
        try check(menu.stillOffered(nil) == nil, "a disabled row acted")
        menu = shown(says("stopped"))
        offered = menu.environmentCommand
        menu.pageSays(says("running"))
        try check(menu.stillOffered(offered) == nil, "启动环境 stopped the environment")
    }

    private static func updateRow() throws {
        // The update row: in 设置 → 关于 with the workbench, else the release
        // page, also with a newer version named on the row.
        try check(shown(says("running")).update(newerRelease: false) == .check, "检查更新 with the workbench")
        try check(shown(says("running")).update(newerRelease: true) == .show, "有新版本 with the workbench")
        try check(shown(says("error", status: "连接中断")).update(newerRelease: false) == .check, "检查更新 while the connection is lost")
        let changes: [(String, (inout TrayState) -> Void)] = [
            ("locked or first run", { $0.pageSays(says("unknown", workbench: false, status: "已锁定")) }),
            ("crashed", { $0.pageSays(says("error", workbench: false, status: "界面异常")) }),
            ("navigating", { $0.pageLeaves() }),
            ("connecting", { $0.showConnecting() }),
            ("a pending update", { $0.showChoice() }),
            ("the error screen", { $0.showError() }),
        ]
        for (name, change) in changes {
            for newer in [false, true] {
                // Open with the workbench: it goes, so the row does nothing,
                // and not something else. Back in time, it acts again.
                var update = shown(says("running"))
                var row = update.update(newerRelease: newer)
                change(&update)
                try check(update.update(newerRelease: newer) == .releasePage, "no release page: " + name)
                try check(update.stillOffered(row) == nil, "the row acted without the workbench: " + name)
                // Open without it: the release page, also once it is back.
                row = update.update(newerRelease: newer)
                try check(update.stillOffered(row) == .releasePage, "the release page did not open: " + name)
                update.pageSays(says("running")); update.showPage()
                try check(update.stillOffered(row) == .releasePage, "the row changed once the workbench was back: " + name)
                try check(update.stillOffered(update.update(newerRelease: newer)) == (newer ? .show : .check), "the workbench's row after " + name)
            }
        }
    }

    private static func releases() throws {
        // A newer release stays offered until the App is current.
        let steps: [(phase: String?, latest: String?, expected: String?)] = [
            ("checking", nil, nil),
            ("failed", nil, nil),
            ("manual", nil, nil),
            ("available", "0.2.6", "0.2.6"),
            ("checking", "0.2.6", "0.2.6"),
            ("failed", nil, "0.2.6"),
            ("waiting", "", "0.2.6"),
            (nil, nil, "0.2.6"),
            ("available", "0.2.7", "0.2.7"),
            ("downloading", "0.2.7", "0.2.7"),
            ("failed", "0.2.7", "0.2.7"),
            ("ready", "0.2.7", "0.2.7"),
            // "current" can still carry the version an earlier check found.
            ("current", "0.2.7", nil),
            ("checking", "0.2.7", nil),
        ]
        var release: String?
        for (phase, latest, expected) in steps {
            release = TrayState.newerRelease(known: release, phase: phase, latest: latest)
            try check(release == expected, "newer release \(release ?? "none") after \(phase ?? "none")")
        }
        // Only an update the App can install takes the icon.
        var installable = false
        for (phase, expected) in [("manual", false), ("checking", false), ("failed", false), ("available", true), ("checking", true), ("failed", true),
                                  ("downloading", true), ("ready", true), ("manual", false), ("ready", true), ("current", false)] {
            installable = TrayState.installable(known: installable, phase: phase)
            try check(installable == expected, "installable \(installable) after \(phase)")
        }
    }
}
