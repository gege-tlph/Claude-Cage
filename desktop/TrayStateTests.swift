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
    private static func says(_ environment: String, workbench: Bool = true, status: String = "状态", network: String = "", outage: Bool = false) -> TrayReport {
        TrayReport(["environment": environment, "status": status, "network": network, "workbench": workbench, "outage": outage])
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
            try outages()
            try questions()
            try questionMarks()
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

    // The network closed by itself: the error's mark, and the environment that
    // still runs can be stopped.
    private static func outages() throws {
        let outage = shown(says("running", status: "外网已关闭", outage: true))
        try check(outage.icon(newerRelease: false) == .error && outage.icon(newerRelease: true) == .error, "an outage has no mark")
        try check(outage.environmentCommand == "stopEnvironment", "停止环境 is gone in an outage")
        try check(outage.status(disconnected: "未连接") == "外网已关闭", "an outage is not named")
        // Only a running environment has a network that can close.
        for environment in ["stopped", "starting", "busy", "unknown"] {
            try check(!shown(says(environment, outage: true)).outage, "an outage without a running environment: " + environment)
        }
        try check(!shown(TrayReport(["environment": "running", "outage": "true"])).outage, "an outage of another type")
        var over = outage
        over.pageSays(says("running"))
        try check(over.icon(newerRelease: false) == .running, "the mark stayed after the outage")
        over = outage
        over.showConnecting()
        try nothing(over, .running, "after an outage")
    }

    // As desktop/windows.tests/WaitingQuestionsTests.cs.
    private static func questions() throws {
        // In front, the question is there to see: no bounce and no mark.
        var questions = CageWaitingQuestions()
        try check(!questions.report(["a"], inFront: true) && !questions.marked, "a question in the window in use was marked")
        questions.left(inFront: true)
        try check(!questions.marked, "the window's own dialog put up the mark")
        // The user goes elsewhere without an answer: the mark, without the bounce.
        questions.left(inFront: false)
        try check(questions.marked, "no mark after leaving the window with a question open")
        try check(!questions.report(["a"], inFront: false), "a question already seen bounced the icon")
        try check(!questions.report([], inFront: false) && !questions.marked, "the mark stayed after the answer")
        questions.left(inFront: false)
        try check(!questions.marked, "a mark with nothing waiting")

        // In another App: one bounce for each new question, and the mark holds
        // still until the last one is over.
        questions = CageWaitingQuestions()
        try check(questions.report(["a"], inFront: false) && questions.marked, "no bounce for a new question")
        try check(!questions.report(["a"], inFront: false) && questions.marked, "the same question bounced the icon again")
        try check(questions.report(["a", "b"], inFront: false) && questions.marked, "no bounce for a second question")
        try check(!questions.report(["b"], inFront: true) && questions.marked, "the mark went before the last question")
        questions.left(inFront: false)
        try check(questions.marked, "the mark went on leaving the window")
        try check(!questions.report([], inFront: true) && !questions.marked, "the mark stayed after the last question")

        // The page is loaded again and tells the open question again.
        questions = CageWaitingQuestions()
        _ = questions.report(["a"], inFront: false)
        questions.clear()
        try check(!questions.marked, "the mark outlived the page")
        try check(!questions.report(["a"], inFront: false) && questions.marked, "a question told again bounced the icon, or lost its mark")

        // Many questions later the first is forgotten, not the latest.
        questions = CageWaitingQuestions()
        for i in 0..<100 { try check(questions.report(["q\(i)"], inFront: false), "no bounce for question \(i)") }
        try check(!questions.report(["q99"], inFront: false), "the latest question was forgotten")

        try check(CageWaitingQuestions.parse(["ids": ["a", "b"]]) == ["a", "b"], "the questions' IDs")
        try check(CageWaitingQuestions.parse(["ids": ["a", 1, NSNull(), ""]]) == ["a"], "IDs that are none")
        try check(CageWaitingQuestions.parse(["ids": "a"]).isEmpty && CageWaitingQuestions.parse([:]).isEmpty, "a request without IDs")
        try check(CageWaitingQuestions.parse(["ids": (0..<500).map { "q\($0)" }]).count == 64, "too many IDs")
        try check(CageWaitingQuestions.parse(["ids": [String(repeating: "x", count: 200)]]).isEmpty, "a long ID")
    }

    // Where the mark is: on the menu bar icon only while the window is closed,
    // and before the environment's own states, but never over an error.
    private static func questionMarks() throws {
        for (environment, icon) in [("running", TrayIcon.running), ("stopped", .stopped), ("busy", .busy), ("error", .error)] {
            var state = shown(says(environment))
            let fails = environment == "error"
            try check(state.ask(["a"], inFront: false) && state.asks, "a question went unmarked: " + environment)
            try check(state.icon(newerRelease: false, windowShown: true) == icon, "the menu bar repeats the Dock's mark: " + environment)
            try check(state.icon(newerRelease: true, windowShown: false) == (fails ? .error : .approval), "the icon of a closed window: " + environment)
            try check(state.tip(disconnected: "未连接", waiting: "等待授权", windowShown: true) == "状态", "the words of a window that shows: " + environment)
            try check(state.tip(disconnected: "未连接", waiting: "等待授权", windowShown: false) == (fails ? "状态 · 等待授权" : "等待授权"), "the words of a closed window: " + environment)
            _ = state.ask([], inFront: false)
            try check(!state.asks && state.icon(newerRelease: false, windowShown: false) == icon, "the mark stayed after the answer: " + environment)
            try check(state.tip(disconnected: "未连接", waiting: "等待授权", windowShown: false) == "状态", "the words after the answer: " + environment)
        }
        // An outage is checked again by itself, a question ends: that one shows
        // first, and the words name both.
        var outage = shown(says("running", status: "外网已关闭", outage: true))
        _ = outage.ask(["a"], inFront: false)
        try check(outage.icon(newerRelease: false, windowShown: false) == .approval && outage.icon(newerRelease: false, windowShown: true) == .error, "the icon of a question during an outage")
        try check(outage.tip(disconnected: "未连接", waiting: "等待授权", windowShown: false) == "外网已关闭 · 等待授权", "the words of a question during an outage")
        _ = outage.ask([], inFront: false)
        try check(outage.icon(newerRelease: false, windowShown: false) == .error, "the outage's mark after the answer")
        // The page is replaced, or the window shows its own screen over it.
        for (name, change) in [("navigating", { $0.pageLeaves() }), ("connecting", { $0.showConnecting() }), ("the error screen", { $0.showError() })] as [(String, (inout TrayState) -> Void)] {
            var state = shown(says("running"))
            _ = state.ask(["a"], inFront: false)
            change(&state)
            try check(!state.asks, "a mark without its page: " + name)
            state.showPage()
            try check(!state.asks, "a mark came back without its question: " + name)
        }
        // An old page under the window's own screen still tells of a question:
        // it is marked once the page is there to answer it on.
        var covered = shown(says("running"))
        covered.showError()
        try check(!covered.ask(["b"], inFront: false) && !covered.asks && covered.icon(newerRelease: false, windowShown: false) == .error, "a question under the error screen was marked")
        covered.showPage()
        try check(covered.asks && covered.icon(newerRelease: false, windowShown: false) == .approval, "a question from before the page showed was lost")
    }
}
