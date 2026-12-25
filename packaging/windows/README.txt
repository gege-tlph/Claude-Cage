Cage for Windows 10 and Windows 11 (x64)

Install Cage for the current Windows user. On the Shortcuts page, choose a
desktop shortcut and Start menu entries. Both are selected on a fresh install.
Upgrades remember the selection. Open Cage from either selected location.
For a first installation, the default is D:\Cage when D: is a local fixed
drive, or %LOCALAPPDATA%\Programs\Cage otherwise. Upgrades keep the existing
installation folder. You can choose another location in the installer.
No Go, Node.js, .NET SDK, QEMU, OpenSSH or Clash installation is required.
The installer includes the Microsoft WebView2 offline runtime installer.
It also includes Microsoft Windows Console ConPTY (conpty.dll and
OpenConsole.exe under resources/runtime/conpty) so a Windows 10 fullscreen
terminal can receive mouse-wheel reports. Windows 11 keeps the system console
host. The MIT license is in resources/licenses/conpty.
Beside QEMU (resources/runtime/qemu) are Mesa's OpenGL on Direct3D 12
(opengl32.dll, libgallium_wgl.dll, libEGL.dll, libGLESv2.dll; licenses in
resources/licenses/mesa) and
Microsoft's dxil.dll from the DirectX Shader Compiler (license terms in
resources/licenses/dxc), used only by the GPU display.
Python (resources/runtime/python; license in resources/licenses/python) runs
only the environment-import plugin. It is not added to PATH and does not change
a Python you have installed.

Requirements: Windows 10 22H2 (build 19045), Windows 10 Enterprise or IoT
Enterprise LTSC 2021 (build 19044) or Windows 11, Intel/AMD 64-bit
processor with hardware virtualization enabled, and Windows Hypervisor Platform.
Enable Windows Hypervisor Platform in "Turn Windows features on or off", then
restart Windows if Cage reports that the hypervisor is unavailable.
Windows on ARM and 32-bit Windows are not supported by this package.

In Cage, choose an environment data folder before starting the environment if
you want the Linux image, cache and virtual disks on another drive. Configure
your own proxy and start the environment to download the Linux image and tools.
Proxy service and Claude account are not included. Changes to shared projects
affect the original files.

Updates preserve the Cage configuration, virtual disk and project files.
Projects and links inside the installation folder are retained. Modified files
that conflict with the new program, and unrecognized libraries in program load
directories, are kept in Cage-preserved-files inside that folder. Changes made
during installation can also be retained in its late-* subdirectories.
If an installation or update is interrupted, for example by a power cut, open
Cage as usual: it completes or undoes the interrupted installation first and
then starts. Running the installer or the uninstaller does the same. A
.cage-installation.json record and the ns*.tmp folders beside the application
folder belong to this repair; do not delete them before it has finished. If a
file is in use, Cage names it and tries again after you have closed the other
program. If that does not help, "Open Releases Page" in the same window leads to
the installer: install into the folder the window names. Configuration, projects
and environment disks are kept. An interrupted first installation has no shortcut
yet: run the installer again.
Stop the environment and quit Cage before running an installer manually.
In-app updates stop the environment after your confirmation, verify the new
installer and publisher, and restart the application after installation.
If installation fails while the original program is intact, Cage reopens it
without replacing its directory. If the new version cannot become ready, Cage
attempts to restore the previous program and keeps the latest personal files.
Unsigned development builds cannot install automatic updates.
Without a trusted publisher certificate Cage only reports new versions. To
update inside the app from then on, install the full package once and keep
"Trust the Cage lite publisher certificate" checked.

When upgrading from Windows v0.1.7 to a version containing the updater fix,
install the full fixed package manually once. Save work, stop the environment,
and quit Cage, then run the installer under the same Windows user and keep the
existing installation folder. Accounts, configuration, credentials, projects
and environment disks are preserved. After checking the reopened application,
use in-app updates for subsequent versions.

Uninstall using Windows Settings > Apps > Installed apps (Windows 11) or
Apps & features (Windows 10). Uninstall removes application files and shortcuts.
It preserves user data in %USERPROFILE%\.claude-cage and all shared projects.
If personal files remain inside the installation folder, the folder remains
available for a later installation.
Microsoft WebView2 is a shared runtime and is not removed by Cage uninstall.
The publisher certificate "Cage lite" trusted during installation also stays.
To remove it, open certmgr.msc, go to Trusted Root Certification Authorities >
Certificates and delete "Cage lite", or run in PowerShell:
  Remove-Item Cert:\CurrentUser\Root\C907D4C6B1C3806D5BF839C232977ACD79A8C1D5

Getting started: https://github.com/Lee-xeo/Claude-Cage/blob/main/docs/windows.md
Issues: https://github.com/Lee-xeo/Claude-Cage/issues
