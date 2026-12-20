// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package gpuchoice

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRequestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if _, ok := Get(dir); ok {
		t.Fatal("a request without a file")
	}
	r := Request{Heads: 4, Width: 1600, Height: 1000, Adapter: "NVIDIA GeForce RTX 4070 Laptop GPU"}
	if err := Set(dir, r); err != nil {
		t.Fatal(err)
	}
	got, ok := Get(dir)
	if !ok || got != r {
		t.Fatalf("Get = %+v, %v", got, ok)
	}
	if err := Clear(dir); err != nil {
		t.Fatal(err)
	}
	if _, ok := Get(dir); ok {
		t.Fatal("request survived Clear")
	}
	if err := Clear(dir); err != nil {
		t.Fatalf("second Clear: %v", err)
	}
}

func TestCrashes(t *testing.T) {
	blob := Request{Heads: 8, Width: 1280, Height: 800, Renderer: RendererZink, Blob: true, Host: "GPU A|windows 1"}
	plain, software, d3d12 := blob, blob, blob
	plain.Blob, software.Software, d3d12.Renderer = false, true, RendererD3D12
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, c := range []struct {
		name    string
		request Request
		code    uint32
		want    bool
	}{
		{"failed assertion or abort()", blob, 0xc0000409, true},
		{"access violation", blob, 0xc0000005, true},
		{"breakpoint", blob, 0x80000003, true},
		{"abort() of the older C runtime", blob, 3, true},
		{"the guest powered off", blob, 0, false},
		{"an error QEMU names, or a forced stop", blob, 1, false},
		{"a forced stop from PowerShell", blob, 0xffffffff, false},
		{"the Windows session ends", blob, 0xc000013a, false},
		{"the Windows session has ended", blob, 0xc0000142, false},
		{"crash without blob memory", plain, 0xc0000409, false},
		{"crash of the software display", software, 0xc0000409, false},
		{"crash of the D3D12 display", d3d12, 0xc0000409, false},
	} {
		dir := t.TempDir()
		if err := RecordCrash(dir, c.request, c.code, at); err != nil {
			t.Fatal(err)
		}
		crash, ok := LastCrash(dir)
		if ok != c.want || ok && crash != (Crash{Request: blob, Code: c.code, Time: at}) {
			t.Errorf("%s: %+v, %v", c.name, crash, ok)
		}
		for range 2 {
			if err := ForgetCrash(dir); err != nil {
				t.Fatal(err)
			}
		}
		if _, ok := LastCrash(dir); ok {
			t.Errorf("%s: kept after ForgetCrash", c.name)
		}
	}
}

