# Intel Mac 构建与验证

本仓库目前只发布 Windows 安装包，Intel Mac 版需要按本文从源码构建。Intel Mac 上的环境同样是 Debian 13（x86_64），沿用其他平台的工作台；主机最低版本为 macOS 14，并需要可用的硬件虚拟化（`sysctl kern.hv_support` 为 1）。本文说明源码构建、CI 与验收范围。

## 运行方式

Intel Mac 使用随包的 QEMU 和 Hypervisor.framework 硬件虚拟化运行环境，Apple Silicon 继续使用 Virtualization.framework。两者共用 Cage 的账户、工作台、项目共享和网络检查流程。

## 构建独立测试包

需要 Xcode、Go（根模块要求 1.26.10，`tools/tailnet` 要求 1.27.3，均为最低版本）、Node.js、Python 3.11+、Meson、Ninja、pkg-config，以及源码构建所需的 gettext、pixman、libffi。GLib 和 PCRE2 由构建脚本从固定版本源码构建。依赖工具需在 `PATH` 中；Go 工具链的联网下载、离线准备与构建前检查见[上游的 macOS 源码构建说明](https://github.com/Lee-xeo/Claude-Cage/blob/main/.github/CONTRIBUTING.md#macos-源码构建)。

源码目录的完整路径不能含空格或冒号，否则 QEMU 无法配置；构建脚本一开始就会检查并说明。移动或改名源码目录后，PCRE2、GLib 和 QEMU 会自动重新编译，已下载的归档照常复用。

QEMU、GLib、PCRE2 及所用 Homebrew 库的源码归档下载后放在 `_output/intel-runtime/downloads/`。传输中断或 45 秒没有数据时自动重试，SHA-256 核对通过才写入。网络慢时可以先按构建脚本里的文件名（例如 `qemu-11.1.3.tar.xz`、`glib-2.88.3-source.tar.xz`）把归档放进这个目录，核对通过就直接使用。

QEMU 配置阶段（`mkvenv`）除源码归档自带的 `qemu.qmp` 外，还需要 `pip`、`setuptools`、`wheel` 及其运行依赖 `packaging` 四个纯 Python 构建包。`scripts/build-intel-macos-runtime.sh` 已固定这四项的版本与 SHA-256（与 Windows 构建 [dependencies.json](../packaging/windows/dependencies.json) 一致），下载校验后缓存在 `_output/intel-runtime/python-wheels/`，并在调用 QEMU `configure` 时自动设置 `PIP_NO_INDEX=1` 与指向该缓存目录的 `PIP_FIND_LINKS`（以 `file://` URI 传入），不再在配置阶段临时访问 PyPI。这些包仅用于构建，不进入安装包。

若当前网络无法直连 `files.pythonhosted.org` 或需要离线构建，可任选以下方式之一：

- 预先通过可用渠道获取上述四个固定版本 `.whl` 文件并核对 SHA-256，放入 `_output/intel-runtime/python-wheels/` 后再运行构建（脚本会直接复用并校验缓存，不触发下载），或通过 `PIP_FIND_LINKS` 指定本地 wheel 目录。
- 在 `CAGE_BUILD_PYTHON` 指向的独立 Python 环境中先运行 `python -m ensurepip --upgrade`，安装已校验的 `setuptools`、`wheel`、`packaging` 与 QEMU 源码归档中 `python/wheels/qemu_qmp-0.0.6-py3-none-any.whl`，再在构建会话中设置 `PIP_NO_INDEX=1`。

```sh
bash scripts/build-app.sh --intel-macos-test
```

输出 `_output/Cage Intel.app`，可通过 `CAGE_BUILD_OUTPUT` 指定另一个绝对 `.app` 路径。包内包含独立运行时、许可证及所需源码材料，不包含系统盘、账户或代理配置。测试包使用独立的应用标识和 `~/.claude-cage-intel-test` 默认配置目录；更新使用新的测试包。

### QEMU 下游补丁

Intel 运行时在固定的 `qemu-11.1.3.tar.xz` 上应用 `patches/qemu-intel-macos/` 中的补丁（按文件名顺序、`patch -p1 -F 0`），该目录只用于 Intel Mac；Windows 运行时只读取 `patches/qemu/`，Apple Silicon 不带 QEMU。`0001-hvf-unmap-only-mapped-ranges.patch` 修复[上游 #1423](https://github.com/Lee-xeo/Claude-Cage/issues/1423)：HVF 内存监听器按 MemoryRegion 的当前状态判断，对从未映射的 section（非 romd 模式的 ROM 设备、未按页对齐的范围）也调用 `hv_vm_unmap()`；固件 flash 退出 romd 时，`region_del` 解除旧范围后，新范围的 `region_add` 又解除一次，macOS 随即结束 QEMU（`EXC_GUARD`，退出码 137），环境启动不到一秒就失败，重试也一样。QEMU 的 FlatRange 本已记录 `romd_mode`（`flatrange_equal()` 比较它），`region_del` 收到的正是当初 `region_add` 的旧快照，只是 `MemoryRegionSection` 没有携带该位。补丁在 `section_from_flat_range()` 中复制 `romd_mode`，`hvf_set_phys_mem()` 对不映射的 section（非 RAM 且快照不在 romd 模式、未对齐或长度为 0）直接返回；会被映射的 section 保留原有的 map/unmap、权限 flags 与 `assert_hvf_ok()` 检查。

构建脚本把归档摘要与各补丁的 SHA-256 写入 `_output/intel-runtime/source/qemu-11.1.3/.cage-qemu-patches`，并在配置时写入构建目录。补丁集变化时源码树整体重新解压并打补丁（从不在已打补丁的树上重复应用），构建目录与安装前缀一并丢弃后重新配置；CI 缓存键同时包含补丁目录。打包时核对两处标记与随附补丁一致，补丁复制到运行时 `licenses/sources/patches/qemu-intel-macos/` 并记入 `provenance.json`。

PCRE2 只构建静态库（`--disable-shared`），`libpcre2-8.pc` 直接指向 `libpcre2-8.a`，静态链接进私有构建的 GLib 共享库，运行时中不带 `libpcre2` 动态库（[上游 #1673](https://github.com/Lee-xeo/Claude-Cage/issues/1673)：共享的 PCRE2 缺少内部符号 `_pcre2_default_compile_context_8`，`qemu-img` 一启动就中止，首次安装在镜像下载完后失败）。`_output/intel-runtime/dependencies/.cage-pcre2` 记录 PCRE2 版本、配置与构建目录；标记不符、缺少静态库或仍有 `libpcre2-*.dylib` 时，私有依赖前缀与 PCRE2、GLib、QEMU 的构建目录和安装前缀一并丢弃重建，已校验的下载与源码树照常复用。打包时拒绝收入 `libpcre2` 动态库或非私有构建的 GLib，核对改写后的每个非系统依赖都位于 `runtime/lib`，随后按启动器的方式（`runtime/bin` 置于 `PATH` 前端、不设置 `DYLD_*` 变量）在打包好的目录结构中运行随包 `qemu-img --version` 与 `qemu-system-x86_64 --version`，加载错误在构建时即失败。

从安装包重建 Intel 运行时时，将 `Cage.app/Contents/Resources/intel-macos/licenses/sources/` 整个复制到可写目录，完整路径同样不能含空格或冒号。进入该目录后，将随包源码归档放入 `_output/intel-runtime/downloads/` 可复用已下载的文件。准备好上文列出的 Intel Mac 构建依赖后，运行 `bash scripts/build-intel-macos-runtime.sh "$PWD/rebuilt-runtime"`，输出目录须为尚不存在的路径。

受控回归（不使用 Hypervisor.framework，不启动客体）：

```sh
# 固定版本源码：校验 SHA-256 后解压、patch -F 0 打补丁，再用 ${CC:-cc}（可附加 CFLAGS）编译运行
bash scripts/test-intel-hvf-mapping.sh _output/intel-runtime/downloads/qemu-11.1.3.tar.xz
# 或构建已准备好的源码树
bash scripts/test-intel-hvf-mapping.sh _output/intel-runtime/source/qemu-11.1.3
# 源码准备、打包身份与上述回归（CAGE_QEMU_SOURCE 可指向归档或源码树）
node --test scripts/build-intel-macos-runtime.test.mjs
```

回归从已打补丁的源码中原样取出 `struct MemoryRegionSection`、`struct FlatRange`、`section_from_flat_range()` 和 `hvf_set_phys_mem()` 编译，只替换 QEMU 与 Hypervisor.framework 调用：模拟的 `hv_vm_unmap()` 只接受曾映射的范围，`hv_vm_map()` 不接受重叠。按 `address_space_update_topology_pass()` 的顺序以各自 FlatRange 的快照重放 ROMD 切换、覆盖层拆分与合并、未对齐/MMIO/空 section、监听器注册与注销及权限 flags，并确认真实的 hypervisor 错误仍到达 `assert_hvf_ok()`。它验证映射生命周期逻辑，不代表已在 Intel Mac 实机上启动客体。

在 `sysctl kern.hv_support` 为 1 的 Intel Mac 上，可以先只运行固件（不联网、不带磁盘），确认打包的 QEMU 带有修复：

```sh
runtime="_output/Cage Intel.app/Contents/Resources/intel-macos/runtime"
"$runtime/bin/qemu-system-x86_64" -machine q35,accel=hvf -m 512M -nic none -nographic -serial none -monitor none \
  -drive if=pflash,format=raw,readonly=on,file="$runtime/share/qemu/edk2-x86_64-code.fd" -no-reboot & pid=$!
sleep 10; if kill "$pid" 2>/dev/null; then echo 通过; else wait "$pid"; echo "失败：退出码 $?"; fi
```

没有补丁时，在上游报告问题的机器上 QEMU 不到一秒就以 137 退出，`~/Library/Logs/DiagnosticReports/` 中会多出 `qemu-system-x86_64-*.ips`。带同一补丁的上游 0.2.5 已由报告者在 Core i7-8559U、macOS 14.8.4 上确认可以正常启动环境；本仓库的构建还没有在 Intel Mac 实机上验证。

## GitHub Actions 产物

三平台检查在 `macos-15-intel` 上独立运行 Intel 构建，产物名为 `cage-macos-amd64-test`，与 `cage-macos-arm64-test` 并列。Intel 任务使用标准的 `scripts/build-app.sh` 构建完整 `Cage.app`，包含 QEMU/HVF、Linux 启动固件和相应源代码材料；本地独立测试包只是额外的应用标识与配置隔离选项。

上传前执行 Go、工作台、更新和账户检查，核对主程序与运行时的 x86_64 架构，并解压回验签名及可执行权限。GitHub 托管 runner 不启动嵌套虚拟机；环境首次安装和工作台验收仍需 Intel Mac 实机记录。

## 正式发行

本节说的是沿用自上游的发版流程，本仓库还没有用它发布过 Mac 版：发版用的 `cage-lite-release.yml` 只构建 Windows。

发版流程（`release.yml`）在 `macos-15-intel` 上运行 `macos-intel-build.yml` 的 release 任务：从固定版本源码编译 QEMU 运行时（不读取缓存），以同一 Developer ID 证书签名并公证 App 与 DMG，产出 `Cage-<版本>-macos-amd64.dmg`。两个 macOS 安装包随附相同的 Mihomo，对应源码只由 Apple Silicon 任务发布一份。发布前要求 Apple Silicon、Intel、Windows、Linux 四个安装包全部通过校验；发布后官网构建会重新下载两个 DMG，逐个核对签名、公证、版本与架构。

应用内更新按处理器选择安装包：Intel 版只接受 `macos-amd64.dmg`，某个版本没有 Intel 安装包时不会改用 Apple Silicon 安装包。`--intel-macos-test` 测试包使用独立的应用标识，不进入更新通道。

## 验证范围

构建成功不代表工作台验收完成。提交贡献时分别记录以下证据及未验证的平台：

- 环境首次安装、断点继续和冷启动。
- 工作台终端、浏览器、编辑器及项目双向保存、执行、Git 写入和解除共享。
- 外网关闭、代理故障、网络检查和授权门槛。
- 停止、冷启动、磁盘持久性，以及脱离源码目录运行安装包。
- Apple Silicon 编译回归，以及共享代码的 Linux、Windows 检查。

实机验收覆盖的机型与 macOS 版本以发行说明为准；CI 通过不代表所有 Intel Mac 和 macOS 版本都已在实机上验证。
