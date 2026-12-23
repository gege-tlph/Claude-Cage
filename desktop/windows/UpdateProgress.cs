using System.Diagnostics;
using System.Runtime.InteropServices;

namespace Cage.Windows;

// The update helper's window, from the backup until the new version
// confirms, or until the result of a failure is closed. The helper's thread
// does the work; the window has a thread of its own. A start of the App
// while the update runs only brings it forward (BringForward), so that start
// does not hold the program folder.
internal sealed class UpdateProgress : IUpdateProgressView, IRecoveryView
{
    private static readonly string[] Steps = ["备份", "停止环境", "安装", "启动新版"];

    [DllImport("user32.dll")] private static extern bool SetForegroundWindow(IntPtr window);

    // A start of the App asks the update window to come forward. False when
    // no update runs with a window (also once its result shows). target: the
    // folder that start is in, for a repair of it that waits for its user.
    public static bool BringForward(string instanceKey, string? target = null) => ShowRequests.BringForward(instanceKey, target);

    private readonly UpdateWindow window;
    private readonly Thread thread;
    private ShowRequests? requests;
    private readonly TaskCompletionSource closed = new(TaskCreationOptions.RunContinuationsAsynchronously);
    private int current = -1;

    private UpdateProgress(string versions, string instanceKey, IReadOnlyList<string> steps, string? target)
    {
        UpdateWindow? created = null;
        Exception? failure = null;
        // Not disposed: the window may raise HandleCreated again later.
        var ready = new ManualResetEventSlim();
        thread = new Thread(() =>
        {
            try
            {
                created = new UpdateWindow(versions, steps) { Closable = false };
                created.FormClosed += (_, _) => closed.TrySetResult();
                created.HandleCreated += (_, _) => ready.Set();
                Application.Run(created);
            }
            catch (Exception error) { failure = error; ready.Set(); }
            finally { closed.TrySetResult(); }
        }) { IsBackground = true, Name = "Cage update window" };
        thread.SetApartmentState(ApartmentState.STA);
        thread.Start();
        if (!ready.Wait(TimeSpan.FromSeconds(10)) || failure != null || created == null)
            throw new InvalidOperationException("更新窗口无法打开", failure);
        window = created;
        requests = new ShowRequests(instanceKey, target, () => Post(Restore));
    }

    // Null when no window can be shown: the update then runs without one.
    public static UpdateProgress? Open(string versions, string instanceKey) => Open(versions, instanceKey, Steps);

    // The repair of an interrupted installation: only that it runs.
    public static UpdateProgress? OpenRecovery(string instanceKey, string target) => Open(InterfaceLanguage.Text("正在恢复上次中断的更新"), instanceKey, [], target);

    private static UpdateProgress? Open(string versions, string instanceKey, IReadOnlyList<string> steps, string? target = null)
    {
        try { return new UpdateProgress(versions, instanceKey, steps, target); }
        catch (Exception error) when (error is InvalidOperationException or IOException or UnauthorizedAccessException or WaitHandleCannotBeOpenedException) { return null; }
    }

    public Task Closed => closed.Task;

    public void Step(int index, int? percent = null)
    {
        current = index;
        Post(() => window.SetStep(index, percent));
    }

    public void Status(string format, string version) => Post(() => window.SetStatus(InterfaceLanguage.Format(format, version)));

    // Starts of the App are no longer held from here: they run as usual
    // while the result stays until it is closed.
    public void Fail(string format, string version, string? detail, string target, bool canOpen)
    {
        StopShowing();
        var index = Math.Max(current, 0);
        Post(() =>
        {
            var next = new List<(string, Action<Button>)>();
            if (canOpen) next.Add(("打开 Cage lite", _ => { StartApp(target); window.Close(); }));
            next.Add(("导出诊断包", button => Export(target, button)));
            window.Fail(index, InterfaceLanguage.Format(format, version), next.ToArray());
            window.SetDetail(detail);
            Restore();
            window.Flash();
        });
    }

    public void Raise() => Post(Restore);

    public bool Working
    {
        set
        {
            if (requests != null) requests.Working = value;
            if (value) Post(window.Resume);
        }
    }

    // Unlike Fail, a start from the same folder keeps bringing this window
    // forward: it would only meet the same obstacle.
    public async Task<bool> Ask(string reason, bool retry, bool releases)
    {
        var answer = new TaskCompletionSource<bool>(TaskCreationOptions.RunContinuationsAsynchronously);
        Post(() =>
        {
            var next = new List<(string, Action<Button>)>();
            if (retry) next.Add(("重试", _ => answer.TrySetResult(true)));
            if (releases) next.Add(("打开发布页", _ => OpenReleases()));
            window.SetReason(reason);
            window.Fail(0, InterfaceLanguage.Text("恢复未完成"), next.ToArray());
            Restore();
            window.Flash();
        });
        await Task.WhenAny(answer.Task, closed.Task);
        return answer.Task.IsCompletedSuccessfully;
    }

    private static void OpenReleases()
    {
        try { Process.Start(new ProcessStartInfo(InstallationRecovery.ReleasesPage) { UseShellExecute = true })?.Dispose(); }
        catch (System.ComponentModel.Win32Exception error)
        {
            MessageBox.Show(InterfaceLanguage.Format("打开发布页失败，原因是 Windows 打不开网页（错误代码 {0}）。解决建议：检查默认浏览器后重试。", error.NativeErrorCode.ToString()), "Cage lite");
        }
    }

    private static void StartApp(string target)
    {
        try { Process.Start(new ProcessStartInfo(Path.Combine(target, "Cage.exe")) { UseShellExecute = false, WorkingDirectory = target })?.Dispose(); }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or IOException) { }
    }

    // The installation's own backend writes the bundle, as the App does.
    private void Export(string target, Button button)
    {
        using var picker = new SaveFileDialog { Title = InterfaceLanguage.Text("导出诊断包"), Filter = InterfaceLanguage.Text("诊断包 (*.zip)") + "|*.zip", FileName = "cage-diagnostics.zip", DefaultExt = "zip", AddExtension = true };
        if (picker.ShowDialog(window) != DialogResult.OK) return;
        var file = picker.FileName;
        button.Enabled = false;
        _ = Task.Run(async () =>
        {
            var exported = false;
            try
            {
                var (exit, _) = await Backend.JsonAt(Path.Combine(target, "resources", "cage.exe"), ["diagnostics", "--json", "--connection", "local", file], deadline: TimeSpan.FromSeconds(60));
                exported = exit == 0;
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException or OperationCanceledException or System.ComponentModel.Win32Exception or System.Text.Json.JsonException) { }
            Post(() =>
            {
                button.Text = InterfaceLanguage.Text(exported ? "已导出诊断包" : "导出失败");
                button.Enabled = !exported;
            });
        });
    }

    private void Close() => Post(() => { window.Closable = true; window.Close(); });

    private void Restore()
    {
        window.Show(); SetForegroundWindow(window.Handle); window.Lift();
    }

    private void Post(Action action)
    {
        try { if (!window.IsDisposed && window.IsHandleCreated) window.BeginInvoke(action); }
        catch (InvalidOperationException) { }
    }

    private void StopShowing()
    {
        requests?.Dispose(); requests = null;
    }

    public void Dispose()
    {
        StopShowing();
        Close();
        thread.Join(TimeSpan.FromSeconds(5));
    }
}
