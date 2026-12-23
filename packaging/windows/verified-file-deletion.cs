using System;
using System.ComponentModel;
using System.IO;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

public static class CageVerifiedFile
{
    [StructLayout(LayoutKind.Sequential)] private struct UnicodeString { public ushort Length, MaximumLength; public IntPtr Buffer; }
    [StructLayout(LayoutKind.Sequential)] private struct ObjectAttributes
    {
        public int Length;
        public IntPtr RootDirectory, ObjectName;
        public uint Attributes;
        public IntPtr SecurityDescriptor, SecurityQualityOfService;
    }
    [StructLayout(LayoutKind.Sequential)] private struct IOStatus { public IntPtr Status, Information; }
    [StructLayout(LayoutKind.Sequential)] private struct AttributeTag { public uint Attributes, Tag; }
    [StructLayout(LayoutKind.Sequential)] private struct FileInformation
    {
        public uint Attributes, CreationLow, CreationHigh, AccessLow, AccessHigh, WriteLow, WriteHigh;
        public uint VolumeSerial, SizeHigh, SizeLow, Links, IndexHigh, IndexLow;
    }

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern SafeFileHandle CreateFile(string path, uint access, uint share, IntPtr security, uint disposition, uint flags, IntPtr template);
    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool GetFileInformationByHandleEx(SafeFileHandle file, int kind, out AttributeTag info, uint size);
    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool GetFileInformationByHandle(SafeFileHandle file, out FileInformation info);
    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool SetFileInformationByHandle(SafeFileHandle file, int kind, ref byte delete, uint size);
    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool SetFileInformationByHandle(SafeFileHandle file, int kind, ref uint flags, uint size);
    [DllImport("ntdll.dll")]
    private static extern int NtFlushBuffersFileEx(SafeFileHandle file, uint flags, IntPtr parameters, uint size, out IOStatus status);
    [DllImport("ntdll.dll")]
    private static extern int NtCreateFile(out SafeFileHandle file, uint access, ref ObjectAttributes attributes,
        out IOStatus status, IntPtr allocationSize, uint fileAttributes, uint share, uint disposition, uint options, IntPtr ea, uint eaLength);
    [DllImport("ntdll.dll")] private static extern uint RtlNtStatusToDosError(int status);
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool MoveFileEx(string from, string to, uint flags);
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool CreateHardLink(string path, string existing, IntPtr security);

    public static FileStream Open(string root, string relative)
    {
        // A later deletion must operate on this same verified handle.
        return Open(root, relative, 0x80110000); // GENERIC_READ | DELETE | SYNCHRONIZE
    }

    public static FileStream OpenRead(string root, string relative)
    {
        return Open(root, relative, 0x80100000); // GENERIC_READ | SYNCHRONIZE
    }

    private static FileStream Open(string root, string relative, uint access)
    {
        if (String.IsNullOrEmpty(relative) || Path.IsPathRooted(relative) || relative.IndexOf(':') >= 0)
            throw new IOException("Invalid relative installation path");
        foreach (string part in relative.Replace('/', '\\').Split('\\'))
            if (part == ".." || part == "." || part.Length == 0) throw new IOException("Invalid relative installation path");

        // The directory handle anchors the lookup. OBJ_DONT_REPARSE also
        // refuses a junction swapped into any ancestor of the relative path.
        using (SafeFileHandle directory = CreateFile(root, 0x80000000, 7, IntPtr.Zero, 3, 0x02200000, IntPtr.Zero))
        {
            if (directory.IsInvalid) throw new Win32Exception(Marshal.GetLastWin32Error());
            if ((GetAttributes(directory) & 0x400) != 0) throw new IOException("Installation directory is a reparse point");
            IntPtr text = Marshal.StringToHGlobalUni(relative.Replace('/', '\\'));
            IntPtr name = Marshal.AllocHGlobal(Marshal.SizeOf(typeof(UnicodeString)));
            try
            {
                UnicodeString value = new UnicodeString { Length = checked((ushort)(relative.Length * 2)), MaximumLength = checked((ushort)(relative.Length * 2)), Buffer = text };
                Marshal.StructureToPtr(value, name, false);
                ObjectAttributes attributes = new ObjectAttributes {
                    Length = Marshal.SizeOf(typeof(ObjectAttributes)), RootDirectory = directory.DangerousGetHandle(), ObjectName = name, Attributes = 0x1040,
                };
                IOStatus status;
                SafeFileHandle file;
                // Share read/delete but never writes while verifying this handle.
                int result = NtCreateFile(out file, access, ref attributes, out status, IntPtr.Zero, 0, 5, 1, 0x00200060, IntPtr.Zero, 0);
                if (result < 0) { if (file != null) file.Dispose(); throw new Win32Exception((int)RtlNtStatusToDosError(result)); }
                try
                {
                    if ((GetAttributes(file) & 0x410) != 0) throw new IOException("Installation file is a directory or reparse point");
                    return new FileStream(file, FileAccess.Read);
                }
                catch { file.Dispose(); throw; }
            }
            finally { Marshal.FreeHGlobal(name); Marshal.FreeHGlobal(text); }
        }
    }

