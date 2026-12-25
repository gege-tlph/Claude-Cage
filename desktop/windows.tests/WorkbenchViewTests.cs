#if WINDOWS
using System.Runtime.ExceptionServices;
using System.Text.Json;
using Cage.Windows;
using Microsoft.Web.WebView2.Core;

// The page is told when its window goes to the tray and when it is back.
internal static class WorkbenchViewTests
{
    internal static void Run()
    {
        Exception? failure = null;
        var thread = new Thread(() =>
        {
            var data = Directory.CreateTempSubdirectory("cage-view-");
            try
            {
                using var window = new Shell(data.FullName);
                Application.Run(window);
                failure = window.Failure;
            }
            catch (Exception error) { failure = error; }
            // The browser ends a moment after its last page.
            for (var i = 0; data.Exists && i < 50; i++)
            {
                try { data.Delete(true); }
                catch (Exception error) when (error is IOException or UnauthorizedAccessException) { Thread.Sleep(100); }
                data.Refresh();
            }
        })
        { IsBackground = true, Name = "Cage page visibility regression" };
        thread.SetApartmentState(ApartmentState.STA);
        thread.Start();
        if (!thread.Join(TimeSpan.FromSeconds(90))) throw new TimeoutException("Page visibility regression did not complete");
        if (failure is WebView2RuntimeNotFoundException) { Console.WriteLine("Windows page visibility: skipped, no WebView2 Runtime."); return; }
        if (failure != null) ExceptionDispatchInfo.Capture(failure).Throw();
        Console.WriteLine("Windows page visibility: the tray, a page loaded there and the way back passed.");
    }

    // Beside the screens and never active: nothing of it is seen.
    private sealed class Shell : Form
    {
        private readonly WorkbenchView web = new() { Dock = DockStyle.Fill, Visible = false };
        internal Exception? Failure;
        protected override bool ShowWithoutActivation => true;
        protected override CreateParams CreateParams { get { var value = base.CreateParams; value.ExStyle |= 0x08000000 | 0x80; return value; } } // WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW

        internal Shell(string data)
        {
            ShowInTaskbar = false; FormBorderStyle = FormBorderStyle.None; StartPosition = FormStartPosition.Manual;
            var screens = SystemInformation.VirtualScreen;
            Bounds = new Rectangle(screens.Right + 64, screens.Top, 640, 480);
            Controls.Add(web);
            Shown += async (_, _) =>
            {
                try { await Check(data); }
                catch (Exception error) { Failure = error; }
                Close();
            };
        }

        private async Task Check(string data)
        {
            // Whether the screen is locked meanwhile must not matter here.
            var options = new CoreWebView2EnvironmentOptions(WorkbenchView.Options.AdditionalBrowserArguments + ",CalculateNativeWinOcclusion");
            await web.EnsureCoreWebView2Async(await CoreWebView2Environment.CreateAsync(null, data, options));
            await LoadPage();
            web.Show();
            await Expect("visible", "shown");
            web.HideToTray(this);
            if (Visible || web.Visible) throw new Exception("the window did not go to the tray");
            await Expect("hidden", "in the tray");
            // MainWindow shows the page's control after each load.
            await LoadPage();
            web.Show();
            await Expect("hidden", "loaded again in the tray");
            Show();
            if (!web.Visible) throw new Exception("the page did not come back with its window");
            await Expect("visible", "back from the tray");
        }

        private async Task LoadPage()
        {
            var loaded = new TaskCompletionSource();
            void Completed(object? sender, CoreWebView2NavigationCompletedEventArgs e) => loaded.TrySetResult();
            web.CoreWebView2.NavigationCompleted += Completed;
            web.CoreWebView2.NavigateToString("<!doctype html><title>page</title>");
            await loaded.Task.WaitAsync(TimeSpan.FromSeconds(30));
            web.CoreWebView2.NavigationCompleted -= Completed;
        }

        private async Task Expect(string state, string when)
        {
            var said = "";
            for (var i = 0; i < 100; i++)
            {
                said = JsonSerializer.Deserialize<string>(await web.CoreWebView2.ExecuteScriptAsync("document.visibilityState"));
                if (said == state) return;
                await Task.Delay(50);
            }
            throw new Exception($"the page is {said} {when}");
        }
    }
}
#endif
