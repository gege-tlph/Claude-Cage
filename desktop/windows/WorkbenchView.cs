using Microsoft.Web.WebView2.Core;
using Microsoft.Web.WebView2.WinForms;

namespace Cage.Windows;

// The page's control, and how a page that nobody sees is run.
internal sealed class WorkbenchView : WebView2
{
    // Once a page has been hidden for 5 minutes, its repeated timers and the
    // time limits of its requests can come a minute late. In the tray and
    // minimized the page still says how the environment is (TrayState): it
    // keeps the once a second of the first minutes. Every WebView2 on the same
    // data folder has to be given the same arguments.
    internal static CoreWebView2EnvironmentOptions Options => new("--disable-features=IntensiveWakeUpThrottling");

    // Hides the window, and tells the page: Windows Forms tells a control when
    // its window shows again but not when it hides, so the page would go on
    // drawing at the screen's rate in the tray. The window goes first: without
    // the page in it, it would fade out blank.
    internal void HideToTray(Form window)
    {
        window.Hide();
        OnVisibleChanged(EventArgs.Empty);
    }
}