func TestInvalidRequests(t *testing.T) {
	dir := t.TempDir()
	for _, r := range []Request{{Heads: 0, Width: 800, Height: 600}, {Heads: 17, Width: 800, Height: 600}, {Heads: 1, Width: 100, Height: 600}, {Heads: 1, Width: 800, Height: 9000}} {
		if err := Set(dir, r); err == nil {
			t.Fatalf("Set accepted %+v", r)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, requestFile), []byte(`{"heads":40,"width":800,"height":600}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := Get(dir); ok {
		t.Fatal("Get accepted a request with 40 heads")
	}
}

func TestDeviceAndEnv(t *testing.T) {
	r := Request{Heads: 3, Width: 1280, Height: 800}
	if got := Device(r); got != "virtio-gpu-gl-pci,id=cage-gpu,max_outputs=3,xres=1280,yres=800" {
		t.Fatal(got)
	}
	if env := Env(r); slices.Contains(env, "CAGE_SDL_CLOAK=1") || !slices.Contains(env, "GALLIUM_DRIVER=d3d12") || !slices.Contains(env, "CAGE_SDL_EMBED=1") || slices.ContainsFunc(env, func(e string) bool { return len(e) > 31 && e[:31] == "MESA_D3D12_DEFAULT_ADAPTER_NAME" }) {
		t.Fatal(env)
	}
	if got := Display(r); got != "sdl,gl=core,window-close=off" {
		t.Fatal(got)
	}
	r.Adapter = "GPU A"
	if env := Env(r); !slices.Contains(env, "MESA_D3D12_DEFAULT_ADAPTER_NAME=GPU A") {
		t.Fatal(env)
	}
}

func TestZinkRenderer(t *testing.T) {
	r := Request{Heads: 8, Width: 1280, Height: 800, Adapter: "GPU A", Renderer: RendererZink}
	if got := Device(r); got != "virtio-gpu-gl-pci,id=cage-gpu,max_outputs=8,xres=1280,yres=800" {
		t.Fatal(got)
	}
	if got := Display(r); got != "sdl,gl=core,window-close=off" {
		t.Fatal(got)
	}
	env := Env(r)
	if !slices.Contains(env, "CAGE_SDL_CLOAK=1") || !slices.Contains(env, "GALLIUM_DRIVER=zink") || !slices.Contains(env, "CAGE_SDL_EMBED=1") || slices.Contains(env, "GALLIUM_DRIVER=d3d12") ||
		!slices.Contains(env, "force_gl_renderer=zink (GPU A)") ||
		slices.ContainsFunc(env, func(e string) bool { return len(e) > 4 && e[:4] == "MESA" }) {
		t.Fatal(env)
	}
	dir := t.TempDir()
	if err := Set(dir, r); err != nil {
		t.Fatal(err)
	}
	if got, ok := Get(dir); !ok || got != r {
		t.Fatalf("Get = %+v, %v", got, ok)
	}
}

func TestSoftwareDevice(t *testing.T) {
	r := Request{Heads: 8, Width: 1280, Height: 800, Software: true}
	if got := Device(r); got != "virtio-gpu-pci,id=cage-gpu,max_outputs=8,xres=1280,yres=800" {
		t.Fatal(got)
	}
	if got := Display(r); got != "sdl,gl=off,window-close=off" {
		t.Fatal(got)
	}
	r.Adapter = "GPU A"
	env := Env(r)
	if !slices.Contains(env, "CAGE_SDL_EMBED=1") || slices.ContainsFunc(env, func(e string) bool { return len(e) > 7 && (e[:7] == "GALLIUM" || e[:4] == "MESA") }) {
		t.Fatal(env)
	}
	dir := t.TempDir()
	if err := Set(dir, r); err != nil {
		t.Fatal(err)
	}
	if got, ok := Get(dir); !ok || got != r {
		t.Fatalf("Get = %+v, %v", got, ok)
	}
}

func TestUsed(t *testing.T) {
	dir := t.TempDir()
	before := time.Now().Add(-time.Second)
	if Used(dir, before) {
		t.Fatal("used without an attempt")
	}
	if err := Attempted(dir, Request{Heads: 1, Width: 800, Height: 600}); err != nil {
		t.Fatal(err)
	}
	if !Used(dir, before) {
		t.Fatal("attempt not seen")
	}
	if Used(dir, time.Now().Add(time.Hour)) {
		t.Fatal("an older attempt counted")
	}
}

// Without Blob every request gives the device, display, environment and
// request file it gave before Blob existed.
func TestBlobOff(t *testing.T) {
	for _, c := range []struct {
		r      Request
		device string
	}{
		{Request{Heads: 8, Width: 1280, Height: 800, Adapter: "GPU A", Renderer: RendererZink}, "virtio-gpu-gl-pci,id=cage-gpu,max_outputs=8,xres=1280,yres=800"},
		{Request{Heads: 8, Width: 1280, Height: 800, Adapter: "GPU A"}, "virtio-gpu-gl-pci,id=cage-gpu,max_outputs=8,xres=1280,yres=800"},
		{Request{Heads: 8, Width: 1280, Height: 800, Software: true}, "virtio-gpu-pci,id=cage-gpu,max_outputs=8,xres=1280,yres=800"},
	} {
		if got := Device(c.r); got != c.device {
			t.Fatalf("Device(%+v) = %q", c.r, got)
		}
		if env := Env(c.r); slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, MeasureMapCacheEnv) }) {
			t.Fatalf("Env(%+v) = %v", c.r, env)
		}
		dir := t.TempDir()
		if err := Set(dir, c.r); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, requestFile))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "blob") {
			t.Fatalf("request file %s", data)
		}
	}
}

func TestBlob(t *testing.T) {
	r := Request{Heads: 8, Width: 1280, Height: 800, Adapter: "GPU A", Renderer: RendererZink, Blob: true}
	if got := Device(r); got != "virtio-gpu-gl-pci,id=cage-gpu,max_outputs=8,xres=1280,yres=800,blob=on,hostmem=1024M" {
		t.Fatal(got)
	}
	if got := Display(r); got != "sdl,gl=core,window-close=off" {
		t.Fatal(got)
	}
	plain := r
	plain.Blob = false
	if env := Env(r); !slices.Equal(env, append(Env(plain), "VIRGL_WIN32_MEASURE_MAP_CACHE=1")) {
		t.Fatal(env)
	}
	dir := t.TempDir()
	if err := Set(dir, r); err != nil {
		t.Fatal(err)
	}
	if got, ok := Get(dir); !ok || got != r {
		t.Fatalf("Get = %+v, %v", got, ok)
	}
	// Blob is zink's alone: D3D12 and the 2D device ignore it.
	for _, other := range []Request{
		{Heads: 8, Width: 1280, Height: 800, Adapter: "GPU A", Blob: true},
		{Heads: 8, Width: 1280, Height: 800, Adapter: "GPU A", Renderer: RendererD3D12, Blob: true},
		{Heads: 8, Width: 1280, Height: 800, Software: true, Blob: true},
		{Heads: 8, Width: 1280, Height: 800, Renderer: RendererZink, Software: true, Blob: true},
	} {
		without := other
		without.Blob = false
		if Device(other) != Device(without) || !slices.Equal(Env(other), Env(without)) {
			t.Fatalf("%+v: %q %v", other, Device(other), Env(other))
		}
	}
}