    private static uint GetAttributes(SafeFileHandle file)
    {
        AttributeTag tag;
        if (GetFileInformationByHandleEx(file, 9, out tag, 8)) return tag.Attributes;
        // FAT32 and exFAT reject FileAttributeTagInfo with these errors. They
        // cannot store reparse points, so the plain attributes are sufficient.
        int error = Marshal.GetLastWin32Error();
        if (error != 1 && error != 50 && error != 87) throw new Win32Exception(error);
        FileInformation info;
        if (!GetFileInformationByHandle(file, out info)) throw new Win32Exception(Marshal.GetLastWin32Error());
        return info.Attributes;
    }

    // One rename over the file already there, written through: whenever the
    // computer stops, the name leads to one of the two complete files.
    public static void Replace(string from, string to)
    {
        if (!MoveFileEx(from, to, 9)) throw new Win32Exception(Marshal.GetLastWin32Error()); // REPLACE_EXISTING | WRITE_THROUGH
    }

    // A second name for a file on the same volume; FAT and exFAT have none.
    public static void Link(string path, string existing)
    {
        if (!CreateHardLink(path, existing, IntPtr.Zero)) throw new Win32Exception(Marshal.GetLastWin32Error());
    }

    public static void Delete(FileStream file)
    {
        byte delete = 1;
        if (SetFileInformationByHandle(file.SafeFileHandle, 4, ref delete, 1)) return;
        int error = Marshal.GetLastWin32Error();
        // A program folder that was copied or restored can be read-only.
        uint force = 0x11; // FILE_DISPOSITION_DELETE | FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE
        if (error == 5 && (GetAttributes(file.SafeFileHandle) & 1) != 0 && SetFileInformationByHandle(file.SafeFileHandle, 21, ref force, 4)) return;
        throw new Win32Exception(error);
    }

    // Has the files on the disk when it returns. Each is written out of the
    // cache by itself; the disk is asked to keep what it took once, with the
    // last one: asked for thousands of files, it takes a minute. A file that
    // cannot be opened for writing is left out.
    public static void WriteOut(string root, string[] paths)
    {
        FileStream last = null;
        try
        {
            foreach (string path in paths)
            {
                FileStream file;
                try { file = new FileStream(Path.Combine(root, path), FileMode.Open, FileAccess.Write, FileShare.ReadWrite | FileShare.Delete); }
                catch (IOException) { continue; }
                catch (UnauthorizedAccessException) { continue; }
                if (last != null) last.Dispose();
                last = file;
                IOStatus status;
                // Not every file system knows the flag (FLUSH_FLAGS_NO_SYNC).
                if (NtFlushBuffersFileEx(file.SafeFileHandle, 2, IntPtr.Zero, 0, out status) < 0) TryFlush(file);
            }
            if (last != null) TryFlush(last);
        }
        finally { if (last != null) last.Dispose(); }
    }

    private static void TryFlush(FileStream file)
    {
        try { file.Flush(true); } catch (IOException) { } catch (UnauthorizedAccessException) { }
    }
}
