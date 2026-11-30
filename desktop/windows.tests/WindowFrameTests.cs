using System.Drawing;
using System.Drawing.Imaging;
using System.Runtime.ExceptionServices;
using Cage.Windows;

// The custom title bar's geometry, hit testing and button drawing
// (desktop/windows/WindowFrame.cs); the shapes follow ui/src/window-controls.css.
internal static class WindowFrameTests
{
    internal static void Run() => OnUiThread(Checks);

    // Manual check: the buttons in each state, as PNGs in directory.
    internal static void Render(string directory) => OnUiThread(() => RenderStates(directory));

    private static void OnUiThread(Action action)
    {
        Exception? failure = null;
        var thread = new Thread(() =>
        {
            try { action(); }
            catch (Exception error) { failure = error; }
        })
        { IsBackground = true, Name = "Cage window frame regression" };
        thread.SetApartmentState(ApartmentState.STA);
        thread.Start();
        if (!thread.Join(TimeSpan.FromSeconds(15)))
            throw new TimeoutException("Window frame regression did not complete");
        if (failure != null) ExceptionDispatchInfo.Capture(failure).Throw();
    }

    private static readonly Color Surface = ColorTranslator.FromHtml("#f4f4f4");
    private static readonly Color Ink = ColorTranslator.FromHtml("#1a1c1f");

    private static void Checks()
    {
        var assertions = 0;
        void Check(bool value, string message)
        {
            assertions++;
            if (!value) throw new InvalidOperationException(message);
        }

        // 1. Geometry at 100 %: 36 + 36 + 42 wide, the full 32 px row.
        var layout = new FrameLayout(1280, 96, Maximized: false);
        Check(layout.Row == 32, "title bar row is not 32 px at 100 %");
        Check(layout.Close == new Rectangle(1238, 0, 42, 32), "close button is not the last 42 px");
        Check(layout.Maximize == new Rectangle(1202, 0, 36, 32), "maximize button misplaced");
        Check(layout.Minimize == new Rectangle(1166, 0, 36, 32), "minimize button misplaced");
        Check(layout.ResizeTop == 4, "top resize strip is not 4 px");

        // 2. Hit testing: the top edge resizes, corners resize diagonally,
        //    the buttons answer as system buttons (snap layouts on maximize).
        Check(layout.HitTest(new(600, 1), captionRow: false, buttons: true) == WindowFrame.HTTOP, "top edge does not resize");
        Check(layout.HitTest(new(5, 2), false, true) == WindowFrame.HTTOPLEFT, "top-left corner does not resize");
        Check(layout.HitTest(new(1275, 2), false, true) == WindowFrame.HTTOPRIGHT, "top-right corner does not resize");
        Check(layout.HitTest(new(1250, 16), false, true) == WindowFrame.HTCLOSE, "close not hit");
        Check(layout.HitTest(new(1279, 31), false, true) == WindowFrame.HTCLOSE, "close does not reach the right edge");
        Check(layout.HitTest(new(1210, 16), false, true) == WindowFrame.HTMAXBUTTON, "maximize not hit");
        Check(layout.HitTest(new(1170, 16), false, true) == WindowFrame.HTMINBUTTON, "minimize not hit");
        Check(layout.HitTest(new(600, 16), false, true) == WindowFrame.HTCLIENT, "workbench title bar taken from the page");
        Check(layout.HitTest(new(600, 16), true, true) == WindowFrame.HTCAPTION, "caption row does not move the window");
        Check(layout.HitTest(new(600, 32), true, true) == WindowFrame.HTCLIENT, "caption row reaches below the title bar");
        Check(layout.HitTest(new(1250, 16), true, false) == WindowFrame.HTCAPTION, "hidden buttons still answer");

        // 3. Maximized: no edge to drag, and the top-right corner is close.
        var maximized = layout with { Maximized = true };
        Check(maximized.ResizeTop == 0, "maximized window keeps a resize strip");
        Check(maximized.HitTest(new(1279, 0), false, true) == WindowFrame.HTCLOSE, "maximized corner does not hit close");
        Check(maximized.HitTest(new(600, 0), true, true) == WindowFrame.HTCAPTION, "maximized caption row top does not move the window");

        // 4. 150 %: everything scales.
        var large = new FrameLayout(1920, 144, false);
        Check(large.Row == 48 && large.Close.Width == 63 && large.Maximize.Width == 54 && large.ResizeTop == 6, "150 % geometry not scaled");
        Check(large.Buttons.Right == 1920 && large.Buttons.Width == 171, "150 % buttons do not reach the right edge");

        // 5. Drawing at 100 %, 400 px wide: buttons at 286 / 322 / 358.
        using var overlay = new WindowFrameOverlay();
        _ = overlay.Handle;
        overlay.SetColors(Surface, Ink);
        overlay.Arrange(400, 96, maximized: false, captionRow: false, buttons: true);
        using (var idle = Snapshot(overlay))
        {
            Check(idle.GetPixel(303, 16) == Ink, "minimize line missing (row 16)");
            Check(idle.GetPixel(303, 15) == Surface, "minimize line too thick");
            Check(idle.GetPixel(339, 11) == Ink && idle.GetPixel(335, 15) == Ink && idle.GetPixel(344, 20) == Ink, "maximize square missing");
            Check(idle.GetPixel(339, 15) == Surface, "maximize square filled");
            Check(idle.GetPixel(300, 6) == Surface, "idle button shows a tile");
        }
        overlay.SetState(FrameButton.Minimize, FrameButton.None);
        using (var hovered = Snapshot(overlay))
            Check(hovered.GetPixel(300, 6) == WindowChrome.Mix(Surface, Ink, 0.09), "minimize hover tile is not ink at 9 %");
        overlay.SetState(FrameButton.Minimize, FrameButton.Minimize);
        using (var pressed = Snapshot(overlay))
            Check(pressed.GetPixel(300, 6) == WindowChrome.Mix(Surface, Ink, 0.15), "minimize pressed tile is not ink at 15 %");
        overlay.SetState(FrameButton.Close, FrameButton.None);
        using (var closeHover = Snapshot(overlay))
        {
            Check(closeHover.GetPixel(376, 6) == WindowFrameOverlay.CloseHover, "close hover is not #c42b1c");
            Check(closeHover.GetPixel(395, 16) == Surface, "close tile runs into its 7 px right inset");
            Check(closeHover.GetPixel(376, 16).GetBrightness() > 0.8f, "close glyph is not white on red");
            Check(closeHover.GetPixel(376, 2) == Surface, "close tile covers its 4 px top inset");
        }
        overlay.SetState(FrameButton.Close, FrameButton.Close);
        using (var closePressed = Snapshot(overlay))
            Check(closePressed.GetPixel(376, 6) == WindowFrameOverlay.ClosePressed, "close pressed is not #b22a1b");

        // 6. Maximized shows the restore glyph: a front square 2 px lower.
        overlay.SetState(FrameButton.None, FrameButton.None);
        overlay.Arrange(400, 96, maximized: true, captionRow: false, buttons: true);
        using (var restore = Snapshot(overlay))
        {
            Check(restore.GetPixel(341, 11) == Ink, "restore back square missing");
            Check(restore.GetPixel(335, 13) == Ink && restore.GetPixel(339, 20) == Ink, "restore front square missing");
            Check(restore.GetPixel(339, 11) == Ink && restore.GetPixel(335, 11) == Surface, "restore squares misplaced");
        }

        // 7. The shape: over the workbench only the strip and the buttons; the caption row whole.
        Check(overlay.Region != null && !overlay.Region.IsVisible(new Point(100, 10)), "maximized overlay covers the page's title bar");
        overlay.Arrange(400, 96, maximized: false, captionRow: false, buttons: true);
        Check(overlay.Region!.IsVisible(new Point(100, 2)) && !overlay.Region.IsVisible(new Point(100, 10)) && overlay.Region.IsVisible(new Point(300, 16)),
            "overlay shape is not the top strip plus the buttons");
        overlay.Arrange(400, 96, maximized: false, captionRow: true, buttons: true);
        Check(overlay.Region!.IsVisible(new Point(100, 20)), "caption row does not cover the whole row");

        Console.WriteLine($"window frame tests passed: {assertions} assertions");
    }

