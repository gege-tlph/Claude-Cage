using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.Json;

namespace Cage.Windows;

// The guest's GPU outputs as QEMU shows them: one SDL window per output,
// titled cage-head-N. A remote screen whose display is on output N (desktop
// name gpu-head-N) reports where its canvas is in the page, the part in view
// and the page's layers over it (gpu-head.mjs). Zink stays cloaked on the
// monitor and other sources stay off screen; the Desktop Window Manager draws it into this
// window there, around those layers, as thumbnails: they take no input, so
// the page under them keeps it.
internal sealed class GpuHeads
{
    private readonly Form owner;
    // The page's control, replaced when the page is made again.
    private readonly Func<Control> web;
    // Whether the page shows: the window is not hidden and no status page
    // of this window's covers it. Thumbnails, which the Desktop Window
    // Manager draws over every control, wait for it.
    private readonly Func<bool> pageShown;
    private readonly Dictionary<int, Head> heads = [];
    // The page is to report its heads again: this side dropped what it had
    // (HideAll), or a window that was missing or not answering is now taken.
    // The page sends only reports that differ from its last.
    internal event Action? ReportAgain;

    private sealed class Head
    {
        public IntPtr Window;
        public Report? Last;
        public Size Size;
        // Whether the window was last told to show. Hiding and showing are
        // both posted with ShowWindowAsync, which QEMU's thread takes in
        // order within its display loop; until then IsWindowVisible tells
        // the state before. (A posted SetWindowPos that shows an owned window
        // still visible when it is posted is lost after a posted hide.)
        public bool Shown;
        // A hide is posted Linger after it was asked for, unless the window
        // is shown again before (HideAt, 0 for none); Hiding: one posted to a
        // shown window that QEMU has not taken yet. A show waits for it.
        public long HideAt;
        public bool Hiding;
        public Point Parked;
        // A cloaked source's size as shown, before FitSource.
        public Size Requested;
        // The size shown while it changes: the window follows once it has
        // stayed the same for Steady.
        public Size Wanted;
        public long WantedSince;
        // The window's size as the thumbnails were last placed for it, and
        // when it was last given a size: until QEMU has followed, the
        // thumbnails are placed again as its size changes (Settle).
        public Size Source;
        public long Resized;
        // The page showed a still last (Held), so the canvas holds the
        // picture: thumbnails come back once the window has drawn at the size
        // shown, Fit being when its client area first had that size.
        public bool Held;
        public long Fit;
        // When placing the thumbnails again after the Desktop Window Manager
        // refused one (0 for none).
        public long Retry;
        // The page's device pixels per CSS pixel over the control's density
        // and zoom: Windows' text size, which WebView2 adds to the page's
        // scale. 1 without it.
        public double TextScale = 1;
        public readonly List<IntPtr> Thumbnails = [];
    }

    // In this window's pixels.
    internal readonly record struct Box(int X, int Y, int W, int H);
    // In the page's CSS pixels, fractions kept.
    internal readonly record struct Area(double X, double Y, double W, double H);
    // Still: the page shows the head's picture in the canvas itself while
    // the canvas moves; no thumbnail is drawn.
    internal sealed record Report(Area Rect, Area Clip, Area[] Holes, bool Still = false);

    // A window of another process answers a move only when its thread reads
    // its messages (QEMU's display loop, every 30 ms or so), so moves are
    // posted, not waited for; and a size that keeps changing (a pane being
    // dragged) is given to the window once it has held for this long, the
    // thumbnails scaling the picture meanwhile.
    private static readonly TimeSpan Steady = TimeSpan.FromMilliseconds(150);
    private static readonly TimeSpan Follow = TimeSpan.FromSeconds(1);
    // A window given a new size shows nothing until QEMU draws it again,
    // within two of its display loops.
    private static readonly TimeSpan Present = TimeSpan.FromMilliseconds(70);
    // The page hides a head and shows it again at once when its screen
    // connects again (the window restored from the taskbar): the window keeps
    // showing meanwhile, off the screens, with no thumbnail.
    private static readonly TimeSpan Linger = TimeSpan.FromMilliseconds(250);
    private static readonly TimeSpan RetryAfter = TimeSpan.FromSeconds(1);
    // How long a window is given to answer before this thread changes its
    // style and owner, which waits for its thread (Adopt).
    private const uint AnswerWithin = 150;
    private readonly System.Windows.Forms.Timer settle = new() { Interval = 30 };
    // The page's zoom at the last placement.
    private double zoom = 1;

