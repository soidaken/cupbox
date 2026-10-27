//go:build windows

// Package device creates Direct3D 11 devices: the device of package d3d11's
// renderer, and that of the Windows backend, which shows the controls of
// windows with a material through DirectComposition without the renderer.
// It depends on nothing of MyGo, so apps that draw no native UI link none
// of the renderer.
package device

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

var procD3D11CreateDevice = syscall.NewLazyDLL(SystemDir() + `\d3d11.dll`).NewProc("D3D11CreateDevice")

// SystemDir returns the system directory, which system DLLs load from,
// never from the application directory or the search path.
func SystemDir() string {
	buf := make([]uint16, 260)
	n, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || int(n) > len(buf) {
		return `C:\Windows\System32`
	}
	return syscall.UTF16ToString(buf[:n])
}

// New creates a Direct3D 11 device and its immediate context, on the GPU
// or, when there is none, with Windows' software rasterizer (WARP), which
// software reports. The caller releases the device and the context.
func New() (device, context uintptr, software bool, err error) {
	return create(false)
}

// create makes a device as New does; with video, a GPU's is asked for
// video support first (D3D11_CREATE_DEVICE_VIDEO_SUPPORT), which a video
// decoder and the video processor need, and made without it when the
// driver refuses.
func create(video bool) (device, context uintptr, software bool, err error) {
	if err := procD3D11CreateDevice.Find(); err != nil {
		return 0, 0, false, err
	}
	levels := []uint32{0xb000, 0xa100, 0xa000} // 11_0, 10_1, 10_0
	const bgraSupport, videoSupport = 0x20, 0x800
	const hardware, warp = 1, 5
	type attempt struct {
		driver, flags uintptr
	}
	attempts := []attempt{{hardware, bgraSupport}, {warp, bgraSupport}}
	if video {
		attempts = append([]attempt{{hardware, bgraSupport | videoSupport}}, attempts...)
	}
	var hr uintptr
	for _, a := range attempts {
		var level uint32
		hr, _, _ = procD3D11CreateDevice.Call(0, a.driver, 0, a.flags,
			uintptr(unsafe.Pointer(&levels[0])), uintptr(len(levels)), 7,
			uintptr(unsafe.Pointer(&device)), uintptr(unsafe.Pointer(&level)), uintptr(unsafe.Pointer(&context)))
		if int32(uint32(hr)) >= 0 {
			return device, context, a.driver == warp, nil
		}
	}
	return 0, 0, false, fmt.Errorf("d3d11: cannot create a device: %#x", uint32(hr))
}

// The shared device is the one device of the process that renderers draw
// with, made with video support, so that a video decoder can decode into
// textures the renderer samples without copying them: a texture belongs to
// the device that made it.
var shared struct {
	sync.Mutex
	device, context uintptr
	software        bool
}

// ID3D10Multithread, which the immediate context answers to.
var iidID3D10Multithread = [16]byte{0x00, 0x4e, 0x7e, 0x9b, 0x2c, 0x34, 0x06, 0x41, 0xa1, 0x9f, 0x4f, 0x27, 0x04, 0xf6, 0x89, 0xf0}

func ptr(a uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&a)) }

// Call calls method i of a COM object; the pointers passed as uintptr stay
// valid until it returns.
//
//go:uintptrescapes
func Call(obj uintptr, i int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(ptr(obj))
	fn := *(*uintptr)(unsafe.Add(ptr(vtbl), i*int(unsafe.Sizeof(uintptr(0)))))
	var a [16]uintptr
	a[0] = obj
	n := copy(a[1:], args)
	r, _, _ := syscall.SyscallN(fn, a[:n+1]...)
	return r
}

const (
	addRef                    = 1
	release                   = 2
	devGetDeviceRemovedReason = 39
	mtSetMultithreadProtected = 5
)

// Shared returns the process's shared device and its immediate context,
// each with a reference the caller releases, making them on first use and
// again after the device was removed (a driver update or a GPU reset).
// Its immediate context is protected for use from several threads, as a
// decoder's threads use it beside the renderer's.
func Shared() (device, context uintptr, software bool, err error) {
	shared.Lock()
	defer shared.Unlock()
	if shared.device != 0 && int32(uint32(Call(shared.device, devGetDeviceRemovedReason))) < 0 {
		Call(shared.context, release)
		Call(shared.device, release)
		shared.device, shared.context = 0, 0
	}
	if shared.device == 0 {
		d, c, sw, err := create(true)
		if err != nil {
			return 0, 0, false, err
		}
		var mt uintptr
		if int32(uint32(Call(c, 0, uintptr(unsafe.Pointer(&iidID3D10Multithread)), uintptr(unsafe.Pointer(&mt))))) >= 0 {
			Call(mt, mtSetMultithreadProtected, 1)
			Call(mt, release)
		}
		shared.device, shared.context, shared.software = d, c, sw
	}
	Call(shared.device, addRef)
	Call(shared.context, addRef)
	return shared.device, shared.context, shared.software, nil
}
