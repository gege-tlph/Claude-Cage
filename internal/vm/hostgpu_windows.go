//go:build windows

package vm

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iidDXCoreFactory = windows.GUID{Data1: 0x78ee5945, Data2: 0xc36e, Data3: 0x4b13, Data4: [8]byte{0xa6, 0x69, 0x00, 0x5d, 0xd1, 0x1c, 0x0f, 0x06}}
	iidDXCoreAdapter = windows.GUID{Data1: 0xf0db4c7f, Data2: 0xfe5a, Data3: 0x42a2, Data4: [8]byte{0xbd, 0x62, 0xf2, 0xa6, 0xcf, 0x6f, 0xc8, 0x3e}}
	iidIDXGIFactory1 = windows.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	iidID3D12Device  = windows.GUID{Data1: 0x189819f1, Data2: 0x1db6, Data3: 0x4b57, Data4: [8]byte{0xbe, 0x54, 0x18, 0x21, 0x33, 0x9b, 0x85, 0xf7}}
)

const (
	dxgiErrorNotFound          = 0x887A0002
	dxgiAdapterFlagSoftware    = 2
	d3dFeatureLevel11_0        = 0xb000
	vtblRelease                = 2
	vtblFactoryEnumAdapters1   = 12
	vtblAdapterGetDesc1        = 10
	vtblDXCoreGetAdapterByLuid = 4
	vtblDXCoreGetProperty      = 6
	dxcoreIsIntegrated         = 12
	maxAdaptersProbed          = 16
	adapterDescriptionCapacity = 128
)

type dxgiAdapterDesc1 struct {
	Description           [adapterDescriptionCapacity]uint16
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	AdapterLuid           windows.LUID
	Flags                 uint32
}

// comObject is a COM interface pointer's target: its method table first.
type comObject struct{ vtbl *[16]uintptr }

//go:uintptrescapes
func comCall(object *comObject, slot int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(object.vtbl[slot], append([]uintptr{uintptr(unsafe.Pointer(object))}, args...)...)
	return r
}

// adapterIntegrated: whether DXCore reads the adapter as the processor's own
// graphics (Intel, AMD), matched by LUID so that a hybrid laptop's adapters
// stay apart. Intel sells both integrated and discrete Arc GPUs. Unknown
// hardware reads as discrete.
func adapterIntegrated(luid windows.LUID) bool {
	create := windows.NewLazySystemDLL("dxcore.dll").NewProc("DXCoreCreateAdapterFactory")
	if create.Find() != nil {
		return false
	}
	var factory, adapter *comObject
	hr, _, _ := create.Call(uintptr(unsafe.Pointer(&iidDXCoreFactory)), uintptr(unsafe.Pointer(&factory)))
	if int32(hr) < 0 || factory == nil {
		return false
	}
	defer comCall(factory, vtblRelease)
	hr = comCall(factory, vtblDXCoreGetAdapterByLuid, uintptr(unsafe.Pointer(&luid)), uintptr(unsafe.Pointer(&iidDXCoreAdapter)), uintptr(unsafe.Pointer(&adapter)))
	if int32(hr) < 0 || adapter == nil {
		return false
	}
	defer comCall(adapter, vtblRelease)
	var integrated uint8 // DXCoreAdapterProperty::IsIntegrated is a C++ bool.
	hr = comCall(adapter, vtblDXCoreGetProperty, dxcoreIsIntegrated, unsafe.Sizeof(integrated), uintptr(unsafe.Pointer(&integrated)))
	return int32(hr) >= 0 && integrated != 0
}

// ProbeHostGPU returns the first hardware adapter, in DXGI's order (the one
// Mesa's d3d12 driver takes by default), that can create a Direct3D 12
// feature level 11.0 device. Software adapters (WARP, the basic render
// driver) never qualify: OpenGL on them costs more host CPU than the guest's
// own software rendering.
func ProbeHostGPU() (HostGPU, error) {
	dxgi := windows.NewLazySystemDLL("dxgi.dll")
	d3d12 := windows.NewLazySystemDLL("d3d12.dll")
	createFactory := dxgi.NewProc("CreateDXGIFactory1")
	createDevice := d3d12.NewProc("D3D12CreateDevice")
	if err := createFactory.Find(); err != nil {
		return HostGPU{}, fmt.Errorf("dxgi.dll: %w", err)
	}
	if err := createDevice.Find(); err != nil {
		return HostGPU{}, fmt.Errorf("d3d12.dll: %w", err)
	}
	var factory *comObject
	if hr, _, _ := createFactory.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory1)), uintptr(unsafe.Pointer(&factory))); int32(hr) < 0 || factory == nil {
		return HostGPU{}, fmt.Errorf("CreateDXGIFactory1 0x%08X", uint32(hr))
	}
	defer comCall(factory, vtblRelease)
	var skipped []string
	for i := uintptr(0); i < maxAdaptersProbed; i++ {
		var adapter *comObject
		hr := comCall(factory, vtblFactoryEnumAdapters1, i, uintptr(unsafe.Pointer(&adapter)))
		if uint32(hr) == dxgiErrorNotFound {
			break
		}
		if int32(hr) < 0 || adapter == nil {
			return HostGPU{}, fmt.Errorf("IDXGIFactory1::EnumAdapters1(%d) 0x%08X", i, uint32(hr))
		}
		var desc dxgiAdapterDesc1
		hr = comCall(adapter, vtblAdapterGetDesc1, uintptr(unsafe.Pointer(&desc)))
		name := windows.UTF16ToString(desc.Description[:])
		usable := int32(hr) >= 0 && desc.Flags&dxgiAdapterFlagSoftware == 0
		if usable {
			// A null device pointer only asks whether creation would succeed.
			r, _, _ := createDevice.Call(uintptr(unsafe.Pointer(adapter)), d3dFeatureLevel11_0, uintptr(unsafe.Pointer(&iidID3D12Device)), 0)
			usable = int32(r) >= 0
		}
		comCall(adapter, vtblRelease)
		if usable {
			gpu := HostGPU{Name: name, VendorID: desc.VendorID, DedicatedMiB: uint64(desc.DedicatedVideoMemory) >> 20}
			gpu.Integrated = adapterIntegrated(desc.AdapterLuid)
			return gpu, nil
		}
		skipped = append(skipped, name)
	}
	if len(skipped) == 0 {
		return HostGPU{}, errors.New("no display adapter")
	}
	return HostGPU{}, fmt.Errorf("no Direct3D 12 hardware adapter among %q", skipped)
}
