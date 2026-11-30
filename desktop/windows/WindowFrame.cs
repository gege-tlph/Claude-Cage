using System.Drawing.Drawing2D;
using System.Runtime.InteropServices;

namespace Cage.Windows;

// The window without its system title bar (Windows 11). The workbench draws
// the title bar row itself (ui/src/window-controls.jsx, <html
// data-window-frame="custom">); this file supplies what a page inside a
// windowed WebView2 cannot do:
// - the window buttons. Windows 11 shows its snap layouts only for a button
//   that WM_NCHITTEST reports as HTMAXBUTTON, and a windowed WebView2 reports
//   nothing but drag regions. They are drawn here, in the look of the page's
//   own buttons (style B: rounded 34 × 24 tiles in full-height hit areas,
//   close running to the right edge);
// - a thin strip along the top edge for resizing, which the page covers;
// - a whole caption row while no workbench title bar is on screen (startup
//   splash, connection errors), so the window can still be moved and closed.
// Keep the geometry in step with window-controls.css.
internal enum FrameButton { None, Minimize, Maximize, Close }

internal readonly record struct FrameLayout(int Width, int Dpi, bool Maximized)
{
    internal const int RowDip = 32;
    internal const int ButtonDip = 36;
    internal const int CloseDip = 42;
    internal const int ResizeDip = 4;
    internal const int CornerDip = 16;

    internal float ScaleFactor => Dpi / 96f;
    internal int Scale(int dip) => (int)Math.Round(dip * ScaleFactor, MidpointRounding.AwayFromZero);
    internal int Row => Scale(RowDip);
    // Maximized windows have no edge to drag.
    internal int ResizeTop => Maximized ? 0 : Math.Max(2, Scale(ResizeDip));
    internal Rectangle Close => new(Width - Scale(CloseDip), 0, Scale(CloseDip), Row);
    internal Rectangle Maximize => new(Close.X - Scale(ButtonDip), 0, Scale(ButtonDip), Row);
    internal Rectangle Minimize => new(Maximize.X - Scale(ButtonDip), 0, Scale(ButtonDip), Row);
    internal Rectangle Buttons => Rectangle.FromLTRB(Minimize.X, 0, Width, Row);

    internal FrameButton ButtonAt(Point point) =>
        point.Y < 0 || point.Y >= Row ? FrameButton.None
        : Close.Contains(point) ? FrameButton.Close
        : Maximize.Contains(point) ? FrameButton.Maximize
        : Minimize.Contains(point) ? FrameButton.Minimize
        : FrameButton.None;

    // Client point → WM_NCHITTEST code. captionRow: the whole row drags the
    // window (no workbench title bar on screen).
    internal int HitTest(Point point, bool captionRow, bool buttons)
    {
        if (point.Y < ResizeTop)
        {
            var corner = Scale(CornerDip);
            return point.X < corner ? WindowFrame.HTTOPLEFT : point.X >= Width - corner ? WindowFrame.HTTOPRIGHT : WindowFrame.HTTOP;
        }
        if (buttons)
            switch (ButtonAt(point))
            {
                case FrameButton.Close: return WindowFrame.HTCLOSE;
                case FrameButton.Maximize: return WindowFrame.HTMAXBUTTON;
                case FrameButton.Minimize: return WindowFrame.HTMINBUTTON;
            }
        return captionRow && point.Y >= 0 && point.Y < Row ? WindowFrame.HTCAPTION : WindowFrame.HTCLIENT;
    }
}

internal static class WindowFrame
{
    internal const int WM_NCCALCSIZE = 0x0083, WM_NCHITTEST = 0x0084, WM_NCMOUSEMOVE = 0x00A0,
        WM_NCLBUTTONDOWN = 0x00A1, WM_NCLBUTTONUP = 0x00A2, WM_NCLBUTTONDBLCLK = 0x00A3,
        WM_NCRBUTTONDOWN = 0x00A4, WM_NCRBUTTONUP = 0x00A5, WM_NCMOUSELEAVE = 0x02A2;
    internal const int HTCLIENT = 1, HTCAPTION = 2, HTMINBUTTON = 8, HTMAXBUTTON = 9,
        HTTOP = 12, HTTOPLEFT = 13, HTTOPRIGHT = 14, HTCLOSE = 20;

    // Windows 11 only: there the system still draws the window's border,
    // corners and shadow without a caption. High contrast keeps the system
    // title bar, which follows the contrast theme.
    internal static bool Supported() =>
        OperatingSystem.IsWindowsVersionAtLeast(10, 0, 22000) && !SystemInformation.HighContrast;

