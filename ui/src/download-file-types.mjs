// File types a finished download never opens Save As for by itself; they
// stay in the 下载 list, where 另存为… still saves them. A deny list after
// the dangerous types in Chromium's download_file_types.asciipb: programs,
// scripts, installers, shortcuts, disk images and documents carrying macros,
// on Windows, macOS and Linux.
// Every other type, and a name without an extension, counts as safe.
//
// Windows: programs and scripts (exe … hta), installers and packages
//   (msi … application), system components (cpl … inf), registry files and
//   shortcuts (reg lnk url scf), help and console files (chm msc gadget), Java
//   (jar jnlp), disk images (iso img vhd vhdx).
// macOS: application bundles, installers and disk images (app pkg mpkg dmg),
//   double-clickable scripts and automation (command … applescript).
// Linux: shell scripts and self-running programs (sh bash zsh run bin
//   AppImage), packages (deb rpm), desktop entries (desktop).
// Office documents with macros: docm dotm xlsm xltm xlam pptm potm ppam.
// Script languages an interpreter runs directly: py pl rb.
export const UNSAFE_DOWNLOAD_EXTENSIONS = new Set([
  // Windows
  "exe", "com", "scr", "pif", "bat", "cmd", "ps1", "psm1", "psd1", "vbs", "vbe",
  "js", "jse", "wsf", "wsh", "wsc", "ws", "hta", "msi", "msp", "mst", "msix",
  "msixbundle", "appx", "appxbundle", "appinstaller", "application", "cpl", "dll",
  "sys", "drv", "ocx", "inf", "reg", "lnk", "url", "scf", "chm", "msc", "gadget",
  "jar", "jnlp", "iso", "img", "vhd", "vhdx",
  // macOS
  "app", "pkg", "mpkg", "dmg", "command", "tool", "terminal", "workflow", "scpt",
  "applescript",
  // Linux
  "sh", "bash", "zsh", "run", "bin", "appimage", "deb", "rpm", "desktop",
  // Office documents with macros
  "docm", "dotm", "xlsm", "xltm", "xlam", "pptm", "potm", "ppam",
  // Scripts
  "py", "pl", "rb",
]);

// downloadExtension: the last extension of a file name, lower case; "" when
// there is none. Windows drops trailing dots and spaces from a name
// ("setup.exe. " is setup.exe), so they do not hide the real one. A leading
// dot counts too, so a name such as ".exe" is checked as well.
export function downloadExtension(name) {
  const base = String(name ?? "").split(/[\\/]/).pop().replace(/[.\s]+$/, "");
  const dot = base.lastIndexOf(".");
  return dot < 0 ? "" : base.slice(dot + 1).toLowerCase();
}

export function safeDownloadName(name) {
  return !UNSAFE_DOWNLOAD_EXTENSIONS.has(downloadExtension(name));
}