    private static Bitmap Snapshot(WindowFrameOverlay overlay)
    {
        var bitmap = new Bitmap(overlay.Width, overlay.Height, PixelFormat.Format32bppArgb);
        overlay.DrawToBitmap(bitmap, new Rectangle(0, 0, overlay.Width, overlay.Height));
        return bitmap;
    }

    private static void RenderStates(string directory)
    {
        Directory.CreateDirectory(directory);
        var themes = new[] {
            ("light", Surface, Ink),
            ("dark", ColorTranslator.FromHtml("#252525"), ColorTranslator.FromHtml("#f1f1f1")),
        };
        foreach (var dpi in new[] { 96, 144, 192 })
            foreach (var (name, surface, ink) in themes)
            {
                var states = new (FrameButton Hover, FrameButton Pressed, bool Maximized)[] {
                    (FrameButton.None, FrameButton.None, false),
                    (FrameButton.Minimize, FrameButton.None, false),
                    (FrameButton.Maximize, FrameButton.None, false),
                    (FrameButton.Close, FrameButton.None, false),
                    (FrameButton.Close, FrameButton.Close, false),
                    (FrameButton.None, FrameButton.None, true),
                };
                var row = new FrameLayout(1, dpi, false).Row;
                var width = (int)Math.Round(200 * dpi / 96.0);
                using var sheet = new Bitmap(width, row * states.Length, PixelFormat.Format32bppArgb);
                using var graphics = Graphics.FromImage(sheet);
                for (var index = 0; index < states.Length; index++)
                {
                    using var overlay = new WindowFrameOverlay();
                    _ = overlay.Handle;
                    overlay.SetColors(surface, ink);
                    overlay.Arrange(width, dpi, states[index].Maximized, captionRow: true, buttons: true);
                    overlay.SetState(states[index].Hover, states[index].Pressed);
                    using var shot = Snapshot(overlay);
                    graphics.DrawImageUnscaled(shot, 0, row * index);
                }
                sheet.Save(Path.Combine(directory, $"frame-{name}-{dpi}.png"), ImageFormat.Png);
            }
    }
}