    internal static FrameButton ButtonFromCode(int code) => code switch
    {
        HTMINBUTTON => FrameButton.Minimize,
        HTMAXBUTTON => FrameButton.Maximize,
        HTCLOSE => FrameButton.Close,
        _ => FrameButton.None,
    };

    [StructLayout(LayoutKind.Sequential)]
    private struct RECT { public int Left, Top, Right, Bottom; }

    [StructLayout(LayoutKind.Sequential)]
    private struct NCCALCSIZE_PARAMS { public RECT Rect0, Rect1, Rect2; public IntPtr Position; }

    [StructLayout(LayoutKind.Sequential)]
    private struct APPBARDATA { public int Size; public IntPtr Window; public uint CallbackMessage; public uint Edge; public RECT Rect; public IntPtr Param; }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct MONITORINFO { public int Size; public RECT Monitor; public RECT Work; public uint Flags; }

    [StructLayout(LayoutKind.Sequential)]
    private struct TRACKMOUSEEVENT { public int Size; public uint Flags; public IntPtr Window; public uint HoverTime; }

    [DllImport("user32.dll")] private static extern int GetSystemMetricsForDpi(int index, uint dpi);
    [DllImport("user32.dll")] private static extern uint GetDpiForWindow(IntPtr window);
    [DllImport("user32.dll")] private static extern bool IsZoomed(IntPtr window);
    [DllImport("user32.dll")] private static extern IntPtr MonitorFromWindow(IntPtr window, uint flags);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern bool GetMonitorInfo(IntPtr monitor, ref MONITORINFO info);
    [DllImport("user32.dll")] private static extern bool TrackMouseEvent(ref TRACKMOUSEEVENT track);
    [DllImport("user32.dll")] private static extern bool SetWindowPos(IntPtr window, IntPtr after, int x, int y, int width, int height, uint flags);
    [DllImport("shell32.dll")] private static extern IntPtr SHAppBarMessage(uint message, ref APPBARDATA data);

    // The caption goes; the side and bottom borders stay outside the visible
    // window, as on any Windows 11 window, so those edges resize as usual.
    // Maximized, the window hangs past the monitor by its frame on every
    // side: the top gets the same inset the system gives the other sides.
    // An auto-hidden taskbar keeps two pixels so the mouse can still call it.
    internal static void CalculateClientArea(ref Message message)
    {
        var parameters = Marshal.PtrToStructure<NCCALCSIZE_PARAMS>(message.LParam);
        var originalTop = parameters.Rect0.Top;
        DefWindowProc(ref message);
        parameters = Marshal.PtrToStructure<NCCALCSIZE_PARAMS>(message.LParam);
        parameters.Rect0.Top = originalTop;
        if (IsZoomed(message.HWnd))
        {
            var dpi = GetDpiForWindow(message.HWnd);
            parameters.Rect0.Top += GetSystemMetricsForDpi(SM_CYFRAME, dpi) + GetSystemMetricsForDpi(SM_CXPADDEDBORDER, dpi);
            ReserveAutoHideTaskbars(message.HWnd, ref parameters.Rect0);
        }
        Marshal.StructureToPtr(parameters, message.LParam, false);
        message.Result = IntPtr.Zero;
    }

    private const int SM_CYFRAME = 33, SM_CXPADDEDBORDER = 92;
    private const uint ABM_GETSTATE = 0x4, ABM_GETAUTOHIDEBAREX = 0xB, ABS_AUTOHIDE = 0x1;
    private const uint ABE_LEFT = 0, ABE_TOP = 1, ABE_RIGHT = 2, ABE_BOTTOM = 3;

    private static void ReserveAutoHideTaskbars(IntPtr window, ref RECT client)
    {
        var state = new APPBARDATA { Size = Marshal.SizeOf<APPBARDATA>() };
        if (((uint)SHAppBarMessage(ABM_GETSTATE, ref state) & ABS_AUTOHIDE) == 0) return;
        var info = new MONITORINFO { Size = Marshal.SizeOf<MONITORINFO>() };
        if (!GetMonitorInfo(MonitorFromWindow(window, 2 /* MONITOR_DEFAULTTONEAREST */), ref info)) return;
        bool HasBar(uint edge)
        {
            var data = new APPBARDATA { Size = Marshal.SizeOf<APPBARDATA>(), Edge = edge, Rect = info.Monitor };
            return SHAppBarMessage(ABM_GETAUTOHIDEBAREX, ref data) != IntPtr.Zero;
        }
        if (HasBar(ABE_TOP)) client.Top += 2;
        if (HasBar(ABE_BOTTOM)) client.Bottom -= 2;
        if (HasBar(ABE_LEFT)) client.Left += 2;
        if (HasBar(ABE_RIGHT)) client.Right -= 2;
    }

