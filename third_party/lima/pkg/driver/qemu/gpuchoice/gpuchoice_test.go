// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package gpuchoice

import (
	"os"
	"path/filepath"
	"slices"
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
