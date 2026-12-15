using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.Json;

namespace Cage.Windows;

// The guest's GPU outputs as QEMU shows them: one hidden SDL window per
// output, titled cage-head-N. A remote screen whose display is on output N
// (desktop name gpu-head-N) reports where its canvas is in the page, the
// part in view and the page's layers over it (gpu-head.mjs); the window
// goes there, owned by this window so it stays above it and nothing else,
// cut around those layers, and lets input through to the page under it.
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
    }

    internal readonly record struct Box(int X, int Y, int W, int H);
    internal sealed record Report(Box Rect, Box Clip, Box[] Holes);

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
            if (IsWindow(head.Window)) ShowWindow(head.Window, SW_HIDE);
            return true;
        }
        head.Last = new Report(ReadBox(request, "rect"), ReadBox(request, "clip"),
            request.GetProperty("holes").EnumerateArray().Select(ReadBox).ToArray());
        if (!IsWindow(head.Window))
        {
            head.Window = Find(index);
            if (head.Window == IntPtr.Zero) return false;
            Adopt(head.Window);
        }
        Place(head, zoom);
        return true;
    }

    // The owner moved, changed size or density, or the page its zoom.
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
            if (IsWindow(head.Window)) ShowWindow(head.Window, SW_HIDE);
        }
    }

    // Before this window is destroyed: a destroyed owner takes its owned
    // windows with it, and these belong to QEMU.
    internal void Release()
    {
        foreach (var head in heads.Values)
        {
            if (!IsWindow(head.Window)) continue;
            ShowWindow(head.Window, SW_HIDE);
            SetWindowLongPtr(head.Window, GWLP_HWNDPARENT, IntPtr.Zero);
        }
        heads.Clear();
    }

    private static Box ReadBox(JsonElement value) =>
        new(value.GetProperty("x").GetInt32(), value.GetProperty("y").GetInt32(), value.GetProperty("w").GetInt32(), value.GetProperty("h").GetInt32());

    private static Box ReadBox(JsonElement request, string name) => ReadBox(request.GetProperty(name));

    private void Place(Head head, double zoom)
    {
        var report = head.Last!;
        var page = web();
        var scale = page.DeviceDpi / 96.0 * zoom;
        var origin = page.PointToScreen(Point.Empty);
        var rect = Scale(report.Rect, scale);
        var region = Region(report, scale, rect);
        if (rect.W <= 0 || rect.H <= 0 || region.Count == 0)
        {
            ShowWindow(head.Window, SW_HIDE);
            return;
        }
        SetWindowPos(head.Window, IntPtr.Zero, origin.X + rect.X, origin.Y + rect.Y, rect.W, rect.H,
            SWP_NOACTIVATE | SWP_NOZORDER | SWP_NOOWNERZORDER | SWP_SHOWWINDOW);
        ApplyRegion(head.Window, region, rect);
    }

    private static Box Scale(Box b, double scale)
    {
        int x = (int)Math.Round(b.X * scale), y = (int)Math.Round(b.Y * scale);
        return new(x, y, (int)Math.Round((b.X + b.W) * scale) - x, (int)Math.Round((b.Y + b.H) * scale) - y);
    }

    // The parts of the window to show, in window pixels: the part in view
    // without the layers over it.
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

    private static void ApplyRegion(IntPtr window, List<Box> parts, Box rect)
    {
        if (parts.Count == 1 && parts[0] == new Box(0, 0, rect.W, rect.H))
        {
            SetWindowRgn(window, IntPtr.Zero, true);
            return;
        }
        var region = CreateRectRgn(0, 0, 0, 0);
        foreach (var part in parts)
        {
            var piece = CreateRectRgn(part.X, part.Y, part.X + part.W, part.Y + part.H);
            CombineRgn(region, region, piece, RGN_OR);
            DeleteObject(piece);
        }
        // The window owns the region from here on.
        if (SetWindowRgn(window, region, true) == 0) DeleteObject(region);
    }

    // Click-through, never activated, out of the taskbar, above this window.
    private void Adopt(IntPtr window)
    {
        var style = (long)GetWindowLongPtr(window, GWL_EXSTYLE);
        style = (style & ~WS_EX_APPWINDOW) | WS_EX_LAYERED | WS_EX_TRANSPARENT | WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW;
        SetWindowLongPtr(window, GWL_EXSTYLE, (IntPtr)style);
        SetLayeredWindowAttributes(window, 0, 255, LWA_ALPHA);
        SetWindowLongPtr(window, GWLP_HWNDPARENT, owner.Handle);
        SetWindowPos(window, IntPtr.Zero, 0, 0, 0, 0, SWP_NOACTIVATE | SWP_NOMOVE | SWP_NOSIZE | SWP_FRAMECHANGED);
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

    private const int GWL_EXSTYLE = -20, GWLP_HWNDPARENT = -8, SW_HIDE = 0, RGN_OR = 2;
    private const long WS_EX_LAYERED = 0x80000, WS_EX_TRANSPARENT = 0x20, WS_EX_NOACTIVATE = 0x08000000, WS_EX_TOOLWINDOW = 0x80, WS_EX_APPWINDOW = 0x40000;
    private const uint LWA_ALPHA = 2;
    private const uint SWP_NOSIZE = 0x1, SWP_NOMOVE = 0x2, SWP_NOZORDER = 0x4, SWP_NOACTIVATE = 0x10, SWP_FRAMECHANGED = 0x20, SWP_SHOWWINDOW = 0x40, SWP_NOOWNERZORDER = 0x200;

    private delegate bool EnumWindowsProc(IntPtr window, IntPtr parameter);
    [DllImport("user32.dll")] private static extern bool EnumWindows(EnumWindowsProc callback, IntPtr parameter);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern int GetWindowText(IntPtr window, StringBuilder text, int count);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern int GetClassName(IntPtr window, StringBuilder name, int count);
    [DllImport("user32.dll")] private static extern uint GetWindowThreadProcessId(IntPtr window, out uint process);
    [DllImport("user32.dll")] private static extern bool IsWindow(IntPtr window);
    [DllImport("user32.dll")] private static extern bool ShowWindow(IntPtr window, int command);
    [DllImport("user32.dll")] private static extern IntPtr GetWindowLongPtr(IntPtr window, int index);
    [DllImport("user32.dll")] private static extern IntPtr SetWindowLongPtr(IntPtr window, int index, IntPtr value);
    [DllImport("user32.dll")] private static extern bool SetLayeredWindowAttributes(IntPtr window, uint key, byte alpha, uint flags);
    [DllImport("user32.dll")] private static extern bool SetWindowPos(IntPtr window, IntPtr after, int x, int y, int width, int height, uint flags);
    [DllImport("user32.dll")] private static extern int SetWindowRgn(IntPtr window, IntPtr region, bool redraw);
    [DllImport("gdi32.dll")] private static extern IntPtr CreateRectRgn(int left, int top, int right, int bottom);
    [DllImport("gdi32.dll")] private static extern int CombineRgn(IntPtr destination, IntPtr first, IntPtr second, int mode);
    [DllImport("gdi32.dll")] private static extern bool DeleteObject(IntPtr gdiObject);
}