    [DllImport("user32.dll", EntryPoint = "DefWindowProcW")]
    private static extern IntPtr DefWindowProcNative(IntPtr window, int message, IntPtr wParam, IntPtr lParam);

    private static void DefWindowProc(ref Message message) =>
        message.Result = DefWindowProcNative(message.HWnd, message.Msg, message.WParam, message.LParam);

    // Makes Windows recalculate the frame once the window exists.
    internal static void RefreshFrame(IntPtr window) =>
        SetWindowPos(window, IntPtr.Zero, 0, 0, 0, 0, 0x0001 | 0x0002 | 0x0004 | 0x0010 | 0x0020 /* NOSIZE NOMOVE NOZORDER NOACTIVATE FRAMECHANGED */);

    // Asks for WM_NCMOUSELEAVE, so a hovered button lets go when the mouse
    // leaves. TME_NONCLIENT: without it the leave arrives after a hover delay.
    internal static void TrackNonClientLeave(IntPtr window)
    {
        var track = new TRACKMOUSEEVENT { Size = Marshal.SizeOf<TRACKMOUSEEVENT>(), Flags = 0x00000002 | 0x00000010 /* LEAVE NONCLIENT */, Window = window };
        TrackMouseEvent(ref track);
    }

    internal static Point ScreenPoint(IntPtr lParam)
    {
        var value = unchecked((int)(long)lParam);
        return new Point((short)(value & 0xFFFF), (short)((value >> 16) & 0xFFFF));
    }
}

// Drawn above the WebView2. It answers WM_NCHITTEST with the real codes
// (Windows 11 offers snap layouts on the window under the mouse that says
// HTMAXBUTTON) and hands caption and top-edge mouse messages to the window,
// whose default handling then moves, resizes, maximizes or opens the system
// menu. Button clicks are handled here: left to DefWindowProc, a button code
// would draw the old Windows caption buttons over the page.
internal sealed class WindowFrameOverlay : Control
{
    private FrameLayout layout;
    private bool captionRow = true, buttonsVisible = true, trackingLeave;
    private FrameButton hover, pressed;
    private Color surface = SystemColors.Control, ink = SystemColors.ControlText;
    private readonly ToolTip tip = new() { UseAnimation = false, UseFading = false };
    private readonly System.Windows.Forms.Timer tipDelay = new() { Interval = 600 };
    private FrameButton tipFor;

    internal event Action<FrameButton>? ButtonClicked;
    // Tooltip text for a button; null for none.
    private Func<FrameButton, string?>? buttonLabel;
    internal void LabelButtons(Func<FrameButton, string?> label) => buttonLabel = label;

    internal WindowFrameOverlay()
    {
        SetStyle(ControlStyles.UserPaint | ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer | ControlStyles.ResizeRedraw, true);
        SetStyle(ControlStyles.Selectable, false);
        TabStop = false;
        AccessibleRole = AccessibleRole.TitleBar;
        tipDelay.Tick += (_, _) => {
            tipDelay.Stop();
            if (hover == FrameButton.None || hover != tipFor || buttonLabel?.Invoke(hover) is not { Length: > 0 } text) return;
            var area = hover == FrameButton.Close ? layout.Close : hover == FrameButton.Maximize ? layout.Maximize : layout.Minimize;
            tip.Show(text, this, area.Left, layout.Row + layout.Scale(4), 4000);
        };
    }

    protected override void Dispose(bool disposing)
    {
        if (disposing) { tipDelay.Dispose(); tip.Dispose(); }
        base.Dispose(disposing);
    }

    internal FrameLayout Geometry => layout;
    internal bool CaptionRow => captionRow;
    internal bool ButtonsVisible => buttonsVisible;
    internal FrameButton Hover => hover;
    internal FrameButton Pressed => pressed;

