using System.Collections.Specialized;
using System.Diagnostics;
using System.Drawing.Imaging;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using System.Text.Json;

namespace Cage.Windows;

internal static class SharedClipboard
{
    private static int generation;
    private static CancellationTokenSource sends = new();
    private static readonly Dictionary<string, string[]> copies = new();
    private static readonly List<string[]> readers = new();
    private static readonly HashSet<string> pending = new();
    private static readonly System.Windows.Forms.Timer timer = new() { Interval = 1000 };
    private static bool watching, loaded, collecting;
    private static string? lastImageDigest;

    // Windows clipboard locks briefly during Clipboard History, Snipping Tool,
    // or remote-desktop sync; retry ExternalException instead of aborting sync.
    internal static T WithRetry<T>(Func<T> operation)
    {
        for (var attempt = 0; ; attempt++)
        {
            try { return operation(); }
            catch (ExternalException) when (attempt < 5) { Thread.Sleep(15 + attempt * 10); }
        }
    }

    internal static void WithRetry(Action operation) =>
        WithRetry(() => { operation(); return true; });

    [DllImport("user32.dll", SetLastError = true)]
    private static extern bool OpenClipboard(IntPtr owner);
    [DllImport("user32.dll", SetLastError = true)]
    private static extern bool CloseClipboard();
    [DllImport("user32.dll")]
    private static extern bool IsClipboardFormatAvailable(uint format);
    [DllImport("user32.dll")]
    private static extern IntPtr GetClipboardData(uint format);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern uint RegisterClipboardFormat(string name);
    [DllImport("kernel32.dll")]
    private static extern IntPtr GlobalLock(IntPtr memory);
    [DllImport("kernel32.dll")]
    private static extern bool GlobalUnlock(IntPtr memory);
    [DllImport("kernel32.dll")]
    private static extern UIntPtr GlobalSize(IntPtr memory);
    [DllImport("shell32.dll", CharSet = CharSet.Unicode)]
    private static extern uint DragQueryFile(IntPtr drop, uint index, StringBuilder? file, uint length);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern IntPtr CreateWindowEx(int extendedStyle, string className, string? name, int style, int x, int y, int width, int height, IntPtr parent, IntPtr menu, IntPtr instance, IntPtr parameter);
    [DllImport("user32.dll")]
    private static extern bool DestroyWindow(IntPtr window);

    private static readonly IntPtr MessageOnly = new(-3);

    private const uint BitmapFormat = 2, DibFormat = 8, UnicodeTextFormat = 13, DropFormat = 15;
    private const int ClipboardBusy = unchecked((int)0x800401D0), ClipboardBadData = unchecked((int)0x800401D3);
    private static readonly Dictionary<string, uint> registered = new();

    // What a read finds, in this order: files, text from cells or rich text,
    // PNG bytes, a bitmap that only WinForms converts, plain text. Text "" is
    // a clipboard without anything that can be shared.
    internal sealed record HostContent(string[]? Files = null, string? Text = null, byte[]? Png = null, bool Bitmap = false);

    // Another program can hold the clipboard open for a moment while it reacts
    // to a copy: a clipboard manager, Clipboard History, an input method. The
    // WinForms clipboard then waits on the window's thread, a second for each
    // call, and a read between two of its calls returns empty text. A read
    // here opens the clipboard once, waits up to `wait` ms for it, and reports
    // a clipboard that stays held as busy, never as empty. It runs on any
    // thread. It opens with a window of its own: Windows lets a second
    // opener without a window into a clipboard that was opened without one.
    internal static T Opened<T>(Func<T> read, int wait = 1000)
    {
        var window = CreateWindowEx(0, "Message", null, 0, 0, 0, 0, 0, MessageOnly, IntPtr.Zero, IntPtr.Zero, IntPtr.Zero);
        try
        {
            var clock = Stopwatch.StartNew();
            for (var delay = 5; !OpenClipboard(window); delay = Math.Min(delay * 2, 50))
            {
                if (clock.ElapsedMilliseconds >= wait) throw new ExternalException("剪贴板被其他程序占用", ClipboardBusy);
                Thread.Sleep(delay);
            }
            try { return read(); }
            finally { CloseClipboard(); }
        }
        finally { if (window != IntPtr.Zero) DestroyWindow(window); }
    }

