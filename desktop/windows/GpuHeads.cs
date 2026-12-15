using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.Json;

namespace Cage.Windows;

// The guest's GPU outputs as QEMU shows them: one SDL window per output,
// titled cage-head-N. A remote screen whose display is on output N (desktop
// name gpu-head-N) reports where its canvas is in the page, the part in view
// and the page's layers over it (gpu-head.mjs). The window stays off the
// screens at the size shown; the Desktop Window Manager draws it into this
// window there, around those layers, as thumbnails: they take no input, so
// the page under them keeps it.
internal sealed class GpuHeads
{
    private readonly Form owner;
    // The page's control, replaced when the page is made again.
    private readonly Func<Control> web;
    private readonly Dictionary<int, Head> heads = [];

    private sealed class Head
    {
        public IntPtr Window;
        public Report? Last;
        public Size Size;
        public Point Parked;
        public readonly List<IntPtr> Thumbnails = [];
    }

    // In this window's pixels.
    internal readonly record struct Box(int X, int Y, int W, int H);
    // In the page's CSS pixels, fractions kept.
    internal readonly record struct Area(double X, double Y, double W, double H);
    internal sealed record Report(Area Rect, Area Clip, Area[] Holes);

    internal GpuHeads(Form owner, Func<Control> web)
    {
        this.owner = owner;
        this.web = web;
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
            request.GetProperty("holes").EnumerateArray().Select(ReadArea).ToArray());
        if (!IsWindow(head.Window))
        {
            Drop(head);
            head.Window = Find(index);
            head.Size = Size.Empty;
            if (head.Window == IntPtr.Zero) return false;
            Adopt(head.Window);
        }
        Place(head, zoom);
        return true;
    }

    // The owner moved, changed size or density, the page its zoom, or the
    // screens changed.
    internal void Reapply(double zoom)
    {
        foreach (var head in heads.Values)
            if (head.Last != null && IsWindow(head.Window)) Place(head, zoom);
    }

    // The page went away or the window is hidden: the page reports again.
    internal void HideAll()
    {
        foreach (var head in heads.Values)
        {
            head.Last = null;
            Hide(head);
        }
    }

    // Before this window is destroyed: the windows belong to QEMU.
    internal void Release()
    {
        foreach (var head in heads.Values)
        {
            Hide(head);
            if (IsWindow(head.Window)) SetWindowLongPtr(head.Window, GWLP_HWNDPARENT, IntPtr.Zero);
        }
        heads.Clear();
    }

    private static void Hide(Head head)
    {
        Drop(head);
        if (IsWindow(head.Window)) ShowWindow(head.Window, SW_HIDE);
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
        var report = head.Last!;
        var page = web();
        var scale = page.DeviceDpi / 96.0 * zoom;
        var rect = Scale(report.Rect, scale);
        var parts = Region(report, scale, rect);
        if (rect.W <= 0 || rect.H <= 0 || parts.Count == 0)
        {
            Hide(head);
            return;
        }
        // The window at the size shown, so that it is drawn pixel for pixel,
        // off the screens as they are now.
        var parking = Parking();
        if (head.Size != new Size(rect.W, rect.H) || head.Parked != parking || !IsWindowVisible(head.Window))
        {
            SetWindowPos(head.Window, IntPtr.Zero, parking.X, parking.Y, rect.W, rect.H,
                SWP_NOACTIVATE | SWP_NOZORDER | SWP_NOOWNERZORDER | SWP_SHOWWINDOW);
            head.Size = new Size(rect.W, rect.H);
            head.Parked = parking;
        }
        while (head.Thumbnails.Count > parts.Count)
        {
            DwmUnregisterThumbnail(head.Thumbnails[^1]);
            head.Thumbnails.RemoveAt(head.Thumbnails.Count - 1);
        }
        while (head.Thumbnails.Count < parts.Count)
        {
            if (DwmRegisterThumbnail(owner.Handle, head.Window, out var thumbnail) != 0) break;
            head.Thumbnails.Add(thumbnail);
        }
        // Thumbnails are placed in the owner's client area. Their source is
        // in the window's own pixels, which until QEMU has followed a resize
        // differ from those shown.
        var origin = owner.PointToClient(page.PointToScreen(Point.Empty));
        double sx = 1, sy = 1;
        if (head.Thumbnails.Count > 0 && DwmQueryThumbnailSourceSize(head.Thumbnails[0], out var source) == 0 && source.Width > 0 && source.Height > 0)
        {
            sx = (double)source.Width / rect.W;
            sy = (double)source.Height / rect.H;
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
            DwmUpdateThumbnailProperties(head.Thumbnails[i], ref properties);
        }
    }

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

    // Out of the taskbar and task switching, never activated, owned by this
    // window.
    private void Adopt(IntPtr window)
    {
        var style = (long)GetWindowLongPtr(window, GWL_EXSTYLE);
        style = (style & ~WS_EX_APPWINDOW) | WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW;
        SetWindowLongPtr(window, GWL_EXSTYLE, (IntPtr)style);
        SetWindowLongPtr(window, GWLP_HWNDPARENT, owner.Handle);
        SetWindowPos(window, IntPtr.Zero, 0, 0, 0, 0, SWP_NOACTIVATE | SWP_NOMOVE | SWP_NOSIZE | SWP_NOZORDER | SWP_FRAMECHANGED);
    }

    // QEMU's window for the head: SDL's class and title, in a QEMU process.
    // Two environments both with the head show neither.
    private static IntPtr Find(int index)
    {
        var title = "cage-head-" + index;
        var found = new List<IntPtr>();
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
                if (string.Equals(process.ProcessName, "qemu-system-x86_64", StringComparison.OrdinalIgnoreCase)) found.Add(window);
            }
            catch (ArgumentException) { }
            catch (InvalidOperationException) { }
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

    private const int GWL_EXSTYLE = -20, GWLP_HWNDPARENT = -8, SW_HIDE = 0;
    private const long WS_EX_NOACTIVATE = 0x08000000, WS_EX_TOOLWINDOW = 0x80, WS_EX_APPWINDOW = 0x40000;
    private const uint SWP_NOSIZE = 0x1, SWP_NOMOVE = 0x2, SWP_NOZORDER = 0x4, SWP_NOACTIVATE = 0x10, SWP_FRAMECHANGED = 0x20, SWP_SHOWWINDOW = 0x40, SWP_NOOWNERZORDER = 0x200;
    private const uint DWM_TNP_RECTDESTINATION = 0x1, DWM_TNP_RECTSOURCE = 0x2, DWM_TNP_OPACITY = 0x4, DWM_TNP_VISIBLE = 0x8, DWM_TNP_SOURCECLIENTAREAONLY = 0x10;

    private delegate bool EnumWindowsProc(IntPtr window, IntPtr parameter);
    [DllImport("user32.dll")] private static extern bool EnumWindows(EnumWindowsProc callback, IntPtr parameter);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern int GetWindowText(IntPtr window, StringBuilder text, int count);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern int GetClassName(IntPtr window, StringBuilder name, int count);
    [DllImport("user32.dll")] private static extern uint GetWindowThreadProcessId(IntPtr window, out uint process);
    [DllImport("user32.dll")] private static extern bool IsWindow(IntPtr window);
    [DllImport("user32.dll")] private static extern bool IsWindowVisible(IntPtr window);
    [DllImport("user32.dll")] private static extern bool ShowWindow(IntPtr window, int command);
    [DllImport("user32.dll")] private static extern IntPtr GetWindowLongPtr(IntPtr window, int index);
    [DllImport("user32.dll")] private static extern IntPtr SetWindowLongPtr(IntPtr window, int index, IntPtr value);
    [DllImport("user32.dll")] private static extern bool SetWindowPos(IntPtr window, IntPtr after, int x, int y, int width, int height, uint flags);
    [DllImport("dwmapi.dll")] private static extern int DwmRegisterThumbnail(IntPtr destination, IntPtr source, out IntPtr thumbnail);
    [DllImport("dwmapi.dll")] private static extern int DwmUnregisterThumbnail(IntPtr thumbnail);
    [DllImport("dwmapi.dll")] private static extern int DwmUpdateThumbnailProperties(IntPtr thumbnail, ref ThumbnailProperties properties);
    [DllImport("dwmapi.dll")] private static extern int DwmQueryThumbnailSourceSize(IntPtr thumbnail, out SIZE size);
}