    internal void Arrange(int width, int dpi, bool maximized, bool captionRow, bool buttons)
    {
        var next = new FrameLayout(Math.Max(0, width), dpi, maximized);
        if (next == layout && captionRow == this.captionRow && buttons == buttonsVisible && Bounds.Width == next.Width) return;
        layout = next; this.captionRow = captionRow; buttonsVisible = buttons;
        Bounds = new Rectangle(0, 0, next.Width, next.Row);
        // Over the workbench only the top strip and the buttons cover the
        // page; elsewhere its own title bar shows through.
        var shape = new Region(new Rectangle(0, 0, next.Width, next.Row));
        if (!captionRow)
        {
            shape.MakeEmpty();
            if (next.ResizeTop > 0) shape.Union(new Rectangle(0, 0, next.Width, next.ResizeTop));
            if (buttons) shape.Union(next.Buttons);
        }
        var old = Region; Region = shape; old?.Dispose();
        Invalidate();
    }

    internal void SetColors(Color surface, Color ink)
    {
        if (surface == this.surface && ink == this.ink) return;
        this.surface = surface; this.ink = ink; Invalidate();
    }

    internal void SetState(FrameButton hover, FrameButton pressed)
    {
        if (hover != this.hover)
        {
            tip.Hide(this); tipDelay.Stop();
            tipFor = hover;
            if (hover != FrameButton.None) tipDelay.Start();
        }
        if (hover == this.hover && pressed == this.pressed) return;
        this.hover = hover; this.pressed = pressed; Invalidate();
    }

    // Ends any hover or press, e.g. when the window changes state.
    internal void Release() { trackingLeave = false; SetState(FrameButton.None, FrameButton.None); }

    private IntPtr Window => FindForm() is { IsHandleCreated: true } form ? form.Handle : IntPtr.Zero;

    [System.Runtime.InteropServices.DllImport("user32.dll", EntryPoint = "SendMessageW")]
    private static extern IntPtr SendMessage(IntPtr window, int message, IntPtr wParam, IntPtr lParam);

    private IntPtr Forward(ref Message m) => Window == IntPtr.Zero ? IntPtr.Zero : SendMessage(Window, m.Msg, m.WParam, m.LParam);

    private static bool WindowCode(IntPtr code) => (int)code is WindowFrame.HTCAPTION or WindowFrame.HTTOP or WindowFrame.HTTOPLEFT or WindowFrame.HTTOPRIGHT;

    protected override void WndProc(ref Message m)
    {
        switch (m.Msg)
        {
            case WindowFrame.WM_NCHITTEST:
                m.Result = layout.HitTest(PointToClient(WindowFrame.ScreenPoint(m.LParam)), captionRow, buttonsVisible);
                return;
            case WindowFrame.WM_NCMOUSEMOVE:
            {
                var button = WindowFrame.ButtonFromCode((int)m.WParam);
                // A press survives leaving the button and coming back, as on system buttons.
                SetState(button, pressed);
                if (button != FrameButton.None && !trackingLeave) { WindowFrame.TrackNonClientLeave(Handle); trackingLeave = true; }
                if (WindowCode(m.WParam)) { m.Result = Forward(ref m); return; }
                m.Result = IntPtr.Zero;
                return;
            }
            case WindowFrame.WM_NCMOUSELEAVE:
                Release();
                return;
            case WindowFrame.WM_NCLBUTTONDOWN:
            case WindowFrame.WM_NCLBUTTONDBLCLK:
            {
                if (WindowCode(m.WParam)) { tip.Hide(this); m.Result = Forward(ref m); return; }
                var button = WindowFrame.ButtonFromCode((int)m.WParam);
                if (button != FrameButton.None) SetState(button, button);
                m.Result = IntPtr.Zero;
                return;
            }
            case WindowFrame.WM_NCLBUTTONUP:
            {
                if (WindowCode(m.WParam)) { m.Result = Forward(ref m); return; }
                var button = WindowFrame.ButtonFromCode((int)m.WParam);
                var clicked = button != FrameButton.None && button == pressed;
                SetState(button, FrameButton.None);
                m.Result = IntPtr.Zero;
                if (clicked) { tip.Hide(this); ButtonClicked?.Invoke(button); }
                return;
            }
            case WindowFrame.WM_NCRBUTTONDOWN:
            case WindowFrame.WM_NCRBUTTONUP:
                // The window's own handling opens the system menu.
                m.Result = Forward(ref m);
                return;
        }
        base.WndProc(ref m);
    }

    protected override void OnPaintBackground(PaintEventArgs e) { }

