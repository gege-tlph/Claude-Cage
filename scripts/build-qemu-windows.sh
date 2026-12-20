#!/usr/bin/env bash
set -euo pipefail

# The PowerShell entry point selects the UCRT64 installation. Use its tools
# regardless of the caller's Windows PATH or MSYS2 shell profile.
export MINGW_PREFIX=/ucrt64
export PATH="$MINGW_PREFIX/bin:/usr/bin:$PATH"
unset CDPATH

phase=$1
stage=$(cygpath -u "$2")
source_dir="$stage/source"
build_dir="$stage/build"
export TMPDIR="$stage/tmp"
export TMP="$(cygpath -w "$TMPDIR")"
export TEMP="$TMP"
mkdir -p "$TMPDIR"

# GCC's target-prefixed assembler/linker can pick up a DLL from System32.
# Meson's native Python needs a Windows path to the tools next to the UCRT64 DLLs.
if [[ "$phase" == preflight || "$phase" == virglrenderer || "$phase" == configure ]]; then
    compiler_bin="$(cygpath -m "$MINGW_PREFIX/bin")/"
    export CC="${CC:-${compiler_bin}gcc.exe -B$compiler_bin}"
    export CXX="${CXX:-${compiler_bin}g++.exe -B$compiler_bin}"
    # MSYS2 rewrites environment values that look like POSIX path lists when
    # it starts a native program, which splits "C:/...gcc.exe -BC:/..." at the
    # colons. Pass exactly CC and CXX through unchanged (entries are prefixes
    # of NAME=value, so CCACHE_* stays converted) and keep the caller's entries.
    export MSYS2_ENV_CONV_EXCL="${MSYS2_ENV_CONV_EXCL:+$MSYS2_ENV_CONV_EXCL;}CC=;CXX="
fi

if [[ "$phase" == preflight ]]; then
    # Keep native Windows quoting and backslashes in compiler overrides, and
    # pass Windows paths to both the compiler and the loader.
    "$MINGW_PREFIX/bin/python.exe" - "$(cygpath -m "$TMPDIR")" <<'CAGE_COMPILER_CHECK'
import os
from pathlib import Path
import subprocess
import sys

directory = Path(sys.argv[1])
for variable, suffix in (("CC", "c"), ("CXX", "cpp")):
    source = directory / f"cage-compiler-check.{suffix}"
    executable = directory / f"cage-compiler-check-{suffix}.exe"
    source.write_text("int main(void) { return 0; }\n", encoding="ascii")
    command = os.environ[variable]
    arguments = subprocess.list2cmdline([str(source), "-o", str(executable)])
    for phase, step in (("compile/link", f"{command} {arguments}"), ("run", [str(executable)])):
        try:
            result = subprocess.run(step)
        except (ValueError, OSError) as error:
            print(error, file=sys.stderr)
            sys.exit(f"Preflight: {variable} {phase} could not start.")
        if result.returncode:
            status = result.returncode & 0xFFFFFFFF
            sys.exit(f"Preflight: {variable} {phase} exited with {result.returncode} (0x{status:08X}).")
CAGE_COMPILER_CHECK
    exit
fi

