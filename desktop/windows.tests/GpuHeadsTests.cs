#if WINDOWS
using Cage.Windows;
using Box = Cage.Windows.GpuHeads.Box;

// The part of a GPU output's window that shows: the screen's part in view
// without the page's layers over it, in window pixels.
internal static class GpuHeadsTests
{
    internal static void Run()
    {
        static void Check(bool condition, string message) { if (!condition) throw new Exception("GPU heads: " + message); }
        static long Area(IEnumerable<Box> boxes) => boxes.Sum(b => (long)b.W * b.H);

        // Keep a cloaked source wholly within the monitor without stretching.
        var available = new Size(1600, 900);
        Check(GpuHeads.FitSource(new Size(1280, 800), available) == new Size(1280, 800), "no upscale");
        Check(GpuHeads.FitSource(new Size(3200, 1200), available) == new Size(1600, 600), "fit width");
        Check(GpuHeads.FitSource(new Size(2000, 1800), available) == new Size(1000, 900), "fit height");
        Check(GpuHeads.FitSource(new Size(1, 1800), available) == new Size(1, 900), "one pixel");

        // The work area while it fits the source as well as the monitor does;
        // the monitor when it leaves the source larger.
        var work = new Rectangle(0, 0, 2560, 1528);
        var monitor = new Rectangle(0, 0, 2560, 1600);
        Check(GpuHeads.SourceArea(work, monitor, new Size(1562, 1096)) == work, "fits the work area");
        Check(GpuHeads.SourceArea(work, monitor, new Size(1562, 1570)) == monitor, "taller than the work area");
        Check(GpuHeads.SourceArea(work, monitor, new Size(3000, 1300)) == work, "too wide for either");
        Check(GpuHeads.SourceArea(work, monitor, new Size(2400, 1800)) == monitor, "too tall for either");
        var topBar = new Rectangle(0, 48, 2560, 1552);
        Check(GpuHeads.SourceArea(topBar, monitor, new Size(1562, 1096)) == topBar, "taskbar at the top, source fits");

        // Windows' text size over the screen's scale and zoom: what the page's
        // devicePixelRatio adds; 1 when it adds nothing or does not fit.
        Check(GpuHeads.TextScale(1.5, 1.5) == 1, "no text size");
        Check(Math.Abs(GpuHeads.TextScale(1.875, 1.5) - 1.25) < 1e-9, "text at 125%");
        Check(GpuHeads.TextScale(1.505, 1.5) == 1, "rounding of the page's scale");
        Check(GpuHeads.TextScale(1.25, 1.5) == 1, "smaller than the control");
        Check(GpuHeads.TextScale(4, 1) == 1, "beyond 225%");
        Check(GpuHeads.TextScale(double.NaN, 1.5) == 1 && GpuHeads.TextScale(1.5, 0) == 1, "no numbers");

        // A stall is reported after StallNotice of hung checks in a row, and
        // a check that answers starts the count again.
        long since = 0;
        var notice = (long)GpuHeads.StallNotice.TotalMilliseconds;
        Check(!GpuHeads.Stalled(true, 10_000, ref since) && since == 10_000, "first hung check");
        Check(!GpuHeads.Stalled(true, 10_000 + notice - 1, ref since), "hung just under the notice");
        Check(GpuHeads.Stalled(true, 10_000 + notice, ref since), "hung for the notice");
        Check(!GpuHeads.Stalled(false, 20_000, ref since) && since == 0, "answers again");
        Check(!GpuHeads.Stalled(true, 22_000, ref since) && !GpuHeads.Stalled(true, 22_000 + notice - 2_000, ref since), "count restarts");

        // A hole in the middle leaves four parts around it.
        var around = GpuHeads.Subtract(new Box(0, 0, 100, 100), new Box(40, 40, 20, 20)).ToList();
        Check(around.Count == 4 && Area(around) == 100 * 100 - 20 * 20, "middle hole " + string.Join(" ", around));
        // A hole outside leaves the part; one over all of it leaves nothing.
        Check(GpuHeads.Subtract(new Box(0, 0, 10, 10), new Box(10, 0, 5, 5)).SequenceEqual([new Box(0, 0, 10, 10)]), "hole outside");
        Check(!GpuHeads.Subtract(new Box(0, 0, 10, 10), new Box(-5, -5, 30, 30)).Any(), "hole over all");
        // A menu over the top-left corner.
        var corner = GpuHeads.Subtract(new Box(0, 0, 100, 100), new Box(-10, -10, 40, 30)).ToList();
        Check(Area(corner) == 100 * 100 - 30 * 20 && corner.All(b => b.X >= 0 && b.Y >= 0 && b.X + b.W <= 100 && b.Y + b.H <= 100), "corner hole");

        // At 150 %: the canvas at (100, 50) CSS pixels, its lower half out of
        // view, a menu over its left side.
        var report = new GpuHeads.Report(new GpuHeads.Area(100, 50, 400, 300), new GpuHeads.Area(100, 50, 400, 150), [new GpuHeads.Area(80, 60, 60, 300)]);
        var rect = new Box(150, 75, 600, 450);
        var parts = GpuHeads.Region(report, 1.5, rect);
        Check(Area(parts) == 600 * 225 - 60 * 210, "scaled region area " + Area(parts) + " " + string.Join(" ", parts));
        // In window pixels the menu covers x 0-60, y 15-225 (to the view's edge).
        Check(parts.All(b => b.X >= 0 && b.Y >= 0 && b.X + b.W <= 600 && b.Y + b.H <= 225), "scaled region bounds " + string.Join(" ", parts));
        Check(!parts.Any(b => b.X < 60 && b.Y + b.H > 15), "scaled region under the menu " + string.Join(" ", parts));
        // Nothing over it: the whole window.
        Check(GpuHeads.Region(new GpuHeads.Report(new GpuHeads.Area(0, 0, 10, 10), new GpuHeads.Area(0, 0, 10, 10), []), 2, new Box(0, 0, 20, 20)).SequenceEqual([new Box(0, 0, 20, 20)]), "whole window");
        // A dialog over all of it: nothing shows.
        Check(GpuHeads.Region(new GpuHeads.Report(new GpuHeads.Area(0, 0, 10, 10), new GpuHeads.Area(0, 0, 10, 10), [new GpuHeads.Area(0, 0, 10, 10)]), 1, new Box(0, 0, 10, 10)).Count == 0, "covered window");

        // A canvas of 1540 x 1052 pixels at 150 % starts at a fraction of a
        // CSS pixel: its window is 1540 x 1052 too, not a pixel more.
        var canvas = GpuHeads.Scale(new GpuHeads.Area(263.16668701171875, 80, 1026.666748046875, 701.3333740234375), 1.5);
        Check(canvas == new Box(395, 120, 1540, 1052), "canvas at a fraction " + canvas);
        Check(GpuHeads.Scale(new GpuHeads.Area(10, 20, 30, 40), 1) == new Box(10, 20, 30, 40), "whole pixels");
        Check(GpuHeads.Scale(new GpuHeads.Area(0.5, 0.5, 1, 1), 1) == new Box(1, 1, 1, 1), "halves round away from zero");
    }
}
#endif