    private readonly System.Windows.Forms.Timer monitor = new() { Interval = 2000 };
    // True once a source has not answered for StallNotice in a row, false
    // when every source answers again.
    internal event Action<bool>? StallChanged;
    private bool stalled;
    private long hungSince;
    // IsHungAppWindow names a window that has read no message for 5 s; a
    // stall is reported once that has held this long too, so a pause under
    // about 10 s goes unreported.
    internal static readonly TimeSpan StallNotice = TimeSpan.FromSeconds(5);

    [DllImport("user32.dll")] private static extern bool IsHungAppWindow(IntPtr window);
    [DllImport("user32.dll")] private static extern bool GetWindowRect(IntPtr window, out RECT rect);

    // Whether a stall is reported at now (milliseconds), given whether a
    // source is hung at this check; since is when it was first seen hung,
    // 0 while all answer.
    internal static bool Stalled(bool hung, long now, ref long since)
    {
        if (!hung) { since = 0; return false; }
        if (since == 0) since = now;
        return now - since >= (long)StallNotice.TotalMilliseconds;
    }

    // A static page is valid. Check the SDL message pump independently of frames.
    private void CheckSources()
    {
        var hung = false;
        if (owner.Visible && owner.WindowState != FormWindowState.Minimized)
        {
            var screen = Screen.FromHandle(owner.Handle);
            var taken = false;
            foreach (var (index, head) in heads)
            {
                if (head.Last == null) continue;
                if (!IsWindow(head.Window))
                {
                    // Missing when the page reported, or not answering then.
                    var window = Find(index);
                    if (window == IntPtr.Zero || !Answers(window)) continue;
                    head.Window = window;
                    head.Size = Size.Empty;
                    head.HideAt = 0;
                    head.Hiding = false;
                    Adopt(window);
                    taken = true;
                    continue;
                }
                if (!head.Shown) continue;
                if (IsHungAppWindow(head.Window)) { hung = true; continue; }
                // A restart of the Desktop Window Manager ends the
                // thumbnails it had registered.
                if (head.Thumbnails.Count > 0 && DwmQueryThumbnailSourceSize(head.Thumbnails[0], out _) != 0)
                {
                    Drop(head);
                    Place(head, zoom);
                }
                if (GetPropW(head.Window, "Cage.ZinkCloaked") == IntPtr.Zero) continue;
                var area = SourceArea(screen, head.Requested);
                if (area.Width <= 0 || area.Height <= 0) continue;
                if (GetWindowRect(head.Window, out var r) &&
                    (!area.Contains(Rectangle.FromLTRB(r.Left, r.Top, r.Right, r.Bottom)) ||
                     head.Parked != area.Location))
                {
                    head.Size = Size.Empty;
                    Place(head, zoom);
                }
            }
            if (taken) ReportAgain?.Invoke();
        }
        var report = Stalled(hung, Environment.TickCount64, ref hungSince);
        if (report == stalled) return;
        stalled = report;
        StallChanged?.Invoke(report);
    }

    internal GpuHeads(Form owner, Func<Control> web, Func<bool> pageShown)
    {
        this.owner = owner;
        this.web = web;
        this.pageShown = pageShown;
        monitor.Tick += (_, _) => CheckSources();
        monitor.Start();
        settle.Tick += (_, _) => Settle();
    }