    protected override void OnPaint(PaintEventArgs e)
    {
        using (var brush = new SolidBrush(surface)) e.Graphics.FillRectangle(brush, ClientRectangle);
        if (!buttonsVisible) return;
        PaintButton(e.Graphics, FrameButton.Minimize, layout.Minimize);
        PaintButton(e.Graphics, FrameButton.Maximize, layout.Maximize);
        PaintButton(e.Graphics, FrameButton.Close, layout.Close);
    }

    internal static readonly Color CloseHover = ColorTranslator.FromHtml("#c42b1c");
    internal static readonly Color ClosePressed = ColorTranslator.FromHtml("#b22a1b");

    // Tile fill for a button state; Color.Empty when nothing is drawn.
    internal static Color TileColor(FrameButton button, bool hovered, bool down, Color surface, Color ink) =>
        button == FrameButton.Close
            ? down ? ClosePressed : hovered ? CloseHover : Color.Empty
            : down ? WindowChrome.Mix(surface, ink, 0.15) : hovered ? WindowChrome.Mix(surface, ink, 0.09) : Color.Empty;

    private void PaintButton(Graphics graphics, FrameButton button, Rectangle area)
    {
        var s = layout.ScaleFactor;
        var hovered = hover == button;
        var down = pressed == button && hovered;
        var tile = TileColor(button, hovered, down, surface, ink);
        if (tile != Color.Empty)
        {
            // inset: 4px 1px, close 4px 7px 4px 1px
            var right = button == FrameButton.Close ? 7 : 1;
            var bounds = RectangleF.FromLTRB(area.Left + 1 * s, area.Top + 4 * s, area.Right - right * s, area.Bottom - 4 * s);
            using var path = WindowChrome.CreateRoundedRectPath(bounds, 6 * s);
            using var brush = new SolidBrush(tile);
            var smoothing = graphics.SmoothingMode;
            graphics.SmoothingMode = SmoothingMode.AntiAlias;
            graphics.FillPath(brush, path);
            graphics.SmoothingMode = smoothing;
        }
        var glyphInk = button == FrameButton.Close && (hovered || down) ? Color.White : ink;
        var size = (int)Math.Round(10 * s);
        var stroke = Math.Max(1, (int)Math.Round(s));
        // Centred in the button; the close glyph sits 3px left, over its tile.
        var x = area.Left + (area.Width - size) / 2 - (button == FrameButton.Close ? (int)Math.Round(3 * s) : 0);
        var y = area.Top + (area.Height - size) / 2;
        using var ink2 = new SolidBrush(glyphInk);
        switch (button)
        {
            case FrameButton.Minimize:
                graphics.FillRectangle(ink2, x, y + (int)Math.Round(5 * s), size, stroke);
                break;
            case FrameButton.Maximize when layout.Maximized:
            {
                var box = (int)Math.Round(8 * s);
                var offset = size - box;
                // Back square: its top and right edges, and the stubs that meet the front one.
                graphics.FillRectangle(ink2, x + offset, y, box, stroke);
                graphics.FillRectangle(ink2, x + size - stroke, y, stroke, box);
                graphics.FillRectangle(ink2, x + offset, y, stroke, offset);
                graphics.FillRectangle(ink2, x + box, y + box - stroke, offset, stroke);
                Outline(graphics, ink2, new Rectangle(x, y + offset, box, box), stroke);
                break;
            }
            case FrameButton.Maximize:
                Outline(graphics, ink2, new Rectangle(x, y, size, size), stroke);
                break;
            case FrameButton.Close:
            {
                using var pen = new Pen(glyphInk, s);
                var smoothing = graphics.SmoothingMode;
                graphics.SmoothingMode = SmoothingMode.AntiAlias;
                graphics.DrawLine(pen, x + 0.5f * s, y + 0.5f * s, x + 9.5f * s, y + 9.5f * s);
                graphics.DrawLine(pen, x + 9.5f * s, y + 0.5f * s, x + 0.5f * s, y + 9.5f * s);
                graphics.SmoothingMode = smoothing;
                break;
            }
        }
    }

    private static void Outline(Graphics graphics, Brush brush, Rectangle box, int stroke)
    {
        graphics.FillRectangle(brush, box.Left, box.Top, box.Width, stroke);
        graphics.FillRectangle(brush, box.Left, box.Bottom - stroke, box.Width, stroke);
        graphics.FillRectangle(brush, box.Left, box.Top, stroke, box.Height);
        graphics.FillRectangle(brush, box.Right - stroke, box.Top, stroke, box.Height);
    }
}