    internal static HostContent ReadHost(int wait = 1000) => Opened(() =>
    {
        if (IsClipboardFormatAvailable(DropFormat)) return new HostContent(Files: DropFiles());
        if (RichText(name => IsClipboardFormatAvailable(Registered(name)), UnicodeText) is { } rich) return new HostContent(Text: rich);
        if (IsClipboardFormatAvailable(Registered("PNG")) && Bytes(GetClipboardData(Registered("PNG"))) is { Length: > 0 } png)
            return new HostContent(Png: png);
        if (IsClipboardFormatAvailable(DibFormat) || IsClipboardFormatAvailable(BitmapFormat)) return new HostContent(Bitmap: true);
        return new HostContent(Text: PlainText());
    }, wait);

    // With the clipboard open: its owner may still fail to provide the text.
    private static string PlainText() => !IsClipboardFormatAvailable(UnicodeTextFormat) ? ""
        : UnicodeText() ?? throw new IOException("本机的新内容无法读取，请重新复制");

    private static uint Registered(string name)
    {
        lock (registered)
        {
            if (!registered.TryGetValue(name, out var format)) registered[name] = format = RegisterClipboardFormat(name);
            return format;
        }
    }

    private static byte[]? Bytes(IntPtr memory)
    {
        if (memory == IntPtr.Zero) return null;
        var start = GlobalLock(memory);
        if (start == IntPtr.Zero) return null;
        try
        {
            var bytes = new byte[checked((int)GlobalSize(memory))];
            Marshal.Copy(start, bytes, 0, bytes.Length);
            return bytes;
        }
        finally { GlobalUnlock(memory); }
    }

    // The text ends at its first NUL, and never past its memory.
    private static string? UnicodeText()
    {
        if (Bytes(GetClipboardData(UnicodeTextFormat)) is not { } bytes) return null;
        var text = Encoding.Unicode.GetString(bytes, 0, bytes.Length & ~1);
        var end = text.IndexOf('\0');
        return end < 0 ? text : text[..end];
    }

    private static string[] DropFiles()
    {
        var drop = GetClipboardData(DropFormat);
        if (drop == IntPtr.Zero) throw new IOException("本机的新内容无法读取，请重新复制");
        var files = new string[DragQueryFile(drop, uint.MaxValue, null, 0)];
        for (var index = 0u; index < files.Length; index++)
        {
            var name = new StringBuilder((int)DragQueryFile(drop, index, null, 0) + 1);
            DragQueryFile(drop, index, name, (uint)name.Capacity);
            files[index] = name.ToString();
        }
        return files;
    }

    private static string[] SelectedFiles() => Opened(() => IsClipboardFormatAvailable(DropFormat) ? DropFiles() : []);

    // A bitmap without PNG: WinForms converts it on the window's thread. It
    // gives nothing when another program held the clipboard at that moment.
    internal static byte[] BitmapPng()
    {
        using var image = Clipboard.GetImage();
        if (image == null)
        {
            Opened(() => true, wait: 0);
            throw new ExternalException("图片无法读取", ClipboardBadData);
        }
        if ((long)image.Width * image.Height > 40_000_000) throw new IOException("图片不能超过 4000 万像素");
        using var output = new MemoryStream();
        image.Save(output, ImageFormat.Png);
        return output.ToArray();
    }

    // Paste without clipboard sharing: the window shows this message itself.
    public static async Task<object> Paste(Func<string[], object> files)
    {
        try
        {
            var host = await Task.Run(() => ReadHost());
            if (host.Files is { } selected) return files(selected);
            if ((host.Png ?? (host.Bitmap ? BitmapPng() : null)) is { } pngBytes)
            {
                if (pngBytes.Length > 20 * 1024 * 1024) throw new InvalidDataException("图片不能超过 20 MB");
                using var pngStream = new MemoryStream(pngBytes);
                using var clipboardImage = Image.FromStream(pngStream);
                if ((long)clipboardImage.Width * clipboardImage.Height > 40_000_000) throw new InvalidDataException("图片不能超过 4000 万像素");
                return new { png = Convert.ToBase64String(pngBytes) };
            }
            return new { text = host.Text ?? "" };
        }
        catch (Exception error) when (Cause(error) == "剪贴板被其他程序占用") { throw new IOException("剪贴板被其他程序占用，请稍后重试", error); }
        catch (Exception error) when (Cause(error) == "图片无法读取") { throw new IOException("图片无法读取，请重新复制或选择图片", error); }
    }

    public static async Task<string> PasteText()
    {
        try { return await Task.Run(() => Opened(PlainText)); }
        catch (Exception error) when (Cause(error) == "剪贴板被其他程序占用") { throw new IOException("剪贴板被其他程序占用，请稍后重试", error); }
    }