    // A page report: { head, hide } or { head, rect, clip, holes } in CSS
    // pixels of the page's viewport. False when the head has no window.
    internal bool Handle(JsonElement request, double zoom)
    {
        var index = request.GetProperty("head").GetInt32();
        if (index is < 0 or > 15) throw new InvalidDataException("GPU 输出编号无效");
        if (!heads.TryGetValue(index, out var head)) heads[index] = head = new Head();
        if (request.TryGetProperty("hide", out var hide) && hide.ValueKind == JsonValueKind.True)
        {
            head.Last = null;
            Hide(head);
            return true;
        }
        head.Last = new Report(ReadArea(request, "rect"), ReadArea(request, "clip"),
            request.GetProperty("holes").EnumerateArray().Select(ReadArea).ToArray(),
            request.TryGetProperty("still", out var still) && still.ValueKind == JsonValueKind.True);
        if (request.TryGetProperty("dpr", out var dpr) && dpr.ValueKind == JsonValueKind.Number)
            head.TextScale = TextScale(dpr.GetDouble(), web().DeviceDpi / 96.0 * zoom);
        if (!IsWindow(head.Window))
        {
            Drop(head);
            head.Window = Find(index);
            head.Size = Size.Empty;
            head.HideAt = 0;
            head.Hiding = false;
            if (head.Window == IntPtr.Zero) return false;
            // A window whose thread does not answer would hold this one
            // until it does: it is taken once it answers (CheckSources).
            if (!Answers(head.Window)) { head.Window = IntPtr.Zero; return false; }
            Adopt(head.Window);
        }
        Place(head, zoom);
        return true;
    }

    // The page's scale over the control's (TextScale): near 1 is 1, and a
    // value outside what Windows' text size gives (100% to 225%) is not
    // taken.
    internal static double TextScale(double pageScale, double controlScale)
    {
        if (!double.IsFinite(pageScale) || !double.IsFinite(controlScale) || pageScale <= 0 || controlScale <= 0) return 1;
        var ratio = pageScale / controlScale;
        return Math.Abs(ratio - 1) < 0.01 || ratio < 0.99 || ratio > 2.3 ? 1 : ratio;
    }

    // The owner moved, changed size or density, the page its zoom, or the
    // screens changed.
    internal void Reapply(double zoom)
    {
        foreach (var head in heads.Values)
            if (head.Last != null && IsWindow(head.Window)) Place(head, zoom);
    }

    // The page went away, the window is hidden or a status page covers the
    // page: the page reports again (ReportAgain), and what it reports while
    // it does not show waits for it (Place).
    internal void HideAll()
    {
        foreach (var head in heads.Values)
        {
            head.Last = null;
            Hide(head);
        }
        ReportAgain?.Invoke();
    }

    // Before this window is destroyed: the windows belong to QEMU.
    internal void Release()
    {
        settle.Stop();
        foreach (var head in heads.Values)
        {
            Drop(head);
            if (!IsWindow(head.Window)) continue;
            ShowWindowAsync(head.Window, SW_HIDE);
            if (Answers(head.Window)) SetWindowLongPtr(head.Window, GWLP_HWNDPARENT, IntPtr.Zero);
        }
        heads.Clear();
        monitor.Dispose();
        settle.Dispose();
    }

    // The thumbnails go at once; the window hides after Linger (Settle).
    private void Hide(Head head)
    {
        Drop(head);
        head.Wanted = Size.Empty;
        head.Held = false;
        head.Retry = 0;
        head.Shown = false;
        if (!IsWindow(head.Window) || head.HideAt != 0) return;
        head.HideAt = Environment.TickCount64 + (long)Linger.TotalMilliseconds;
        settle.Start();
    }

    // The size of the head's picture, for a still (gpu-head.mjs
    // takeGpuStill): its window's client area, or null when it shows nothing.
    internal Size? StillSize(int index)
    {
        if (index is < 0 or > 15) throw new InvalidDataException("GPU 输出编号无效");
        if (!heads.TryGetValue(index, out var head) || head.Last == null || !IsWindow(head.Window) || !IsWindowVisible(head.Window)) return null;
        if (!GetClientRect(head.Window, out var client)) return null;
        int width = client.Right - client.Left, height = client.Bottom - client.Top;
        return width is > 0 and <= 16384 && height is > 0 and <= 16384 ? new Size(width, height) : null;
    }

    // The head's picture as it is now, at size, into target as RGBA rows,
    // off this thread. False when the window went away or gave no picture.
    internal Task<bool> Still(int index, Size size, IntPtr target)
    {
        if (!heads.TryGetValue(index, out var head) || !IsWindow(head.Window)) return Task.FromResult(false);
        var window = head.Window;
        return Task.Run(() => Capture(window, size.Width, size.Height, target));
    }

