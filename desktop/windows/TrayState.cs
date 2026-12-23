namespace Cage.Windows;

// The environment as the tray's icon and menu header show it. Error is a real
// one: the page cannot reach the backend, or the page itself broke.
internal enum TrayEnvironment { Unknown, Running, Stopped, Starting, Stopping, Busy, Error }

// What the menu's update row does: check in 设置 → 关于, show the version
// found there, or open the release page in the browser.
internal enum TrayUpdate { Check, Show, ReleasePage }

// What the page says about the environment (trayState, ui/src/tray-state.mjs).
// Workbench: the page takes 启动/停止环境, 关于 and 检查更新.
// Outage: the environment runs, but its network closed by itself.
internal sealed record TrayReport(TrayEnvironment Environment, string Status, string Network, bool Workbench, bool Outage = false)
{
    internal static readonly TrayReport None = new(TrayEnvironment.Unknown, "", "", false);

    internal static TrayReport Parse(string environment, string status, string network, bool workbench, bool outage = false)
    {
        static string Short(string value) => value.Length > 80 ? value[..80] : value;
        return new(environment switch {
            "running" => TrayEnvironment.Running,
            "stopped" => TrayEnvironment.Stopped,
            "starting" => TrayEnvironment.Starting,
            "stopping" => TrayEnvironment.Stopping,
            "busy" => TrayEnvironment.Busy,
            "error" => TrayEnvironment.Error,
            _ => TrayEnvironment.Unknown,
        }, Short(status), Short(network), workbench, outage);
    }
}

// What the tray shows, from its two sources:
//  - the page says how the environment is, and takes that back when it goes
//    (ui/src/tray-state.mjs); a new document starts with nothing said.
//  - the window says what it shows. What a page says counts only while the
//    window shows that page: under the connecting or error screen an old page
//    can still run and report, but nobody can see it or its confirmation.
// The error mark goes up with an error and down when that error is over: the
// page says something else, or the window shows the page or has the backend's
// answer. Trying again does not take it down by itself.
internal sealed class TrayState
{
    private TrayReport report = TrayReport.None;
    private bool pageShown, failed;

    // The page's questions, which go with it as what it said does. Under the
    // window's own screen nobody can answer one, so none is marked.
    internal WaitingQuestions Questions { get; } = new();
    internal bool Asks => pageShown && Questions.Marked;
    internal bool Ask(IReadOnlyList<string> ids, bool inFront) => Questions.Report(ids, inFront) && pageShown;

    private TrayReport Current => pageShown ? report : TrayReport.None;

    internal TrayEnvironment Environment => Current.Environment;
    internal bool Workbench => Current.Workbench;
    internal bool Outage => Current.Outage && Environment == TrayEnvironment.Running;

    // The state in words; without a page, the window's word for that. Empty
    // when the page has nothing to say.
    internal string Status(string disconnected) => !pageShown ? disconnected
        : report.Network.Length > 0 ? report.Status + " · " + report.Network : report.Status;

    // The tray icon's tooltip: the state, or the question that waits while the
    // window is hidden (waiting: its name). Trouble is named with the question.
    internal string Tip(string disconnected, string waiting, bool windowShown)
    {
        var status = Status(disconnected);
        if (!Asks || windowShown) return status;
        return status.Length > 0 && (Outage || Environment == TrayEnvironment.Error) ? status + " · " + waiting : waiting;
    }

    // The workbench's command for the menu's 启动环境 / 停止环境, null while
    // there is nothing to start or stop.
    internal string? EnvironmentCommand => !Workbench ? null : Environment switch {
        TrayEnvironment.Running => "stopEnvironment",
        TrayEnvironment.Stopped => "startEnvironment",
        _ => null,
    };

    // A menu item does what it said when the menu opened, or nothing once that
    // no longer holds: never the opposite command.
    internal string? StillOffered(string? command) => command == EnvironmentCommand ? command : null;

    // Updates are shown by the workbench. Without it, when an update may be
    // what is needed, the row opens the release page.
    internal TrayUpdate Update(bool newerRelease) => !Workbench ? TrayUpdate.ReleasePage
        : newerRelease ? TrayUpdate.Show : TrayUpdate.Check;

    // The same rule: the browser needs no workbench, so the release page still
    // opens when one came up meanwhile. The others need it, and never turn
    // into the browser when it went.
    internal TrayUpdate? StillOffered(TrayUpdate update) => update == TrayUpdate.ReleasePage || Workbench ? update : null;

    // The tray icon (Resources/tray-*.ico, design T3). windowShown: the window
    // has a taskbar button, which then carries the questions' mark instead. A
    // question can be answered for a short time only, so it comes before an
    // outage, which has the error's red dot and is checked again by itself; the
    // environment still runs then, so its command stays.
    internal string Icon(bool newerRelease, bool windowShown = true) => failed || Environment == TrayEnvironment.Error ? "error"
        : Asks && !windowShown ? "approval"
        : Outage ? "error"
        : Environment is TrayEnvironment.Starting or TrayEnvironment.Stopping or TrayEnvironment.Busy ? "busy"
        : newerRelease ? "update"
        : Environment == TrayEnvironment.Stopped ? "stopped"
        : "running";

    // The newer release to offer: one that was found stays while it is checked
    // again and when a check or a download fails, until the App is current.
    internal static string? NewerRelease(string? known, string? phase, string? latest) => phase == "current" ? null
        : latest is { Length: > 0 } && phase is "available" or "ready" or "manual" or "downloading" or "downloaded" or "verifying" or "installing" ? latest
        : known;

    internal void PageSays(TrayReport value) => report = value;

    // The page is being replaced: what it said goes with it.
    internal void PageLeaves() { report = TrayReport.None; Questions.Clear(); }

    internal void ShowPage() { pageShown = true; failed = false; }

    internal void ShowConnecting() { pageShown = false; PageLeaves(); }

    // The backend answered, but with something to decide first (a pending update).
    internal void ShowChoice() { ShowConnecting(); failed = false; }

    internal void ShowError() { ShowConnecting(); failed = true; }
}