    // Hash dimensions and RGB pixels so an external clipboard manager (e.g.
    // remote desktop software) rewriting the same image as CF_DIB/PNG does not
    // trigger an endless clipboard ownership loop.
    private static string ComputeImageDigest(Image image)
    {
        var ownsBitmap = image is not Bitmap;
        var bitmap = image as Bitmap ?? new Bitmap(image);
        try
        {
            var rect = new Rectangle(0, 0, bitmap.Width, bitmap.Height);
            var data = bitmap.LockBits(rect, ImageLockMode.ReadOnly, PixelFormat.Format24bppRgb);
            try
            {
                using var hash = IncrementalHash.CreateHash(HashAlgorithmName.SHA256);
                Span<byte> dims = stackalloc byte[8];
                BitConverter.TryWriteBytes(dims[..4], bitmap.Width);
                BitConverter.TryWriteBytes(dims[4..], bitmap.Height);
                hash.AppendData(dims);
                var rowBytes = bitmap.Width * 3;
                var row = new byte[rowBytes];
                for (var y = 0; y < bitmap.Height; y++)
                {
                    Marshal.Copy(IntPtr.Add(data.Scan0, y * data.Stride), row, 0, rowBytes);
                    hash.AppendData(row);
                }
                return Convert.ToHexString(hash.GetHashAndReset());
            }
            finally { bitmap.UnlockBits(data); }
        }
        finally
        {
            if (ownsBitmap) bitmap.Dispose();
        }
    }

    public static void Cancel()
    {
        generation++;
        var canceled = sends; sends = new();
        canceled.Cancel(); canceled.Dispose();
    }
    [DllImport("user32.dll")]
    private static extern uint GetClipboardSequenceNumber();
    public static uint Revision
    {
        get
        {
            if (!watching)
            {
                watching = true;
                timer.Tick += async (_, _) => await Collect();
                timer.Start();
            }
            return GetClipboardSequenceNumber();
        }
    }

    private static async Task<JsonElement> Cache(string action, string id = "")
    {
        var request = JsonSerializer.Serialize(new { action, cache_id = id });
        var result = await Backend.Json(["clipboard-files", "--json", "cache", request], CancellationToken.None, TimeSpan.FromSeconds(10), outputLimit: 30 << 20);
        if (result.Exit != 0) throw new IOException("clipboard_cache_operation_failed");
        return result.Data;
    }

    private static bool References(string[] selected, string[] owned)
    {
        var root = Path.GetDirectoryName(owned[0])!;
        return selected.Any(path => Path.GetFullPath(path).Equals(root, StringComparison.OrdinalIgnoreCase)
            || Path.GetFullPath(path).StartsWith(root + Path.DirectorySeparatorChar, StringComparison.OrdinalIgnoreCase)
            || root.StartsWith(Path.GetFullPath(path).TrimEnd(Path.DirectorySeparatorChar) + Path.DirectorySeparatorChar, StringComparison.OrdinalIgnoreCase));
    }

    private static async Task ReleaseLocal(string id)
    {
        try { await Cache("release", id); copies.Remove(id); }
        catch { /* The receipt remains available for the next ownership check. */ }
    }

    private static async Task Collect()
    {
        if (collecting) return;
        collecting = true;
        try
        {
            if (!loaded)
            {
                var result = await Cache("list");
                foreach (var item in result.GetProperty("selections").EnumerateArray())
                    copies.TryAdd(item.Text("cache_id"), item.GetProperty("paths").EnumerateArray().Select(path => path.GetString()!).ToArray());
                loaded = true;
            }
            foreach (var copy in copies.ToArray())
            {
                var selected = await Task.Run(SelectedFiles);
                if (pending.Contains(copy.Key) || References(selected, copy.Value) || readers.Any(paths => References(paths, copy.Value))) continue;
                await ReleaseLocal(copy.Key);
            }
        }
        catch { /* An unreadable OS clipboard retains its files. */ }
        finally { collecting = false; }
    }

    private static string ConnectionID(JsonElement request)
    {
        var connection = request.Text("connection_id");
        return string.IsNullOrEmpty(connection) ? "local" : connection;
    }

    private static async Task ReleaseRemote(string connection, string id, CancellationToken token)
    {
        var response = await Backend.Json(["clipboard-files", "--json", "--connection", string.IsNullOrEmpty(connection) ? "local" : connection, "release", id], token, TimeSpan.FromSeconds(10));
        if (response.Exit != 0) throw new IOException("clipboard_selection_release_failed");
    }