    // The window's client area, drawn by the Desktop Window Manager as shown
    // (PW_RENDERFULLCONTENT: a Direct3D or OpenGL picture too), into target
    // as RGBA rows.
    private static bool Capture(IntPtr window, int width, int height, IntPtr target)
    {
        var info = new BITMAPINFOHEADER { Size = Marshal.SizeOf<BITMAPINFOHEADER>(), Width = width, Height = -height, Planes = 1, BitCount = 32 };
        var dc = CreateCompatibleDC(IntPtr.Zero);
        if (dc == IntPtr.Zero) return false;
        var bitmap = CreateDIBSection(dc, ref info, 0, out var bits, IntPtr.Zero, 0);
        if (bitmap == IntPtr.Zero) { DeleteDC(dc); return false; }
        var before = SelectObject(dc, bitmap);
        try
        {
            if (!PrintWindow(window, dc, PW_CLIENTONLY | PW_RENDERFULLCONTENT)) return false;
            GdiFlush();
            var row = new int[width];
            for (var y = 0; y < height; y++)
            {
                Marshal.Copy(bits + y * width * 4, row, 0, width);
                // BGRA to RGBA, opaque.
                for (var x = 0; x < row.Length; x++)
                {
                    var p = row[x];
                    row[x] = (int)(0xFF000000u | ((uint)p & 0xFF00u) | (((uint)p & 0xFFu) << 16) | (((uint)p >> 16) & 0xFFu));
                }
                Marshal.Copy(row, 0, target + y * width * 4, width);
            }
            return true;
        }
        finally
        {
            SelectObject(dc, before);
            DeleteObject(bitmap);
            DeleteDC(dc);
        }
    }

    // Hides that lingered go to the windows, and a show waiting for one
    // follows once QEMU took it; sizes that have held for Steady go to the
    // windows; a window that took its new size has its thumbnails placed
    // again.
    private void Settle()
    {
        var waiting = false;
        var now = Environment.TickCount64;
        foreach (var head in heads.Values)
        {
            if (!IsWindow(head.Window)) { head.Wanted = Size.Empty; head.HideAt = 0; head.Hiding = false; continue; }
            if (head.HideAt != 0)
            {
                if (now < head.HideAt) { waiting = true; continue; }
                head.HideAt = 0;
                head.Hiding = IsWindowVisible(head.Window);
                ShowWindowAsync(head.Window, SW_HIDE);
            }
            if (head.Hiding)
            {
                if (IsWindowVisible(head.Window)) { waiting = true; continue; }
                head.Hiding = false;
                if (head.Last != null) { Place(head, zoom); waiting = true; continue; }
            }
            if (head.Last == null) { head.Wanted = Size.Empty; continue; }
            if (head.Retry != 0)
            {
                waiting = true;
                if (now < head.Retry) continue;
                head.Retry = 0;
                Place(head, zoom);
                continue;
            }
            if (!head.Wanted.IsEmpty)
            {
                if (now - head.WantedSince < (long)Steady.TotalMilliseconds) waiting = true;
                else Resize(head, head.Wanted);
            }
            if (head.Held && !head.Last.Still)
            {
                if (Drawn(head)) Place(head, zoom);
                else waiting = true;
                continue;
            }
            if (now - head.Resized >= (long)Follow.TotalMilliseconds || head.Last.Still || head.Thumbnails.Count == 0) continue;
            if (DwmQueryThumbnailSourceSize(head.Thumbnails[0], out var source) == 0 && new Size(source.Width, source.Height) != head.Source)
                Place(head, zoom);
            if (head.Source != head.Size) waiting = true;
        }
        if (!waiting) settle.Stop();
    }

    private void Resize(Head head, Size size)
    {
        SetWindowPos(head.Window, IntPtr.Zero, head.Parked.X, head.Parked.Y, size.Width, size.Height,
            SWP_NOACTIVATE | SWP_NOZORDER | SWP_NOOWNERZORDER | SWP_ASYNCWINDOWPOS);
        head.Size = size;
        head.Wanted = Size.Empty;
        head.Resized = Environment.TickCount64;
        head.Fit = 0;
        settle.Start();
    }

    // Whether the window has drawn at the size shown: no size waiting, and
    // its client area at that size for Present, or its last size given a
    // while ago.
    private static bool Drawn(Head head)
    {
        var now = Environment.TickCount64;
        if (!IsWindowVisible(head.Window)) { head.Fit = 0; return false; }
        if (!head.Wanted.IsEmpty) return false;
        if (now - head.Resized >= (long)Follow.TotalMilliseconds) return true;
        if (!GetClientRect(head.Window, out var client) || new Size(client.Right - client.Left, client.Bottom - client.Top) != head.Size)
        {
            head.Fit = 0;
            return false;
        }
        if (head.Fit == 0) head.Fit = now;
        return now - head.Fit >= (long)Present.TotalMilliseconds;
    }

