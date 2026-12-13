import test from "node:test";
import assert from "node:assert/strict";
import { UNSAFE_DOWNLOAD_EXTENSIONS, downloadExtension, safeDownloadName } from "./download-file-types.mjs";

test("the last extension decides, in any case", () => {
  assert.equal(downloadExtension("report.PDF"), "pdf");
  assert.equal(downloadExtension("invoice.pdf.exe"), "exe");
  assert.equal(downloadExtension("archive.tar.gz"), "gz");
  assert.equal(downloadExtension("README"), "");
  assert.equal(downloadExtension(""), "");
  assert.equal(downloadExtension(undefined), "");
  // Windows drops trailing dots and spaces.
  assert.equal(downloadExtension("setup.exe. "), "exe");
  assert.equal(downloadExtension("setup.exe..."), "exe");
  assert.equal(downloadExtension(".exe"), "exe");
  assert.equal(downloadExtension("folder/inner.bat"), "bat");
  assert.equal(downloadExtension("folder\\inner.bat"), "bat");
});

test("programs, scripts, installers, shortcuts, disk images and macro documents are unsafe", () => {
  for (const name of [
    "setup.exe", "SETUP.EXE", "tool.com", "x.scr", "x.pif", "run.bat", "run.cmd", "a.ps1", "a.psm1", "a.psd1",
    "a.vbs", "a.vbe", "a.js", "a.jse", "a.wsf", "a.wsh", "a.wsc", "a.ws", "a.hta", "a.msi", "a.msp", "a.mst",
    "a.msix", "a.msixbundle", "a.appx", "a.appxbundle", "a.appinstaller", "a.application", "a.cpl", "a.dll",
    "a.sys", "a.drv", "a.ocx", "a.inf", "a.reg", "a.lnk", "a.url", "a.scf", "a.chm", "a.msc", "a.gadget",
    "a.jar", "a.jnlp", "a.iso", "a.img", "a.vhd", "a.vhdx",
    "A.app", "a.pkg", "a.mpkg", "a.dmg", "a.command", "a.tool", "a.terminal", "a.workflow", "a.scpt", "a.applescript",
    "a.sh", "a.bash", "a.zsh", "a.run", "a.bin", "Tool.AppImage", "a.deb", "a.rpm", "a.desktop",
    "a.docm", "a.dotm", "a.xlsm", "a.xltm", "a.xlam", "a.pptm", "a.potm", "a.ppam",
    "a.py", "a.pl", "a.rb",
    "invoice.pdf.exe",
  ]) assert.equal(safeDownloadName(name), false, name);
});

test("documents, media, archives and names without an extension are safe", () => {
  for (const name of [
    "报告.pdf", "deck.pptx", "sheet.xlsx", "notes.docx", "data.csv", "photo.JPG", "clip.mp4", "song.mp3",
    "archive.zip", "archive.tar.gz", "page.html", "readme.txt", "README", ".bashrc", "setup.exe.pdf",
  ]) assert.equal(safeDownloadName(name), true, name);
});

test("the list holds lower-case extensions without dots", () => {
  for (const extension of UNSAFE_DOWNLOAD_EXTENSIONS) assert.match(extension, /^[a-z0-9]+$/);
});
