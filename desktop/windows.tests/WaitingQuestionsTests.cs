using System.Text.Json;
using Cage.Windows;

// The mark for questions that wait while the user is in another program, and
// where it is: over the taskbar button, or on the tray icon while the window
// has none.
internal static class WaitingQuestionsTests
{
    internal static void Run()
    {
        var assertions = 0;
        void Check(bool condition, string message) { assertions++; if (!condition) throw new Exception("waiting questions: " + message); }

        // In front, the question is there to see: no light and no mark.
        var questions = new WaitingQuestions();
        Check(!questions.Report(["a"], inFront: true) && !questions.Marked, "a question in the active window was marked");
        // A message or a file dialog of the window's own is not leaving it.
        questions.Left(inFront: true);
        Check(!questions.Marked, "the window's own dialog put up the mark");
        // The user goes elsewhere without an answer: the mark, without the light.
        questions.Left(inFront: false);
        Check(questions.Marked, "no mark after leaving the window with a question open");
        Check(!questions.Report(["a"], inFront: false), "a question already seen lit the button");
        Check(!questions.Report([], inFront: false) && !questions.Marked, "the mark stayed after the answer");
        questions.Left(inFront: false);
        Check(!questions.Marked, "a mark with nothing waiting");

        // In another program: the button lights up once for each new question,
        // and the mark holds still until the last one is over.
        questions = new WaitingQuestions();
        Check(questions.Report(["a"], inFront: false) && questions.Marked, "no light for a new question");
        Check(!questions.Report(["a"], inFront: false) && questions.Marked, "the same question lit the button again");
        Check(questions.Report(["a", "b"], inFront: false) && questions.Marked, "no light for a second question");
        Check(!questions.Report(["b"], inFront: true) && questions.Marked, "the mark went before the last question");
        questions.Left(inFront: false);
        Check(questions.Marked, "the mark went on leaving the window");
        Check(!questions.Report([], inFront: true) && !questions.Marked, "the mark stayed after the last question");

        // The page is loaded again and tells the open question again.
        questions = new WaitingQuestions();
        questions.Report(["a"], inFront: false);
        questions.Clear();
        Check(!questions.Marked, "the mark outlived the page");
        Check(!questions.Report(["a"], inFront: false) && questions.Marked, "a question told again lit the button, or lost its mark");

        // Many questions later the first is forgotten, not the latest.
        questions = new WaitingQuestions();
        for (var i = 0; i < 100; i++) Check(questions.Report(["q" + i], inFront: false), "no light for question " + i);
        Check(!questions.Report(["q99"], inFront: false), "the latest question was forgotten");

        static string[] Parse(string json) { using var document = JsonDocument.Parse(json); return WaitingQuestions.Parse(document.RootElement); }
        Check(Parse("""{"ids":["a","b"]}""") is ["a", "b"], "the questions' IDs");
        Check(Parse("""{"ids":["a",1,null,""]}""") is ["a"], "IDs that are none");
        Check(Parse("""{"ids":"a"}""") is [] && Parse("{}") is [], "a request without IDs");
        Check(Parse(JsonSerializer.Serialize(new { ids = Enumerable.Range(0, 500).Select(i => "q" + i) })).Length == 64, "too many IDs");
        Check(Parse(JsonSerializer.Serialize(new { ids = new[] { new string('x', 200) } })) is [], "a long ID");

        // Where: the tray only while the window is hidden, and before the
        // environment's own states, but never over an error.
        static TrayState Shown(string environment)
        {
            var state = new TrayState();
            state.PageSays(TrayReport.Parse(environment, "状态", "", true)); state.ShowPage();
            return state;
        }
        foreach (var (environment, icon) in new[] { ("running", "running"), ("stopped", "stopped"), ("busy", "busy"), ("error", "error") })
        {
            var tray = Shown(environment);
            Check(tray.Ask(["a"], inFront: false) && tray.Asks, "a question went unmarked: " + environment);
            Check(tray.Icon(false, windowShown: true) == icon, "the tray repeats the taskbar's mark: " + environment);
            Check(tray.Icon(true, windowShown: false) == (environment == "error" ? "error" : "approval"), "the tray icon of a hidden window: " + environment);
            Check(tray.Tip("未连接", "等待授权", windowShown: true) == "状态", "the tooltip of a window that shows: " + environment);
            Check(tray.Tip("未连接", "等待授权", windowShown: false) == (environment == "error" ? "状态 · 等待授权" : "等待授权"), "the tooltip of a hidden window: " + environment);
            tray.Ask([], inFront: false);
            Check(!tray.Asks && tray.Icon(false, windowShown: false) == icon, "the tray's mark stayed after the answer: " + environment);
            Check(tray.Tip("未连接", "等待授权", windowShown: false) == "状态", "the tooltip after the answer: " + environment);
        }
        // An outage is checked again by itself, a question ends: that one shows
        // first, and the tooltip names both.
        var outage = new TrayState();
        outage.PageSays(TrayReport.Parse("running", "外网已关闭", "", true, outage: true)); outage.ShowPage();
        outage.Ask(["a"], inFront: false);
        Check(outage.Icon(false, windowShown: false) == "approval" && outage.Icon(false, windowShown: true) == "error", "the tray icon of a question during an outage");
        Check(outage.Tip("未连接", "等待授权", windowShown: false) == "外网已关闭 · 等待授权", "the tooltip of a question during an outage");
        outage.Ask([], inFront: false);
        Check(outage.Icon(false, windowShown: false) == "error", "the outage's mark after the answer");
        // The page is replaced, or the window shows its own screen over it.
        foreach (var (name, change) in new (string, Action<TrayState>)[] {
            ("navigating", state => state.PageLeaves()),
            ("connecting", state => state.ShowConnecting()),
            ("the error screen", state => state.ShowError()),
        })
        {
            var tray = Shown("running");
            tray.Ask(["a"], inFront: false);
            change(tray);
            Check(!tray.Questions.Marked && !tray.Asks, "a mark without its page: " + name);
        }
        // An old page under the window's own screen still tells of a question:
        // it is marked once the page is there to answer it on.
        var covered = Shown("running");
        covered.ShowError();
        Check(!covered.Ask(["b"], inFront: false) && !covered.Asks && covered.Icon(false, windowShown: false) == "error", "a question under the error screen was marked");
        covered.ShowPage();
        Check(covered.Asks && covered.Icon(false, windowShown: false) == "approval", "a question from before the page showed was lost");

        Console.WriteLine($"Windows waiting questions: {assertions} assertions passed.");
    }

#if WINDOWS
    // The button's light ends by itself, and a second one starts its time again.
    internal static void RunLight()
    {
        using var window = new Form { ShowInTaskbar = false };
        _ = window.Handle;
        using var button = new TaskbarButton(window);
        void Pump(int milliseconds)
        {
            var until = Environment.TickCount64 + milliseconds;
            while (Environment.TickCount64 < until) { Application.DoEvents(); Thread.Sleep(10); }
        }
        if (TaskbarButton.InFront(window)) throw new Exception("a hidden window is in front");
        button.LightOnce();
        if (!button.Lit) throw new Exception("the taskbar button did not light up");
        Pump(TaskbarButton.LightFor / 2);
        button.LightOnce();
        Pump(TaskbarButton.LightFor * 3 / 4);
        if (!button.Lit) throw new Exception("the first light's end took away the second");
        Pump(TaskbarButton.LightFor);
        if (button.Lit) throw new Exception("the taskbar button stays lit");
        Console.WriteLine("Windows taskbar light: ends by itself.");
    }
#endif
}