if [[ "$phase" == virglrenderer ]]; then
    # virglrenderer from its pinned source with patches/virglrenderer, built
    # like MSYS2's package (release, no wrap downloads) and installed under
    # the stage: QEMU builds against it and the runtime ships its DLL.
    archive=$(cygpath -u "$3")
    patch_dir=$(cygpath -u "$4")
    pyyaml_archive=$(cygpath -u "$5")
    qemu_archive=$(cygpath -u "$6")
    virgl_source="$stage/virglrenderer-source"
    virgl_build="$stage/virglrenderer-build"
    tools="$stage/virglrenderer-tools"
    mkdir -p "$virgl_source" "$tools"
    tar -xjf "$archive" -C "$virgl_source" --strip-components=1
    for patch_file in "$patch_dir"/*.patch; do
        patch -d "$virgl_source" -p1 < "$patch_file"
    done
    # Build tools, not shipped: Meson from the wheel in QEMU's pinned source
    # tree, and PyYAML's pure-Python module for the format table generator
    # (Meson checks that python3 imports yaml).
    tar -xf "$qemu_archive" -C "$tools" --wildcards --strip-components=3 '*/python/wheels/meson-*.whl'
    wheels=("$tools"/meson-*.whl)
    [[ ${#wheels[@]} == 1 && -f ${wheels[0]} ]] || { echo "QEMU's source has no single Meson wheel under python/wheels." >&2; exit 1; }
    "$MINGW_PREFIX/bin/python.exe" -I -c 'import sys, zipfile; zipfile.ZipFile(sys.argv[1]).extractall(sys.argv[2])' \
        "$(cygpath -m "${wheels[0]}")" "$(cygpath -m "$tools")"
    tar -xzf "$pyyaml_archive" -C "$tools" --wildcards --strip-components=2 '*/lib/yaml'
    printf '%s\n' 'import sys' 'from mesonbuild.mesonmain import main' 'sys.exit(main())' > "$tools/meson.py"
    PYTHONPATH=$(cygpath -w "$tools")
    export PYTHONPATH MSYS2_ENV_CONV_EXCL="${MSYS2_ENV_CONV_EXCL};PYTHONPATH="
    meson=("$MINGW_PREFIX/bin/python.exe" "$(cygpath -m "$tools/meson.py")")
    "${meson[@]}" setup --prefix="$(cygpath -m "$stage/virglrenderer")" --buildtype=release --wrap-mode=nodownload \
        "$(cygpath -m "$virgl_build")" "$(cygpath -m "$virgl_source")" || {
        status=$?
        printf 'virglrenderer configuration failed. Check meson-logs/meson-log.txt under %s.\n' "$(cygpath -w "$virgl_build")" >&2
        exit "$status"
    }
    "${meson[@]}" compile -C "$(cygpath -m "$virgl_build")"
    "${meson[@]}" install -C "$(cygpath -m "$virgl_build")" --no-rebuild --strip
    exit
fi

if [[ "$phase" == configure ]]; then
    # sdl2-compat loads SDL3.dll at run time; the runtime copies imported DLLs
    # only, and the embedded SDL output was built and tested on SDL2 itself.
    if pacman -Qq mingw-w64-ucrt-x86_64-sdl2-compat >/dev/null 2>&1; then
        echo 'QEMU needs mingw-w64-ucrt-x86_64-SDL2, but mingw-w64-ucrt-x86_64-sdl2-compat is installed. Install the SDL2 package pinned as msys2SDL2 in packaging/windows/dependencies.json (pacman -U).' >&2
        exit 1
    fi
    archive=$(cygpath -u "$3")
    keymap_archive=$(cygpath -u "$4")
    patch_dir=$(cygpath -u "$5")
    # Offline Python bootstrap: mkvenv finds pip, setuptools and wheel in the
    # verified wheel directory and the source tree's python/wheels.
    export PIP_NO_INDEX=1 PIP_DISABLE_PIP_VERSION_CHECK=1
    # pip splits this setting on whitespace. Keep the verified cache as one
    # escaped file URI, even when its parent contains spaces or a '#'.
    PIP_FIND_LINKS=$("$MINGW_PREFIX/bin/python.exe" -c 'from pathlib import Path; import sys; print(Path(sys.argv[1]).resolve().as_uri())' "$(cygpath -m "$6")")
    export MSYS2_ENV_CONV_EXCL="${MSYS2_ENV_CONV_EXCL};PIP_FIND_LINKS="
    export PIP_FIND_LINKS
    mkdir -p "$source_dir" "$build_dir"
    # Materialize relative links as native-readable copies without privileges.
    export MSYS=winsymlinks:deepcopy
    tar -xf "$archive" -C "$source_dir" --strip-components=1
    keymap_dir="$source_dir/subprojects/keycodemapdb"
    mkdir -p "$keymap_dir"
    tar -xzf "$keymap_archive" -C "$keymap_dir" --strip-components=1

    for patch_file in "$patch_dir"/*.patch; do
        patch -d "$source_dir" -p1 < "$patch_file"
    done
    # QEMU builds against the virglrenderer of the virglrenderer phase, not
    # MSYS2's package.
    virgl_prefix="$stage/virglrenderer"
    if [[ -d "$virgl_prefix/lib/pkgconfig" ]]; then
        PKG_CONFIG_PATH="$(cygpath -w "$virgl_prefix/lib/pkgconfig")${PKG_CONFIG_PATH:+;$PKG_CONFIG_PATH}"
        export PKG_CONFIG_PATH MSYS2_ENV_CONV_EXCL="${MSYS2_ENV_CONV_EXCL};PKG_CONFIG_PATH="
        found=$("$MINGW_PREFIX/bin/pkg-config.exe" --variable=prefix virglrenderer)
        [[ $(cygpath -m "$found") == "$(cygpath -m "$virgl_prefix")" ]] || { echo "pkg-config finds virglrenderer at $found, not at $(cygpath -m "$virgl_prefix")." >&2; exit 1; }
    fi
    cd "$build_dir"
    # Let configure resolve its source path relative to the build directory.
    # This avoids passing an already converted drive path to a second shell.
    ../source/configure --target-list=x86_64-softmmu --without-default-features \
        --prefix=C:/CageQemu --bindir=. --datadir=share --with-suffix= \
        --extra-cflags=-D_WIN32_WINNT=0x0A00 \
        --enable-whpx --enable-tcg --enable-pixman --enable-slirp --enable-tools \
        --enable-opengl --enable-virglrenderer --enable-sdl \
        --disable-docs --disable-guest-agent --disable-werror \
        --disable-debug-info -Dcage_install_bundle=false || {
        status=$?
        printf 'QEMU configuration failed. Check config.log and meson-logs/meson-log.txt under %s.\n' "$(cygpath -w "$build_dir")" >&2
        exit "$status"
    }
    exit
fi
[[ "$phase" == package ]] || { echo "Unknown QEMU build phase: $phase" >&2; exit 2; }
output_dir=$(cygpath -u "$3")
system_dir=$(cygpath -u "$4")
mkdir -p "$output_dir"
cd "$build_dir"
for binary in qemu-system-x86_64.exe qemu-img.exe; do
    # Newer binutils can fail when asked to strip a PE in place.
    "$MINGW_PREFIX/bin/strip" -o "$output_dir/$binary" "$binary"
done

# Copy the DLL dependency closure from this toolchain, using the same versions
# that were linked into the executables. Windows system DLLs remain system-owned.
# DLLs of the virglrenderer phase come from its prefix and belong to no package.
virgl_bin="$stage/virglrenderer/bin"
pending=("$output_dir"/*.exe)
packages=()
while ((${#pending[@]})); do
    binary=${pending[0]}
    pending=("${pending[@]:1}")
    imports=$("$MINGW_PREFIX/bin/objdump" -p "$binary")
    while read -r dll; do
        [[ -f "$output_dir/$dll" ]] && continue
        if [[ -f "$virgl_bin/$dll" ]]; then
            cp "$virgl_bin/$dll" "$output_dir/$dll"
            pending+=("$output_dir/$dll")
        elif [[ -f "$MINGW_PREFIX/bin/$dll" ]]; then
            cp "$MINGW_PREFIX/bin/$dll" "$output_dir/$dll"
            packages+=("$(pacman -Qqo "$MINGW_PREFIX/bin/$dll")")
            pending+=("$output_dir/$dll")
        elif [[ ! -f "$system_dir/$dll" && ${dll,,} != api-ms-win-* && ${dll,,} != ext-ms-* ]]; then
            echo "Missing QEMU runtime dependency $dll (imported by ${binary##*/}). Install the MSYS2 UCRT64 libraries in docs/windows.md; Meson fallback libraries cannot replace them." >&2
            exit 1
        fi
    done < <(awk '/DLL Name:/ {print $3}' <<<"$imports")
done
pacman -Q > "$output_dir/build-packages.txt"
# Keep the exact source package identity with cached binaries. A later runner
# must not collect the source of whichever library version happens to be installed.
for package in "${packages[@]}"; do
    read -r name version < <(pacman -Q "$package")
    base=$(awk '/^%BASE%$/ {getline; print; exit}' "/var/lib/pacman/local/$name-$version/desc")
    [[ -n "$base" ]] || { echo "Source package identity missing for $package" >&2; exit 1; }
    printf '%s %s\n' "$base" "$version"
done | sort -u > "$output_dir/build-source-packages.txt"