    private static void Drop(Head head)
    {
        foreach (var thumbnail in head.Thumbnails) DwmUnregisterThumbnail(thumbnail);
        head.Thumbnails.Clear();
    }

    private static Area ReadArea(JsonElement value) =>
        new(Number(value, "x"), Number(value, "y"), Number(value, "w"), Number(value, "h"));

    private static Area ReadArea(JsonElement request, string name) => ReadArea(request.GetProperty(name));

    private static double Number(JsonElement value, string name)
    {
        var number = value.GetProperty(name).GetDouble();
        if (!double.IsFinite(number) || Math.Abs(number) > 1e6) throw new InvalidDataException("GPU 输出位置无效");
        return number;
    }

    private void Place(Head head, double zoom)
    {
        this.zoom = zoom;
        if (!pageShown())
        {
            // Placed again when the page shows (MainWindow).
            Drop(head);
            return;
        }
        var report = head.Last!;
        var page = web();
        var scale = page.DeviceDpi / 96.0 * zoom * head.TextScale;
        var rect = Scale(report.Rect, scale);
        var parts = Region(report, scale, rect);
        if (rect.W <= 0 || rect.H <= 0 || parts.Count == 0)
        {
            Hide(head);
            return;
        }
        var parking = Parking();
        var size = new Size(rect.W, rect.H);
        if (GetPropW(head.Window, "Cage.ZinkCloaked") != IntPtr.Zero)
        {
            // Only the source process can cloak its window. Never show it
            // on the desktop if the application cloak has been lost.
            if (DwmGetWindowAttribute(head.Window, DWMWA_CLOAKED, out var flags, sizeof(int)) != 0 ||
                (flags & DWM_CLOAKED_APP) == 0)
            {
                Hide(head);
                return;
            }
            // On Vulkan only the part intersecting a monitor stays live.
            // A fixed origin keeps pane drags on the normal resize timer.
            head.Requested = size;
            var area = SourceArea(Screen.FromHandle(owner.Handle), size);
            if (area.Width <= 0 || area.Height <= 0) return;
            if (!area.Contains(new Rectangle(head.Parked, head.Size))) head.Size = Size.Empty;
            parking = area.Location;
            size = FitSource(size, area.Size);
        }
        // A hide not posted yet is dropped; one posted that QEMU has not
        // taken yet is waited for (Settle).
        head.HideAt = 0;
        if (head.Hiding)
        {
            Drop(head);
            head.Held = true;
            settle.Start();
            return;
        }
        if (head.Parked != parking || head.Size.IsEmpty || !head.Shown || !IsWindowVisible(head.Window))
        {
            head.Parked = parking;
            Resize(head, size);
            if (!head.Shown || !IsWindowVisible(head.Window))
            {
                ShowWindowAsync(head.Window, SW_SHOWNOACTIVATE);
                head.Shown = true;
            }
        }
        else if (head.Size != size)
        {
            if (head.Wanted != size) { head.Wanted = size; head.WantedSince = Environment.TickCount64; }
            settle.Start();
        }
        else head.Wanted = Size.Empty;
        // The thumbnail of a window not shown is the Desktop Window
        // Manager's stand-in, its icon on white: the thumbnails wait until
        // QEMU has shown the window and it has drawn (Settle).
        if (!IsWindowVisible(head.Window)) head.Held = true;
        // The page shows the picture itself while the canvas moves.
        if (report.Still)
        {
            Drop(head);
            head.Held = true;
            return;
        }
        if (head.Held && !Drawn(head))
        {
            Drop(head);
            settle.Start();
            return;
        }
        head.Held = false;
        while (head.Thumbnails.Count > parts.Count)
        {
            DwmUnregisterThumbnail(head.Thumbnails[^1]);
            head.Thumbnails.RemoveAt(head.Thumbnails.Count - 1);
        }
        while (head.Thumbnails.Count < parts.Count)
        {
            if (DwmRegisterThumbnail(owner.Handle, head.Window, out var thumbnail) != 0)
            {
                Drop(head);
                head.Retry = Environment.TickCount64 + (long)RetryAfter.TotalMilliseconds;
                settle.Start();
                return;
            }
            head.Thumbnails.Add(thumbnail);
        }
        // Thumbnails are placed in the owner's client area. Their source is
        // in the window's own pixels, which until QEMU has followed a resize
        // differ from those shown.
        var origin = owner.PointToClient(page.PointToScreen(Point.Empty));
        double sx = 1, sy = 1;
        head.Source = Size.Empty;
        if (head.Thumbnails.Count > 0 && DwmQueryThumbnailSourceSize(head.Thumbnails[0], out var source) == 0 && source.Width > 0 && source.Height > 0)
        {
            sx = (double)source.Width / rect.W;
            sy = (double)source.Height / rect.H;
            head.Source = new Size(source.Width, source.Height);
        }
        for (var i = 0; i < head.Thumbnails.Count; i++)
        {
            var part = parts[i];
            var left = origin.X + rect.X + part.X;
            var top = origin.Y + rect.Y + part.Y;
            var properties = new ThumbnailProperties
            {
                Flags = DWM_TNP_RECTDESTINATION | DWM_TNP_RECTSOURCE | DWM_TNP_OPACITY | DWM_TNP_VISIBLE | DWM_TNP_SOURCECLIENTAREAONLY,
                Destination = new RECT { Left = left, Top = top, Right = left + part.W, Bottom = top + part.H },
                Source = new RECT { Left = (int)Math.Round(part.X * sx), Top = (int)Math.Round(part.Y * sy), Right = (int)Math.Round((part.X + part.W) * sx), Bottom = (int)Math.Round((part.Y + part.H) * sy) },
                Opacity = 255,
                Visible = true,
                SourceClientAreaOnly = true,
            };
            if (DwmUpdateThumbnailProperties(head.Thumbnails[i], ref properties) != 0)
            {
                Drop(head);
                head.Retry = Environment.TickCount64 + (long)RetryAfter.TotalMilliseconds;
                settle.Start();
                return;
            }
        }
    }

