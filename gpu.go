package main

import (
	"os"
	"strings"
	"sync"
	"time"

	"cupbox/decoder"

	"github.com/egoist/mygo/ui"
)

// The Direct3D 11 device takes the driver 120–190ms to make: longer than
// everything else between double-clicking a file and its first frame put
// together. It is started on its own goroutine the moment main begins, and
// waited for only by what cannot do without it: a video decoded on the GPU.
// Windows draw their first frames in memory (MYGO_GPU=lateGPU) and take the
// device up a moment later, by which time it is usually there.
var gpu struct {
	start sync.Once
	ready chan struct{}
	dev   uintptr
	err   error
	given sync.Once // decoder.SetDevice, on the UI goroutine
	asked bool      // useGPUDevice ran: later opens need not ask again
}

// prewarmGPU starts making the device, once.
func prewarmGPU() {
	gpu.start.Do(func() {
		gpu.ready = make(chan struct{})
		go func() {
			gpu.dev, gpu.err = ui.D3D11Device()
			close(gpu.ready)
			logf_("startup: GPU device made in the background by %v", time.Since(t0))
		}()
	})
}

// useGPUDevice has the decoder decode on the Direct3D 11 device windows
// draw with, so that hardware-decoded pictures stay on the GPU. It waits
// for the device the prewarm is making. The process keeps its reference
// for as long as it lives.
func useGPUDevice() {
	prewarmGPU()
	gpu.asked = true
	gpu.given.Do(func() {
		<-gpu.ready
		if gpu.err != nil {
			logf_("hw: no GPU device to decode on: %v", gpu.err)
			return
		}
		decoder.SetDevice(gpu.dev)
		logf_("startup: GPU device given to the decoder at %v", time.Since(t0))
	})
}

// hwMode reads CUPBOX_HW as the decoder does: "on", "off", or automatic.
func hwMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CUPBOX_HW"))) {
	case "off", "no", "false", "0":
		return "off"
	case "on", "yes", "true", "1":
		return "on"
	}
	return "auto"
}

// deviceHelps reports whether a w×h video wants the device: the automatic
// policy decodes up to 1080p (by pixels) on the CPU, which needs none.
func deviceHelps(w, h int) bool {
	switch hwMode() {
	case "off":
		return false
	case "on":
		return true
	}
	return w*h > 1920*1080
}

// openVideo opens path for playback. The device is waited for only when
// the video wants it: a file is opened on the CPU first, which costs a few
// milliseconds, and opened again on the device when it is larger than
// 1080p. So the common video never waits for the driver.
func openVideo(path string) (*decoder.Decoder, decoder.Info, error) {
	if hwMode() == "on" {
		useGPUDevice()
	}
	dec, info, err := decoder.Open(path)
	if err != nil || dec.HW() || gpu.asked || !deviceHelps(info.Width, info.Height) {
		return dec, info, err
	}
	select {
	case <-gpu.ready:
	default:
		logf_("startup: %dx%d wants the GPU: waiting for the device", info.Width, info.Height)
	}
	useGPUDevice()
	if gpu.err != nil {
		return dec, info, nil
	}
	dec.Close()
	return decoder.Open(path)
}

// drawLate asks windows to draw their first frames in memory and take up
// the GPU a moment later, unless the GPU is asked for outright.
func drawLate() {
	if os.Getenv("MYGO_GPU") == "" {
		os.Setenv("MYGO_GPU", "lateGPU")
	}
}
