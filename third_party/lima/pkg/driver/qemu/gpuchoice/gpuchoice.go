// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

// Package gpuchoice carries a request for host GPU rendering to the QEMU
// driver: a file in the instance directory, written before a start and
// removed for a start without it.
//
// With a request on a Windows host, QEMU gets a virtio-gpu device with one
// output per head and the SDL display in embedded mode: each output's window
// starts hidden and borderless, titled cage-head-<index>, for the desktop
// program to place. The device is virtio-gpu-gl, whose 3D Mesa renders on
// the host GPU (its zink driver on Vulkan, or its D3D12 driver), or for a
// software request the plain 2D device: the guest draws in its own memory
// and SDL only shows the result.
package gpuchoice

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const (
	requestFile = "cage-gpu.json"
	attemptFile = "cage-gpu-attempt.json"
	// MaxHeads is QEMU's limit for virtio-gpu outputs.
	MaxHeads = 16
)

// Request describes the GPU display of one start.
type Request struct {
	// Heads is the number of outputs, 1 to MaxHeads.
	Heads int `json:"heads"`
	// Width and Height are each output's size before the guest sets one.
	Width  int `json:"width"`
	Height int `json:"height"`
	// Adapter names the host GPU Mesa renders on; "" lets Mesa choose.
	Adapter string `json:"adapter,omitempty"`
	// Renderer is Mesa's driver for the 3D device: RendererZink or
	// RendererD3D12 ("" is RendererD3D12).
	Renderer string `json:"renderer,omitempty"`
	// Software asks for the 2D device: no 3D for the guest, no Mesa on
	// the host.
	Software bool `json:"software,omitempty"`
	// Blob gives the zink device host-visible blob memory (BlobHostMem)
	// and has virglrenderer measure how the host maps it, so that the
	// guest gets persistent buffer maps and OpenGL 4.6. Without
	// RendererZink, or with Software, it does nothing.
	Blob bool `json:"blob,omitempty"`
}

// BlobHostMem is the size of the guest's window onto host blob memory. What
// the guest allocates in it is host memory. The window itself counts as
// committed memory of QEMU (patches/qemu/0009) and takes none until a guest
// writes where no blob is.
const BlobHostMem = "1G"

// MeasureMapCacheEnv set to 1 has virglrenderer take the caching type of
// persistent buffer maps from their pages (patches/virglrenderer).
const MeasureMapCacheEnv = "VIRGL_WIN32_MEASURE_MAP_CACHE"

func (r Request) blob() bool {
	return r.Blob && !r.Software && r.Renderer == RendererZink
}

// Mesa's drivers for the 3D device.
const (
	// RendererD3D12 renders through Direct3D 12; it takes the adapter by
	// name.
	RendererD3D12 = "d3d12"
	// RendererZink renders through Vulkan on the first Vulkan device.
	RendererZink = "zink"
)

func (r Request) validate() error {
	if r.Heads < 1 || r.Heads > MaxHeads {
		return fmt.Errorf("GPU heads %d: QEMU accepts 1 to %d", r.Heads, MaxHeads)
	}
	if r.Width < 320 || r.Height < 200 || r.Width > 8192 || r.Height > 8192 {
		return fmt.Errorf("GPU output size %dx%d is outside 320x200 to 8192x8192", r.Width, r.Height)
	}
	return nil
}

func write(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, data, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

// Set makes the next start of the instance in instanceDir use r.
func Set(instanceDir string, r Request) error {
	if err := r.validate(); err != nil {
		return err
	}
	return write(filepath.Join(instanceDir, requestFile), r)
}

// Clear makes the next start run without the GPU display.
func Clear(instanceDir string) error {
	if err := os.Remove(filepath.Join(instanceDir, requestFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Get reads the request for a start. A request that does not validate is
// treated as none.
func Get(instanceDir string) (Request, bool) {
	var r Request
	data, err := os.ReadFile(filepath.Join(instanceDir, requestFile))
	if err != nil || json.Unmarshal(data, &r) != nil || r.validate() != nil {
		return Request{}, false
	}
	return r, true
}

// Attempted records that a start used r; Used reports it.
func Attempted(instanceDir string, r Request) error {
	return write(filepath.Join(instanceDir, attemptFile), r)
}

// Used reports whether a start of the instance in instanceDir since the
// given time had the GPU display.
func Used(instanceDir string, since time.Time) bool {
	info, err := os.Stat(filepath.Join(instanceDir, attemptFile))
	return err == nil && !info.ModTime().Before(since)
}

// Device is the QEMU -device value for r.
func Device(r Request) string {
	device := "virtio-gpu-gl-pci"
	if r.Software {
		device = "virtio-gpu-pci"
	}
	value := fmt.Sprintf("%s,id=cage-gpu,max_outputs=%d,xres=%d,yres=%d", device, r.Heads, r.Width, r.Height)
	if r.blob() {
		value += ",blob=on,hostmem=" + BlobHostMem
	}
	return value
}

// Display is the QEMU -display value for r: SDL with OpenGL for the 3D
// device, without it for the 2D one (SDL then shows each output through its
// own renderer).
func Display(r Request) string {
	if r.Software {
		return "sdl,gl=off,window-close=off"
	}
	return "sdl,gl=core,window-close=off"
}

// Env is what QEMU's environment gains for r: the embedded SDL display and
// per-monitor DPI awareness, so that a window's pixels are the guest's
// pixels, and for the 3D device Mesa's driver (D3D12 on the named adapter;
// zink with the adapter's name as its renderer's, and with blob memory
// virglrenderer's measured caching type).
func Env(r Request) []string {
	env := []string{
		"CAGE_SDL_EMBED=1",
		"SDL_WINDOWS_DPI_AWARENESS=permonitorv2",
		"SDL_VIDEO_MINIMIZE_ON_FOCUS_LOSS=0",
	}
	if r.Software {
		return env
	}
	if r.Renderer == RendererZink {
		env = append(env, "GALLIUM_DRIVER="+RendererZink, "CAGE_SDL_CLOAK=1")
		if r.Adapter != "" {
			// zink's own name carries its Vulkan version and driver, and
			// the guest's driver cuts what passes 63 characters with its
			// "virgl (" prefix: name the card the way D3D12 does.
			env = append(env, "force_gl_renderer="+RendererZink+" ("+r.Adapter+")")
		}
		if r.blob() {
			env = append(env, MeasureMapCacheEnv+"=1")
		}
		return env
	}
	env = append(env, "GALLIUM_DRIVER="+RendererD3D12)
	if r.Adapter != "" {
		env = append(env, "MESA_D3D12_DEFAULT_ADAPTER_NAME="+r.Adapter)
	}
	return env
}