    private static Rectangle SourceArea(Screen screen, Size requested) =>
        SourceArea(screen.WorkingArea, screen.Bounds, requested);

    // Where a cloaked source is parked and what it is fitted to: the
    // monitor's work area, or the whole monitor (taskbar included) when that
    // leaves the source larger, so a canvas taller or wider than the work
    // area is scaled down less.
    internal static Rectangle SourceArea(Rectangle work, Rectangle bounds, Size requested) =>
        FitSource(requested, bounds.Size) == FitSource(requested, work.Size) ? work : bounds;

    internal static Size FitSource(Size requested, Size available)
    {
        if (requested.Width <= available.Width && requested.Height <= available.Height) return requested;
        var ratio = Math.Min((double)available.Width / requested.Width, (double)available.Height / requested.Height);
        return new Size(Math.Max(1, (int)Math.Floor(requested.Width * ratio)),
                        Math.Max(1, (int)Math.Floor(requested.Height * ratio)));
    }

    private const int DWMWA_CLOAKED = 14, DWM_CLOAKED_APP = 1;
    [DllImport("user32.dll", ExactSpelling = true, CharSet = CharSet.Unicode)]
    private static extern IntPtr GetPropW(IntPtr window, string name);
    [DllImport("dwmapi.dll")]
    private static extern int DwmGetWindowAttribute(IntPtr window, int attribute, out int value, int size);

    // Beyond the screens' right edge, where the window shows on none.
    private static Point Parking()
    {
        var screens = SystemInformation.VirtualScreen;
        return new Point(screens.Right + 64, screens.Top);
    }

    // Each edge to its nearest pixel, so a canvas of N pixels at a fraction
    // of a CSS pixel is N wide here too.
    internal static Box Scale(Area a, double scale)
    {
        int x = Pixel(a.X * scale), y = Pixel(a.Y * scale);
        return new(x, y, Pixel((a.X + a.W) * scale) - x, Pixel((a.Y + a.H) * scale) - y);
    }

    private static int Pixel(double value) => (int)Math.Round(value, MidpointRounding.AwayFromZero);

