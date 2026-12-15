using System.Runtime.InteropServices;

namespace Cage.Windows;

// The refresh rate of the screen showing this window, for the page
// (host-refresh.mjs): the display mode's frequency in Hz, or null where
// Windows reports none (0 or 1 stand for the hardware's default).
internal static class HostRefresh
{
    internal static int? Usable(int frequency) => frequency > 1 && frequency <= 1000 ? frequency : null;

    // The screen holding most of the window.
    internal static int? Read(Screen screen)
    {
        var mode = new DEVMODE { Size = (short)Marshal.SizeOf<DEVMODE>() };
        return EnumDisplaySettings(screen.DeviceName, ENUM_CURRENT_SETTINGS, ref mode) ? Usable(mode.DisplayFrequency) : null;
    }

    // The script that hands it to the page: window.cageHostRefresh, then the
    // event cage-host-refresh.
    internal static string Script(int? hz) =>
        $"window.cageHostRefresh = {(hz is { } value ? value.ToString(System.Globalization.CultureInfo.InvariantCulture) : "null")}; window.dispatchEvent(new Event('cage-host-refresh'));";

    private const int ENUM_CURRENT_SETTINGS = -1;

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct DEVMODE
    {
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 32)] public string DeviceName;
        public short SpecVersion, DriverVersion, Size, DriverExtra;
        public int Fields, PositionX, PositionY, DisplayOrientation, DisplayFixedOutput;
        public short Color, Duplex, YResolution, TTOption, Collate;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 32)] public string FormName;
        public short LogPixels;
        public int BitsPerPel, PelsWidth, PelsHeight, DisplayFlags, DisplayFrequency;
        public int ICMMethod, ICMIntent, MediaType, DitherType, Reserved1, Reserved2, PanningWidth, PanningHeight;
    }

    [DllImport("user32.dll", CharSet = CharSet.Unicode, EntryPoint = "EnumDisplaySettingsW")]
    private static extern bool EnumDisplaySettings(string device, int mode, ref DEVMODE devMode);
}