    public static async Task<object> Release(JsonElement request, CancellationToken token)
    {
        var id = request.Text("files");
        if (!Guid.TryParse(id, out _)) throw new InvalidDataException("剪贴板文件标识无效");
        await ReleaseRemote(ConnectionID(request), id, token);
        return new { ok = true };
    }

    // A cell range can advertise a bitmap preview without advertising RTF.
    // Even an empty formatted cell should keep its native formats on the host.
    private static string? RichText(Func<string, bool> has, Func<string?> text)
    {
        var cells = new[] { "Biff12", "Biff8", "Biff5", "XML Spreadsheet", DataFormats.CommaSeparatedValue }.Any(has);
        if (!cells && !has(DataFormats.Rtf)) return null;
        if (text() is { Length: > 0 } value) return value;
        return cells ? "" : null;
    }

    public static string? RichText(IDataObject? data)
    {
        if (data == null) return null;
        var formats = data.GetFormats(autoConvert: false);
        return RichText(format => formats.Contains(format), () => data.TryGetData<string>(DataFormats.UnicodeText, autoConvert: true, out var text) ? text : null);
    }

    // Write-side only: text that a guest echo must not replace. Besides RTF and
    // cells this covers CF_HTML (e.g. Figma layers, browser selections), which
    // Read deliberately leaves out of RichText so an image copied with HTML and
    // a URL keeps its image priority.
    public static string? PreservedText(IDataObject? data)
    {
        if (RichText(data) is { } rich) return rich;
        if (data == null || !data.GetFormats(autoConvert: false).Contains(DataFormats.Html)) return null;
        return data.TryGetData<string>(DataFormats.UnicodeText, autoConvert: true, out var text) && text.Length > 0 ? text : null;
    }

    // A guest may echo the host text with Unix line endings. Keep the original
    // clipboard owner and its native formats; genuinely new text still writes.
    public static bool IsHostEcho(IDataObject? data, string incoming) =>
        PreservedText(data) is { } existing && existing.Replace("\r\n", "\n") == incoming.Replace("\r\n", "\n");

    // The window tells these two causes from the message. System messages
    // come in their own words and language, and are not shown.
    internal static string? Cause(Exception error) => error switch
    {
        // CLIPBRD_E_CANT_OPEN, _EMPTY, _SET and _CLOSE
        ExternalException { ErrorCode: unchecked((int)0x800401D0) or unchecked((int)0x800401D1)
            or unchecked((int)0x800401D2) or unchecked((int)0x800401D4) } => "剪贴板被其他程序占用",
        // CLIPBRD_E_BAD_DATA, and what GDI+ throws for an image it cannot read
        ExternalException { ErrorCode: unchecked((int)0x800401D3) } or ArgumentException => "图片无法读取",
        _ => null,
    };

    private static async Task<object> Explained(Task<object> operation)
    {
        try { return await operation; }
        catch (Exception error) when (Cause(error) is { } cause) { throw new IOException(cause, error); }
    }

    public static Task<object> Read(JsonElement request, CancellationToken token) => Explained(ReadContent(request, token));
    public static Task<object> Write(JsonElement request, CancellationToken token) => Explained(WriteContent(request, token));

    private static async Task<object> ReadContent(JsonElement request, CancellationToken token)
    {
        var revision = Revision;
        var capturedGeneration = generation;
        var host = await Task.Run(() => ReadHost());
        if (host.Files is { } selected)
        {
            lastImageDigest = null;
            if (request.TryGetProperty("defer_files", out var defer) && defer.ValueKind == JsonValueKind.True)
                return new { revision, files_pending = true, count = selected.Length };
            using var cancellation = CancellationTokenSource.CreateLinkedTokenSource(token, sends.Token);
            readers.Add(selected);
            try
            {
                var connection = ConnectionID(request);
                var arguments = new List<string> { "clipboard-files", "--json", "--connection", connection, "send" };
                arguments.AddRange(selected);
                var response = await Backend.Json(arguments.ToArray(), cancellation.Token, TimeSpan.FromMinutes(30));
                if (response.Exit != 0) throw new IOException(response.Data.Text("message"));
                var files = response.Data.Text("files");
                if (capturedGeneration != generation || revision != Revision)
                {
                    try { await ReleaseRemote(connection, files, CancellationToken.None); } catch { }
                }
                return new { revision, files };
            }
            catch (OperationCanceledException) { throw new IOException("剪贴板文件传递已取消"); }
            finally { readers.Remove(selected); await Collect(); }
        }
        if ((host.Png ?? (host.Bitmap ? BitmapPng() : null)) is { } pngBytes)
        {
            if (pngBytes.Length > 20 * 1024 * 1024) throw new IOException("图片不能超过 20 MB");
            using var pngStream = new MemoryStream(pngBytes);
            using var image = Image.FromStream(pngStream);
            if ((long)image.Width * image.Height > 40_000_000) throw new IOException("图片不能超过 4000 万像素");
            var initial = request.TryGetProperty("initial", out var initProp) && initProp.ValueKind == JsonValueKind.True;
            var digest = ComputeImageDigest(image);
            if (!initial && digest == lastImageDigest)
            {
                return new { revision, unchanged = true };
            }
            lastImageDigest = digest;
            return new { revision, png = Convert.ToBase64String(pngBytes) };
        }
        lastImageDigest = null;
        return new { revision, text = host.Text ?? "" };
    }

