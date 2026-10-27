package ui

import (
	"errors"

	"github.com/egoist/mygo/internal/gpu/d3d11"
	"github.com/egoist/mygo/internal/gpu/d3d11/device"
	"github.com/egoist/mygo/internal/platform"
)

func newGPURenderer(n platform.SurfaceNative) (gpuRenderer, error) {
	if n.HWND == 0 {
		return nil, errors.New("the surface has no window")
	}
	if n.Composed {
		// The window shows its material where the frames are transparent.
		return d3d11.NewComposed(n.HWND)
	}
	return d3d11.New(n.HWND)
}

// D3D11Device returns the Direct3D 11 device windows draw with, made now
// if no window has drawn yet, with a reference the caller releases: the
// device of NewTextureBitmap's textures. It has video support when the
// driver offers it, and its immediate context may be used from several
// threads. It fails without a GPU, where windows draw with Windows'
// software rasterizer.
func D3D11Device() (uintptr, error) {
	dev, ctx, software, err := device.Shared()
	if err != nil {
		return 0, err
	}
	device.Call(ctx, 2) // Release
	if software {
		device.Call(dev, 2)
		return 0, errors.New("the device is Windows' software rasterizer")
	}
	return dev, nil
}
