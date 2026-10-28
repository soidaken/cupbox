package decoder

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// newVideoDevice makes a Direct3D 11 device with video support, as the
// renderer's shared device is, or skips the test on a machine without one.
func newVideoDevice(t *testing.T) uintptr {
	create := syscall.NewLazyDLL("d3d11.dll").NewProc("D3D11CreateDevice")
	if create.Find() != nil {
		t.Skip("no d3d11.dll")
	}
	var dev, ctx uintptr
	var level uint32
	const hardware, flags = 1, 0x20 | 0x800 // BGRA and video support
	hr, _, _ := create.Call(0, hardware, 0, flags, 0, 0, 7,
		uintptr(unsafe.Pointer(&dev)), uintptr(unsafe.Pointer(&level)), uintptr(unsafe.Pointer(&ctx)))
	if int32(uint32(hr)) < 0 {
		t.Skipf("no GPU device with video support: %#x", uint32(hr))
	}
	// The renderer's immediate context is protected for several threads.
	iid := [16]byte{0x00, 0x4e, 0x7e, 0x9b, 0x2c, 0x34, 0x06, 0x41, 0xa1, 0x9f, 0x4f, 0x27, 0x04, 0xf6, 0x89, 0xf0}
	var mt uintptr
	if int32(uint32(comCall(ctx, 0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&mt))))) >= 0 {
		comCall(mt, 5, 1) // SetMultithreadProtected
		comCall(mt, 2)    // Release
	}
	comCall(ctx, 2)
	return dev
}

func comPtr(a uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&a)) }

//go:uintptrescapes
func comCall(obj uintptr, i int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(comPtr(obj))
	fn := *(*uintptr)(unsafe.Add(comPtr(vtbl), i*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

// The device the decoder decodes on is chosen once per process, so the
// zero-copy tests run in a process of their own, given the device first.
func TestZeroCopy(t *testing.T) {
	if os.Getenv("CUPBOX_ZERO_COPY_CHILD") == "1" {
		t.Skip("run by TestZeroCopyChild")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestZeroCopy(Fallback)?Child$", "-test.v")
	// The fixtures are 1080p and smaller, which the automatic path leaves
	// to the CPU: the device is asked for by hand.
	cmd.Env = append(os.Environ(), "CUPBOX_ZERO_COPY_CHILD=1", "CUPBOX_HW=on")
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatal(err)
	}
}

func TestZeroCopyChild(t *testing.T) {
	if os.Getenv("CUPBOX_ZERO_COPY_CHILD") != "1" {
		t.Skip("run by TestZeroCopy")
	}
	SetDevice(newVideoDevice(t))
	for _, name := range []string{"h264_aac.mp4", "hevc.mp4", "h264_1080.mp4"} {
		t.Run(name, func(t *testing.T) {
			cpu := cpuFrames(t, name, 5)
			d, info, err := Open(fixture(t, name))
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if !d.GPU() {
				t.Skipf("%s does not stay on this GPU (HW=%q)", name, info.HW)
			}
			if d.Texture() == 0 {
				t.Fatal("no texture")
			}
			for i := 0; i < len(cpu); i++ {
				f, err := d.Next()
				if errors.Is(err, ErrEOF) {
					break
				}
				if err != nil {
					t.Fatalf("frame %d: %v", i, err)
				}
				if f.RGBA != nil {
					t.Fatalf("frame %d carries RGBA on the GPU", i)
				}
				if f.PTS != cpu[i].pts {
					t.Fatalf("frame %d at %v, on the CPU at %v", i, f.PTS, cpu[i].pts)
				}
				if err := d.Show(f); err != nil {
					t.Fatalf("frame %d: %v", i, err)
				}
				got, err := d.Snapshot()
				if err != nil {
					t.Fatal(err)
				}
				// Both convert with the same matrix and range; the GPU
				// interpolates chroma and rounds its own way, so the
				// pictures agree closely, not to the bit. The small
				// fixtures' hard color edges make the most of that: about
				// 4 at 320x180, where each is 2.4-2.9 from ffmpeg's most
				// accurate conversion, and 1.5 at 1080p.
				if diff := meanDiff(got, cpu[i].rgba); diff > 5 {
					t.Fatalf("frame %d differs from the CPU's by %.2f on average", i, diff)
				} else if i == 0 {
					t.Logf("%dx%d: mean difference from the CPU %.2f", info.Width, info.Height, diff)
				}
			}
		})
	}
}

// A device that stops drawing mid-file hands the stream to the CPU, which
// goes on from the frame shown, with its pixels in memory again.
func TestZeroCopyFallbackChild(t *testing.T) {
	if os.Getenv("CUPBOX_ZERO_COPY_CHILD") != "1" {
		t.Skip("run by TestZeroCopy")
	}
	SetDevice(newVideoDevice(t))
	d, info, err := Open(fixture(t, "h264_aac.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if !d.GPU() {
		t.Skip("this stream does not stay on this GPU")
	}
	var last time.Duration
	for i := 0; i < 5; i++ {
		f, err := d.Next()
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Show(f); err != nil {
			t.Fatal(err)
		}
		last = f.PTS
	}
	if err := d.switchCPU(); err != nil {
		t.Fatal(err)
	}
	if d.GPU() || d.HW() {
		t.Fatal("still on the device after switching")
	}
	for i := 0; i < 5; i++ {
		f, err := d.Next()
		if err != nil {
			t.Fatalf("frame %d after the switch: %v", i, err)
		}
		if len(f.RGBA) != info.Width*info.Height*4 {
			t.Fatalf("frame %d after the switch: %d bytes", i, len(f.RGBA))
		}
		if f.PTS < last {
			t.Fatalf("frame %d went back to %v from %v", i, f.PTS, last)
		}
		if err := d.Show(f); err != nil {
			t.Fatal(err)
		}
		last = f.PTS
	}
	if pix, err := d.Snapshot(); err != nil || len(pix) != info.Width*info.Height*4 {
		t.Fatalf("snapshot after the switch: %d bytes, %v", len(pix), err)
	}
}

type cpuFrame struct {
	pts  time.Duration
	rgba []byte
}

// cpuFrames decodes the first n frames of name on the CPU.
func cpuFrames(t *testing.T, name string, n int) []cpuFrame {
	t.Helper()
	defer os.Setenv("CUPBOX_HW", os.Getenv("CUPBOX_HW"))
	os.Setenv("CUPBOX_HW", "off")
	d, _, err := Open(fixture(t, name))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var out []cpuFrame
	for i := 0; i < n; i++ {
		f, err := d.Next()
		if err != nil {
			break
		}
		if err := d.Show(f); err != nil {
			t.Fatal(err)
		}
		out = append(out, cpuFrame{f.PTS, append([]byte(nil), f.RGBA...)})
	}
	return out
}

func meanDiff(a, b []byte) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 255
	}
	var sum int64
	for i := range a {
		if i%4 == 3 {
			continue
		}
		d := int64(a[i]) - int64(b[i])
		if d < 0 {
			d = -d
		}
		sum += d
	}
	return float64(sum) / float64(len(a)/4*3)
}