    // The parts of the head to show, in its window's pixels: the part in
    // view without the layers over it.
    internal static List<Box> Region(Report report, double scale, Box rect)
    {
        var shown = new List<Box> { Offset(Scale(report.Clip, scale), rect) };
        foreach (var hole in report.Holes)
        {
            var cut = Offset(Scale(hole, scale), rect);
            shown = shown.SelectMany(part => Subtract(part, cut)).ToList();
        }
        return shown.Where(b => b.W > 0 && b.H > 0).ToList();
    }

    private static Box Offset(Box b, Box rect) => new(b.X - rect.X, b.Y - rect.Y, b.W, b.H);

    // a without b, as up to four rectangles.
    internal static IEnumerable<Box> Subtract(Box a, Box b)
    {
        int left = Math.Max(a.X, b.X), top = Math.Max(a.Y, b.Y);
        int right = Math.Min(a.X + a.W, b.X + b.W), bottom = Math.Min(a.Y + a.H, b.Y + b.H);
        if (right <= left || bottom <= top) { yield return a; yield break; }
        if (top > a.Y) yield return new(a.X, a.Y, a.W, top - a.Y);
        if (bottom < a.Y + a.H) yield return new(a.X, bottom, a.W, a.Y + a.H - bottom);
        if (left > a.X) yield return new(a.X, top, left - a.X, bottom - top);
        if (right < a.X + a.W) yield return new(right, top, a.X + a.W - right, bottom - top);
    }

    // Whether the window's thread reads its messages: a style or owner
    // change waits for it to take the messages the change sends.
    private static bool Answers(IntPtr window) =>
        SendMessageTimeoutW(window, WM_NULL, IntPtr.Zero, IntPtr.Zero, SMTO_ABORTIFHUNG, AnswerWithin, out _) != IntPtr.Zero;

    // Out of the taskbar and task switching, never activated, owned by this
    // window.
    private void Adopt(IntPtr window)
    {
        var style = (long)GetWindowLongPtr(window, GWL_EXSTYLE);
        style = (style & ~WS_EX_APPWINDOW) | WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW;
        SetWindowLongPtr(window, GWL_EXSTYLE, (IntPtr)style);
        SetWindowLongPtr(window, GWLP_HWNDPARENT, owner.Handle);
        SetWindowPos(window, IntPtr.Zero, 0, 0, 0, 0, SWP_NOACTIVATE | SWP_NOMOVE | SWP_NOSIZE | SWP_NOZORDER | SWP_FRAMECHANGED | SWP_ASYNCWINDOWPOS);
    }