    private static async Task<object> WriteContent(JsonElement request, CancellationToken token)
    {
        _ = Revision;
        var currentGeneration = generation;
        string[]? paths = null;
        var cache = "";
        if (request.Text("files") is { Length: > 0 } id)
        {
            if (!Guid.TryParse(id, out _)) throw new InvalidDataException("剪贴板文件标识无效");
            try
            {
                var response = await Backend.Json(["clipboard-files", "--json", "--connection", ConnectionID(request), "receive", id], token, TimeSpan.FromMinutes(30));
                if (response.Exit != 0) throw new IOException(response.Data.Text("message"));
                paths = response.Data.GetProperty("paths").EnumerateArray().Select(value => value.GetString()!).ToArray();
                cache = response.Data.Text("cache_id");
                if (cache.Length != 0) { copies[cache] = paths; pending.Add(cache); }
            }
            catch { loaded = false; throw; }
        }
        try
        {
            if (currentGeneration != generation || request.TryGetProperty("revision", out var expected) && expected.GetUInt32() != Revision)
            {
                if (cache.Length != 0) await ReleaseLocal(cache);
                return new { revision = Revision, superseded = true };
            }
            if (paths != null)
            {
                lastImageDigest = null;
                var files = new StringCollection(); files.AddRange(paths);
                WithRetry(() => Clipboard.SetFileDropList(files));
            }
            else if (request.Text("png") is { Length: > 0 } png)
            {
                var bytes = Convert.FromBase64String(png);
                if (bytes.Length > 20 * 1024 * 1024) throw new InvalidDataException("图片不能超过 20 MB");
                using var input = new MemoryStream(bytes);
                using var image = Image.FromStream(input);
                if ((long)image.Width * image.Height > 40_000_000) throw new InvalidDataException("图片不能超过 4000 万像素");
                var digest = ComputeImageDigest(image);
                var sameOnClipboard = false;
                if (WithRetry(Clipboard.ContainsImage))
                {
                    try
                    {
                        using var existing = WithRetry(Clipboard.GetImage);
                        if (existing != null && (long)existing.Width * existing.Height <= 40_000_000)
                        {
                            sameOnClipboard = ComputeImageDigest(existing) == digest;
                        }
                    }
                    catch { /* Fall through to write if existing image cannot be inspected. */ }
                }
                lastImageDigest = digest;
                if (!sameOnClipboard)
                {
                    // Publish both DIB/Bitmap and PNG stream so transparency survives in modern Windows apps.
                    using var pngCopy = new MemoryStream(bytes, writable: false);
                    var data = new DataObject();
                    data.SetImage(image);
                    data.SetData("PNG", false, pngCopy);
                    WithRetry(() => Clipboard.SetDataObject(data, copy: true));
                }
            }
            else if (request.TryGetProperty("text", out var text))
            {
                lastImageDigest = null;
                var value = text.GetString() ?? "";
                if (System.Text.Encoding.UTF8.GetByteCount(value) > 2 * 1024 * 1024) throw new InvalidDataException("文本不能超过 2 MB");
                if (!IsHostEcho(WithRetry(Clipboard.GetDataObject), value))
                {
                    WithRetry(() => { if (value.Length == 0) Clipboard.Clear(); else Clipboard.SetText(value); });
                }
            }
            else throw new InvalidDataException("剪贴板格式无效");
            var writtenRevision = Revision;
            if (cache.Length != 0) { try { await Cache("publish", cache); } catch { } }
            return new { revision = writtenRevision };
        }
        finally { pending.Remove(cache); await Collect(); }
    }
}