    // QEMU's window for the head: SDL's class and title, in a QEMU process.
    // Two matches within the same installation are still ambiguous.
    private static IntPtr Find(int index)
    {
        var title = "cage-head-" + index;
        var found = new List<IntPtr>();
        // Separate installations use the same head titles. Never adopt a
        // source owned by a different bundled QEMU.
        var bundled = Path.Combine(AppContext.BaseDirectory, "resources", "runtime", "qemu", "qemu-system-x86_64.exe");
        EnumWindows((window, _) => {
            var text = new StringBuilder(32);
            GetWindowText(window, text, text.Capacity);
            if (text.ToString() != title) return true;
            var name = new StringBuilder(32);
            GetClassName(window, name, name.Capacity);
            if (name.ToString() != "SDL_app") return true;
            GetWindowThreadProcessId(window, out var pid);
            try
            {
                using var process = Process.GetProcessById((int)pid);
                if (process.MainModule?.FileName is string image && Backend.SameFile(image, bundled))
                    found.Add(window);
            }
            catch (ArgumentException) { }
            catch (InvalidOperationException) { }
            catch (System.ComponentModel.Win32Exception) { }
            catch (IOException) { }
            return true;
        }, IntPtr.Zero);
        return found.Count == 1 ? found[0] : IntPtr.Zero;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct RECT { public int Left, Top, Right, Bottom; }

    [StructLayout(LayoutKind.Sequential)]
    private struct SIZE { public int Width, Height; }

    [StructLayout(LayoutKind.Sequential)]
    private struct ThumbnailProperties
    {
        public uint Flags;
        public RECT Destination;
        public RECT Source;
        public byte Opacity;
        [MarshalAs(UnmanagedType.Bool)] public bool Visible;
        [MarshalAs(UnmanagedType.Bool)] public bool SourceClientAreaOnly;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct BITMAPINFOHEADER
    {
        public int Size, Width, Height;
        public short Planes, BitCount;
        public int Compression, SizeImage, XPelsPerMeter, YPelsPerMeter, ClrUsed, ClrImportant;
    }

    private const int GWL_EXSTYLE = -20, GWLP_HWNDPARENT = -8, SW_HIDE = 0, SW_SHOWNOACTIVATE = 4;
    private const uint WM_NULL = 0, SMTO_ABORTIFHUNG = 0x2;
    private const long WS_EX_NOACTIVATE = 0x08000000, WS_EX_TOOLWINDOW = 0x80, WS_EX_APPWINDOW = 0x40000;
    private const uint SWP_NOSIZE = 0x1, SWP_NOMOVE = 0x2, SWP_NOZORDER = 0x4, SWP_NOACTIVATE = 0x10, SWP_FRAMECHANGED = 0x20, SWP_NOOWNERZORDER = 0x200, SWP_ASYNCWINDOWPOS = 0x4000;
    private const uint PW_CLIENTONLY = 0x1, PW_RENDERFULLCONTENT = 0x2;
    private const uint DWM_TNP_RECTDESTINATION = 0x1, DWM_TNP_RECTSOURCE = 0x2, DWM_TNP_OPACITY = 0x4, DWM_TNP_VISIBLE = 0x8, DWM_TNP_SOURCECLIENTAREAONLY = 0x10;

    private delegate bool EnumWindowsProc(IntPtr window, IntPtr parameter);
    [DllImport("user32.dll")] private static extern bool EnumWindows(EnumWindowsProc callback, IntPtr parameter);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern int GetWindowText(IntPtr window, StringBuilder text, int count);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern int GetClassName(IntPtr window, StringBuilder name, int count);
    [DllImport("user32.dll")] private static extern uint GetWindowThreadProcessId(IntPtr window, out uint process);
    [DllImport("user32.dll")] private static extern bool IsWindow(IntPtr window);
    [DllImport("user32.dll", ExactSpelling = true)] private static extern IntPtr SendMessageTimeoutW(IntPtr window, uint message, IntPtr wParam, IntPtr lParam, uint flags, uint timeout, out IntPtr result);
    [DllImport("user32.dll")] private static extern bool IsWindowVisible(IntPtr window);
    [DllImport("user32.dll")] private static extern bool ShowWindowAsync(IntPtr window, int command);
    [DllImport("user32.dll")] private static extern bool GetClientRect(IntPtr window, out RECT rect);
    [DllImport("user32.dll")] private static extern bool PrintWindow(IntPtr window, IntPtr dc, uint flags);
    [DllImport("gdi32.dll")] private static extern IntPtr CreateCompatibleDC(IntPtr dc);
    [DllImport("gdi32.dll")] private static extern bool DeleteDC(IntPtr dc);
    [DllImport("gdi32.dll")] private static extern IntPtr CreateDIBSection(IntPtr dc, ref BITMAPINFOHEADER info, uint usage, out IntPtr bits, IntPtr section, uint offset);
    [DllImport("gdi32.dll")] private static extern IntPtr SelectObject(IntPtr dc, IntPtr item);
    [DllImport("gdi32.dll")] private static extern bool DeleteObject(IntPtr item);
    [DllImport("gdi32.dll")] private static extern bool GdiFlush();
    [DllImport("user32.dll")] private static extern IntPtr GetWindowLongPtr(IntPtr window, int index);
    [DllImport("user32.dll")] private static extern IntPtr SetWindowLongPtr(IntPtr window, int index, IntPtr value);
    [DllImport("user32.dll")] private static extern bool SetWindowPos(IntPtr window, IntPtr after, int x, int y, int width, int height, uint flags);
    [DllImport("dwmapi.dll")] private static extern int DwmRegisterThumbnail(IntPtr destination, IntPtr source, out IntPtr thumbnail);
    [DllImport("dwmapi.dll")] private static extern int DwmUnregisterThumbnail(IntPtr thumbnail);
    [DllImport("dwmapi.dll")] private static extern int DwmUpdateThumbnailProperties(IntPtr thumbnail, ref ThumbnailProperties properties);
    [DllImport("dwmapi.dll")] private static extern int DwmQueryThumbnailSourceSize(IntPtr thumbnail, out SIZE size);
}
