// Cupbox: a video player with no chrome, no buttons, and nothing but the
// picture.
package main

import (
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"cupbox/decoder"

	"github.com/disintegration/imaging"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/ui"
)

const (
	barHeight     = 32
	overlayHeight = 112
	emptyW        = 960
	emptyH        = 640
	dragSlop      = 4                       // pixels a press may wander before it moves the window
	moveSlop      = 5                       // pixels the pointer must travel to count as activity
	hideAfter     = 2 * time.Second         // how long the overlay stays after the pointer rests
	stepHoldDelay = 400 * time.Millisecond  // a held A or D waits this long before scrubbing
	stepHoldSlow  = 150 * time.Millisecond  // then a step this often: about seven a second
	stepHoldFast  = 40 * time.Millisecond   // quickening to this: twenty-five a second
	stepHoldRamp  = 2500 * time.Millisecond // over this much holding
	stepScanMax   = time.Second             // furthest one held step moves the picture
	endingBlur    = 30                      // ending background strength on our 0–100 scale

	// audioStartGrace is how long the picture waits for the sound before
	// running on its own clock. Opening a cold output device — WASAPI
	// waking a Bluetooth headset, the audio service starting — can take
	// seconds, and a still picture is worse than a silent start.
	audioStartGrace = 600 * time.Millisecond
)

// iconPNG is the window icon: the same picture the executable carries, so
// the taskbar shows it in development too.
//
//go:embed assets/icon-256.png
var iconPNG []byte

var t0 = time.Now()

func main() {
	// The installer runs the player with this once, so that Windows and any
	// antivirus load and check the executable while the installer is still
	// showing progress. Loading it already does that: the FFmpeg DLLs are
	// imports, loaded before main. Nothing else happens.
	for _, arg := range os.Args[1:] {
		if arg == "--warmup" {
			return
		}
	}
	entered := time.Now()
	// The device takes longest of anything before the first frame, and
	// nothing needs it at once: it is made beside the rest.
	prewarmGPU()
	logf_("startup: main entered at %s; main-package globals=%v", entered.Format(time.RFC3339Nano), entered.Sub(t0))
	logStartupProcess(entered)
	setPath := settingsPath()
	p := newPlayer(loadSettings(setPath))
	winW, winH := emptyW, emptyH
	if len(os.Args) < 2 {
		p.empty = true
		drawLate()
	} else if ph, err := openPhoto(os.Args[1]); err == nil {
		// A picture: no decoder, no sound. Its first frames draw in memory
		// and the GPU takes over a moment later, so that it is on screen
		// at once; MYGO_GPU=1 asks for the GPU from the first frame.
		if os.Getenv("MYGO_GPU") == "1" {
			useGPUDevice()
		}
		drawLate()
		logf_("startup: picture %s %dx%d at %v", os.Args[1], ph.w, ph.h, time.Since(t0))
		p.photo, p.sourcePath = ph, os.Args[1]
		p.bar, p.idle, p.nudgeUntil = 1, time.Now(), time.Now().Add(photoNudge)
		p.cache.put(ph)
	} else if !errors.Is(err, errNotImage) {
		fail(err.Error())
	} else {
		path := os.Args[1]
		decoder.Note = func(s string) { logf_("hw: %s", s) }
		logf_("startup: opening video %q", path)
		dec, info, err := openVideo(path)
		logf_("startup: video open at %v", time.Since(t0))
		if errors.Is(err, decoder.ErrNoVideo) || (err == nil && (info.Width == 0 || info.Height == 0)) {
			// An audio file, or anything else without a picture: Cupbox
			// plays pictures only, and says nothing.
			exit(0)
		}
		if err != nil {
			fail(err.Error())
		}
		if !dec.GPU() {
			// Pictures from the CPU draw in memory too, until the GPU is
			// there: a window needs no device to show its first frame.
			drawLate()
		}
		p.dec, p.info, p.sourcePath = dec, info, path
		p.newPicture()
		logf_("startup: decoding first picture")

		// Decode the first frame before the window exists: it shows the
		// picture the moment it appears, and the cost is paid while the
		// window is made.
		if f, err := dec.Next(); err != nil {
			fail("cannot decode: " + err.Error())
		} else {
			p.shownPTS, p.firstPTS = f.PTS, f.PTS
			p.show(f)
		}
		logf_("startup: first picture decoded at %v", time.Since(t0))

		logf_("startup: loading subtitles")
		p.subs = loadSubtitles(path)
		p.subStyle = parseASSHeader(dec.SubtitleHeader())
		p.subW, p.subH = dec.SubtitleSize()
		p.embedded = append(p.embedded, dec.Subtitles()...)
		logf_("startup: subtitles ready at %v", time.Since(t0))

		// Audio is the clock: the picture follows what is heard.
		logf_("startup: opening audio stream")
		if ad, err := decoder.OpenAudio(path); err == nil {
			logf_("startup: audio open at %v", time.Since(t0))
			p.ad = ad
			logf_("startup: creating audio player")
			p.ap = audio.NewPlayer(ad)
			p.applyVolume()
			logf_("startup: starting audio player")
			p.ap.Play()
			logf_("startup: audio Play returned at %v (device opens asynchronously)", time.Since(t0))
		} else {
			logf_("no audio: %v", err)
		}
		winW, winH = info.Width, info.Height
	}

	logf_("startup: decoding icon")
	if bmp, err := ui.DecodeBitmap(iconPNG); err == nil {
		p.iconBmp = bmp
	}
	logf_("startup: icon ready at %v", time.Since(t0))

	mygo.App.WhenReady(func() {
		logf_("startup: app ready at %v", time.Since(t0))
		logf_("startup: calculating window position")
		w, h := winW, winH
		if p.dec != nil {
			w, h = fitToScreen(p.info.Width, p.info.Height)
		}
		if p.photo != nil {
			w, h = photoWindowSize()
		}
		x, y := cascadePosition(w, h)
		logf_("place %dx%d at %d,%d", w, h, x, y)
		logf_("startup: creating window %dx%d", w, h)
		title := "Cupbox"
		if !p.empty {
			title = windowTitle(p.sourcePath)
		}
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:          title,
			Width:          w,
			Height:         h,
			X:              x,
			Y:              y,
			UseContentSize: true,
			Frameless:      true,
			DisableResize:  true,
			Content:        ui.View(p.view),
		})
		setDwm(win.NativeHandle(), dwmcpRound, dwmColorNone)
		logf_("startup: window created at %v", time.Since(t0))
		logf_("startup: setting window icon")
		if err := win.SetIcon(iconPNG); err != nil {
			logf_("window icon: %v", err)
		}
		logf_("startup: window icon ready at %v", time.Since(t0))
		// The window is shown before it has painted: ask for the first
		// frame now, or the picture waits for some other reason to redraw.
		win.Invalidate()
		win.OnFileDrop(func(e *mygo.FileDropEvent) {
			if len(e.Paths) > 0 {
				p.requestOpen(e.Paths[0])
			}
		})
	})
	logf_("startup: entering application loop")
	if err := mygo.App.Run(); err != nil {
		fail(err.Error())
	}
	if err := saveSettings(setPath, p.settings()); err != nil {
		logf_("settings: %v", err)
	}
	flushLog()
}

// newPlayer is a player with nothing open, set as the user left it.
func newPlayer(s settings) *player {
	return &player{volume: s.Volume, muted: s.Muted, loop: s.Loop, in: newInput(), cache: newPhotoCache()}
}

// settings is what the player keeps for the next window.
func (p *player) settings() settings {
	return settings{Volume: p.volume, Muted: p.muted, Loop: p.loop}
}

func fail(msg string) {
	logf_("fatal: %s", msg)
	alert(msg)
	exit(1)
}

// alert shows a one-line message in a native box: a windowed program has
// nowhere else to say what went wrong.
func alert(msg string) {
	text, _ := syscall.UTF16PtrFromString(msg)
	title, _ := syscall.UTF16PtrFromString("Cupbox")
	const mbIconError, mbSetForeground, mbTopMost = 0x10, 0x10000, 0x40000
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)),
		mbIconError|mbSetForeground|mbTopMost)
}

func fitToScreen(w, h int) (int, int) {
	ds := mygo.Screen.Displays()
	if len(ds) == 0 {
		return w, h
	}
	d := ds[0]
	scale := d.ScaleFactor
	if scale <= 0 {
		scale = 1
	}
	maxW := int(float64(d.WorkArea.Width) / scale * 0.9)
	maxH := int(float64(d.WorkArea.Height) / scale * 0.9)
	if w <= maxW && h <= maxH {
		return w, h
	}
	r := min(float64(maxW)/float64(w), float64(maxH)/float64(h))
	return int(float64(w) * r), int(float64(h) * r)
}

// Win32 window control: dragging, fullscreen on the current monitor, and
// asking which monitor that is.
var (
	user32                   = syscall.NewLazyDLL("user32.dll")
	procSetWindowPos         = user32.NewProc("SetWindowPos")
	procGetCursorPos         = user32.NewProc("GetCursorPos")
	procScreenToClient       = user32.NewProc("ScreenToClient")
	procClientToScreen       = user32.NewProc("ClientToScreen")
	procGetClientRect        = user32.NewProc("GetClientRect")
	procWindowFromPoint      = user32.NewProc("WindowFromPoint")
	procGetAncestor          = user32.NewProc("GetAncestor")
	procGetWindowRect        = user32.NewProc("GetWindowRect")
	procMonitorFromWin       = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW      = user32.NewProc("GetMonitorInfoW")
	procGetWindowLong        = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLong        = user32.NewProc("SetWindowLongPtrW")
	procForeground           = user32.NewProc("GetForegroundWindow")
	procWindowThread         = user32.NewProc("GetWindowThreadProcessId")
	procAttachInput          = user32.NewProc("AttachThreadInput")
	procBringToTop           = user32.NewProc("BringWindowToTop")
	procSetForeground        = user32.NewProc("SetForegroundWindow")
	procSetFocus             = user32.NewProc("SetFocus")
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procCurrentThread        = kernel32.NewProc("GetCurrentThreadId")
	procOpenProcess          = kernel32.NewProc("OpenProcess")
	procQueryImageName       = kernel32.NewProc("QueryFullProcessImageNameW")
	procCloseHandle          = kernel32.NewProc("CloseHandle")
	procGetProcessTimes      = kernel32.NewProc("GetProcessTimes")
	procSystemParametersInfo = user32.NewProc("SystemParametersInfoW")
	procEnumWindows          = user32.NewProc("EnumWindows")
	procMessageBoxW          = user32.NewProc("MessageBoxW")
	dwmapi                   = syscall.NewLazyDLL("dwmapi.dll")
	procDwmSetAttribute      = dwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	swpNoMove       = 0x0002
	swpNoSize       = 0x0001
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpShowWindow   = 0x0040
	hwndTop         = ^uintptr(0) // (HWND)-1
	hwndNotTop      = ^uintptr(1) // (HWND)-2
	swpFrameChanged = 0x0020

	gwlStyle     = -16
	wsCaption    = 0x00C00000
	wsThickFrame = 0x00040000

	dwmwaCornerPreference = 33
	dwmwaBorderColor      = 34
	dwmcpDoNotRound       = 1
	dwmcpRound            = 2
	dwmColorNone          = 0xFFFFFFFE
)

type point struct{ X, Y int32 }
type rect struct{ Left, Top, Right, Bottom int32 }

type monitorInfo struct {
	cbSize    uint32
	rcMonitor rect
	rcWork    rect
	dwFlags   uint32
}

func cursorPos() (point, bool) {
	var p point
	r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return p, r != 0
}

func windowRect(hwnd uintptr) (rect, bool) {
	var r rect
	ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r, ok != 0
}

func setWindowPos(hwnd, after uintptr, x, y, cx, cy int32, flags uint32) {
	procSetWindowPos.Call(hwnd, after, uintptr(x), uintptr(y), uintptr(cx), uintptr(cy), uintptr(flags))
}

func setWindowLong(hwnd uintptr, index int, value uintptr) {
	procSetWindowLong.Call(hwnd, uintptr(index), value)
}

// monitorOf returns the monitor a window is on.
func monitorOf(hwnd uintptr) (rect, bool) {
	mi, ok := monitorInfoOf(hwnd)
	return mi.rcMonitor, ok
}

// workAreaOf returns the area of the window's monitor without the taskbar.
func workAreaOf(hwnd uintptr) (rect, bool) {
	mi, ok := monitorInfoOf(hwnd)
	return mi.rcWork, ok
}

func monitorInfoOf(hwnd uintptr) (monitorInfo, bool) {
	m, _, _ := procMonitorFromWin.Call(hwnd, 2 /* MONITOR_DEFAULTTONEAREST */)
	if m == 0 {
		return monitorInfo{}, false
	}
	mi := monitorInfo{cbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
	ok, _, _ := procGetMonitorInfoW.Call(m, uintptr(unsafe.Pointer(&mi)))
	return mi, ok != 0
}

type player struct {
	empty      bool
	sourcePath string // retained after playback ends so Space can replay it

	dec      *decoder.Decoder
	info     decoder.Info
	img      *image.RGBA // the frame shown, when the CPU decodes
	bm       *ui.Bitmap  // the picture shown: cpuBm or gpuBm
	cpuBm    *ui.Bitmap  // shows img
	gpuBm    *ui.Bitmap  // shows the decoder's texture, when the pictures stay on the GPU
	endingBM *ui.Bitmap  // cached blurred last frame, only used on the ending screen

	ad   *decoder.Audio
	ap   *audio.Player
	win  *mygo.Window
	subs *subtitles // a sidecar .srt next to the video

	// A picture on screen: its own zoom and offset, and a GIF's clock.
	photo      *photo
	zoom       float32
	zoomTarget float32
	zoomX      float32 // the picture point under this window position stays put
	zoomY      float32
	zoomU      float64
	zoomV      float64
	zoomAt     time.Time
	zoomFlash  time.Time
	panX       float32
	panY       float32
	panning    bool
	panBX      float32
	panBY      float32
	panTX      float32
	panTY      float32
	photoTimer *time.Timer
	nudgeUntil time.Time // a picture was just opened: keep painting a moment
	photoRot   int       // quarter turns clockwise the picture is shown at (R)
	cache      *photoCache

	// The folder of the file on screen, for the arrows and page keys:
	// list is in use, listed came in from a goroutine (under mu).
	list       *folderList
	listed     *folderList
	navHeld    bool
	navKeyDown ui.Key
	navAt      time.Time

	// What the overlay says besides itself.
	toastText string
	toastAt   time.Time
	help      bool // the list of keys is shown (F1)
	topmost   bool // the window stays above others (T)

	embedded   []decoder.SubtitleEvent // the file's own subtitle track
	subStyle   assStyle
	subW, subH int        // the canvas picture subtitles are laid out on
	subBmp     *ui.Bitmap // the picture subtitle being shown
	subBmpAt   string

	stepping        bool // paused by a frame step: the frame count shows
	pending         *decoder.Frame
	shownPTS        time.Duration // timestamp of the frame actually on screen
	firstPTS        time.Duration // the file's own zero: its first picture
	eof             bool
	paused          bool
	base            time.Duration
	started         time.Time
	ready           bool
	shown           int
	dropped         int
	clockLogged     bool
	motionLogged    bool
	clockWaitLogged bool
	lateAudio       bool // the picture runs on its own clock: the sound was slow to start

	volume float64
	muted  bool
	// overlay
	bar           float32
	loop          bool // play the file again when it reaches the end
	idle          time.Time
	dragging      bool
	overBar       bool
	overUI        bool
	pointerInside bool
	wasOver       bool
	anchorX       float32
	anchorY       float32
	volAt         time.Time
	overlayAt     time.Time
	iconBmp       *ui.Bitmap
	lastTap       time.Time
	keyHeld       bool
	keyLast       time.Time
	stepHeld      bool      // A or D is down: the count scrubs while it is
	stepBegan     time.Time // when the hold started: the pace quickens from here
	stepAt        time.Time // when the next held step is due

	lastX float32
	lastY float32
	lastW float32
	lastH float32
	ticks int

	// window
	full       bool
	saved      rect
	savedStyle uintptr
	dragWin    bool
	dragBtn    int // the button that grabbed the window: 0 left, 1 right
	dragMoved  bool
	dragFrom   point
	winFrom    rect

	// fileDrag is true while files dragged from another app hover.
	fileDrag bool

	// openPath is a file a drop or a second instance asked for.
	mu       sync.Mutex
	openPath string

	// The picture is drawn on demand, not on a clock: in is the input of
	// the frame being drawn, ctx the one Invalidate asks for another.
	in        *input
	ctx       *ui.Context
	fadeTimer *time.Timer
	eofAt     time.Time
}

func (p *player) duration() time.Duration {
	if p.info.Duration > 0 {
		return p.info.Duration
	}
	return time.Hour
}

func (p *player) position() time.Duration {
	if p.paused || !p.ready {
		return p.base
	}
	if p.ap != nil {
		pos := p.ap.Position()
		switch chooseClock(pos, p.lateAudio, time.Since(p.started)) {
		case clockSound:
			return pos
		case clockWait:
			return 0
		}
		if !p.lateAudio {
			p.lateAudio = true
			logf_("startup: no sound after %v (output error=%v); the picture runs on its own clock",
				time.Since(p.started).Round(time.Millisecond), audio.Err())
		}
	}
	return p.base + time.Since(p.started)
}

// clockChoice is what runs the picture.
type clockChoice int

const (
	clockSound   clockChoice = iota // the sound, once it plays
	clockWait                       // waiting for a sound that has not started
	clockPicture                    // the picture's own clock: the sound is late
)

// chooseClock decides between them: the sound runs the picture once it
// plays, and the picture runs itself when the wait for a slow device is over.
func chooseClock(audioPos time.Duration, late bool, since time.Duration) clockChoice {
	if late {
		return clockPicture
	}
	if audioPos > 0 {
		return clockSound
	}
	if since >= audioStartGrace {
		return clockPicture
	}
	return clockWait
}

// joinAudio hands the clock back to the sound once a device that was slow
// to open finally plays. The sound skips forward to the picture, so the
// picture neither jumps back to the start nor drifts ahead of what is heard.
func (p *player) joinAudio() {
	if !p.lateAudio || p.ap == nil || p.paused || p.eof {
		return
	}
	pos := p.ap.Position()
	if pos == 0 {
		return
	}
	at := p.base + time.Since(p.started)
	p.ap.Seek(at)
	p.lateAudio = false
	logf_("startup: the sound joined at %v; skipped forward to the picture at %v after %v",
		pos.Round(time.Millisecond), at.Round(time.Millisecond), time.Since(t0).Round(time.Millisecond))
}

// cascadePosition returns where a window of w×h goes: 30px right and down
// from the last Cupbox window on screen, so that windows do not hide each
// other, centred when it is the only one.
func cascadePosition(w, h int) (int, int) {
	work, ok := primaryWorkArea()
	if !ok {
		return 0, 0
	}
	ww, hh := int32(w), int32(h)
	center := func() (int32, int32) {
		return work.Left + (work.Right-work.Left-ww)/2, work.Top + (work.Bottom-work.Top-hh)/2
	}
	last, found := lastCupboxWindow()
	var x, y int32
	if found {
		x, y = last.Left+30, last.Top+30
	} else {
		x, y = center()
	}
	if x+ww > work.Right || y+hh > work.Bottom {
		x, y = center()
	}
	if x < work.Left {
		x = work.Left
	}
	if y < work.Top {
		y = work.Top
	}
	return int(x), int(y)
}

// primaryWorkArea returns the main display's area without the taskbar, in
// screen pixels.
func primaryWorkArea() (rect, bool) {
	var r rect
	ok, _, _ := procSystemParametersInfo.Call(0x0030 /* SPI_GETWORKAREA */, 0, uintptr(unsafe.Pointer(&r)), 0)
	return r, ok != 0
}

// lastCupboxWindow returns the lowest-right window of another Cupbox
// process, the one a new window steps away from.
func lastCupboxWindow() (rect, bool) {
	self := uint32(os.Getpid())
	var best rect
	found := false
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var pid uint32
		procWindowThread.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid == 0 || pid == self || !cupboxProcess(pid) {
			return 1
		}
		// EnumWindows walks the z-order from the front: the first Cupbox
		// window is the one in front, and the one to step away from.
		if r, ok := windowRect(hwnd); ok && r.Right > r.Left && r.Bottom > r.Top {
			best, found = r, true
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return best, found
}

// cupboxProcess reports whether pid runs cupbox.exe.
func cupboxProcess(pid uint32) bool {
	h, _, _ := procOpenProcess.Call(0x1000 /* PROCESS_QUERY_LIMITED_INFORMATION */, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer procCloseHandle.Call(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	ok, _, _ := procQueryImageName.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if ok == 0 || n == 0 {
		return false
	}
	name := syscall.UTF16ToString(buf[:n])
	return strings.EqualFold(filepath.Base(name), "cupbox.exe")
}

// raise brings the window to the front and gives it the keyboard, as
// starting a picture should. Windows lets a program started by another one
// take the foreground only while attached to the foreground thread.
func (p *player) raise() {
	if p.win == nil {
		return
	}
	hwnd := p.win.NativeHandle()
	// Top of the z-order, without staying above other windows (unless the
	// window is kept on top).
	setWindowPos(hwnd, hwndTop, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	if !p.topmost && !p.full {
		setWindowPos(hwnd, hwndNotTop, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	}

	fg, _, _ := procForeground.Call()
	ft, _, _ := procWindowThread.Call(fg, 0)
	mt, _, _ := procCurrentThread.Call()
	attached := false
	if ft != 0 && ft != mt {
		procAttachInput.Call(mt, ft, 1)
		attached = true
	}
	procBringToTop.Call(hwnd)
	procSetForeground.Call(hwnd)
	procSetFocus.Call(hwnd)
	if attached {
		procAttachInput.Call(mt, ft, 0)
	}
}

func (p *player) startWindowDrag(c point, btn int) {
	if p.win == nil || p.full {
		return
	}
	r, ok := windowRect(p.win.NativeHandle())
	if !ok {
		return
	}
	p.dragWin, p.dragBtn, p.dragMoved, p.dragFrom, p.winFrom = true, btn, false, c, r
}

func (p *player) dragTo(c point) {
	if !p.dragWin {
		return
	}
	if !p.in.PointerDown(p.dragBtn) {
		p.dragWin = false
		return
	}
	dx, dy := c.X-p.dragFrom.X, c.Y-p.dragFrom.Y
	if !p.dragMoved && (dx > dragSlop || dx < -dragSlop || dy > dragSlop || dy < -dragSlop) {
		p.dragMoved = true
	}
	if p.dragMoved {
		setWindowPos(p.win.NativeHandle(), 0,
			p.winFrom.Left+dx, p.winFrom.Top+dy, 0, 0,
			swpNoSize|swpNoZOrder|swpNoActivate)
	}
}

func (p *player) pointerScreen(ev ui.InputEvent) (point, bool) {
	if p.win == nil || p.in.w <= 0 || p.in.h <= 0 {
		return point{}, false
	}
	hwnd := p.win.NativeHandle()
	var client rect
	if ok, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&client))); ok == 0 {
		return point{}, false
	}
	c := point{int32(ev.X * float32(client.Right) / p.in.w), int32(ev.Y * float32(client.Bottom) / p.in.h)}
	ok, _, _ := procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&c)))
	return c, ok != 0
}

// Move the window on pointer events, before any video frame is decoded or
// painted. Dragging a still window no longer needs an animation loop.
func (p *player) handleInput(ev ui.InputEvent) bool {
	if ev.Kind == ui.InputPointerUp && p.dragWin && (ev.Button == 0 || ev.Button == p.dragBtn) {
		// mygo delivers the final pointer move before the release event.
		// Applying the same local coordinates again would move twice.
		if p.dragMoved {
			p.lastTap = time.Time{} // a completed drag is not a double-click
		}
	}
	handled := p.in.handle(ev)
	switch ev.Kind {
	case ui.InputPointerDown:
		if p.photo != nil {
			p.photoPointerDown(ev)
			break
		}
		if ev.Button == 1 {
			// The right button moves the window, for a picture and a video
			// alike.
			if c, ok := p.pointerScreen(ev); ok {
				p.startWindowDrag(c, 1)
			}
			break
		}
		if ev.Button != 0 {
			break
		}
		if !p.empty && ev.Y >= p.in.h-barHeight {
			break // the playback frame handles seeking
		}
		now := time.Now()
		p.idle = now
		if !p.empty && now.Sub(p.lastTap) < 400*time.Millisecond {
			p.dragWin = false
			p.toggleFullscreen()
		} else {
			if c, ok := p.pointerScreen(ev); ok {
				p.startWindowDrag(c, 0)
			}
		}
		p.lastTap = now
	case ui.InputPointerMove:
		if p.dragWin {
			if c, ok := p.pointerScreen(ev); ok {
				p.dragTo(c)
			}
			return false // moving the native window needs no content repaint
		}
	case ui.InputPointerUp:
		if ev.Button == 0 || ev.Button == p.dragBtn {
			p.dragWin = false
		}
	}
	return handled
}

// requestOpen asks for path to be played. It is called from the drop
// target and from a second instance, off the UI thread, so it wakes the
// window: an idle one (empty, or paused) draws no frames of its own, and
// without a frame the file would never be opened.
func (p *player) requestOpen(path string) {
	p.mu.Lock()
	p.openPath = path
	ctx := p.ctx
	p.mu.Unlock()
	if ctx != nil {
		ctx.Invalidate()
	}
}

// load replaces what is on screen with path, on the UI thread, once the
// new file's first frame is decoded: a file that does not open leaves the
// old one playing, and says why in the error.
func (p *player) load(path string) error {
	if ph, err := openPhoto(path); err == nil {
		p.showPhoto(ph, false)
		return nil
	} else if !errors.Is(err, errNotImage) {
		return err
	}
	dec, info, err := openVideo(path)
	var first *decoder.Frame
	if errors.Is(err, decoder.ErrNoVideo) || (err == nil && (info.Width == 0 || info.Height == 0)) {
		if dec != nil {
			dec.Close()
		}
		return errNoPicture // audio only: Cupbox plays pictures
	}
	if err == nil {
		first, err = dec.Next()
	}
	if err != nil {
		if dec != nil {
			dec.Close()
		}
		logf_("open ignored: %v", err)
		return err
	}
	ad, aerr := decoder.OpenAudio(path)

	wasVideo := p.dec != nil
	p.closeMedia()
	p.cache.keep() // the pictures read ahead are of no use to a video
	p.dec, p.info, p.ad, p.ap = dec, info, nil, nil
	p.photo = nil
	p.zoom, p.zoomTarget, p.panning = 0, 0, false
	p.shownPTS, p.firstPTS = first.PTS, first.PTS
	p.sourcePath = path
	p.subs = loadSubtitles(path)
	p.subStyle = parseASSHeader(dec.SubtitleHeader())
	p.subW, p.subH = dec.SubtitleSize()
	p.embedded = append(p.embedded[:0], dec.Subtitles()...)
	if aerr == nil {
		p.ad = ad
		p.ap = audio.NewPlayer(ad)
		p.applyVolume()
		p.ap.Play()
	}
	p.newPicture()
	p.show(first)
	p.empty = false
	p.endingBM = nil
	p.base, p.started = 0, time.Now()
	p.lateAudio = false
	p.stepping = false
	p.paused, p.eof, p.pending = false, false, nil
	p.bar, p.idle = 1, time.Now()
	if p.full && !wasVideo {
		p.toggleFullscreen()
	}
	if p.win != nil && !p.full {
		w, h := fitToScreen(info.Width, info.Height)
		p.win.SetContentSize(w, h)
		p.keepOnScreen()
	}
	p.raise()
	p.setTitle()
	p.prepareFolder()
	logf_("loaded %s %dx%d", path, info.Width, info.Height)
	return nil
}

// errNoPicture is a file with sound and no picture, which Cupbox leaves.
var errNoPicture = errors.New("没有画面")

// openFailed says why a file did not open: in a toast over a window that
// plays something, in a box over one that has nothing to show.
func (p *player) openFailed(path string, err error) {
	if errors.Is(err, errNoPicture) {
		return // a sound file dropped on the window: ignored, as at start
	}
	msg := "打不开 " + filepath.Base(path) + "：" + err.Error()
	if p.empty && p.endingBM == nil {
		alert(msg)
		return
	}
	p.toast(msg)
}

// closeMedia releases the video's decoder and sound, and its subtitles.
func (p *player) closeMedia() {
	if p.dec != nil {
		p.dec.Close()
		p.dec = nil
	}
	if p.ap != nil {
		p.ap.Close()
		p.ap = nil
	}
	if p.ad != nil {
		p.ad.Close()
		p.ad = nil
	}
	p.pending, p.subs = nil, nil
	p.embedded, p.subBmp, p.subBmpAt = nil, nil, ""
}

// mute silences the sound while seeks churn, and restores the volume after.
func (p *player) mute(on bool) {
	if p.ap == nil {
		return
	}
	if on {
		p.ap.SetVolume(0)
	} else {
		p.applyVolume()
	}
}

func (p *player) setPaused(v bool) {
	if v == p.paused {
		return
	}
	if v {
		p.base = p.position()
		if p.ap != nil {
			p.ap.Pause()
		}
	} else {
		p.started = time.Now()
		p.stepping = false
		if p.ap != nil {
			p.ap.Play()
		}
	}
	p.paused = v
}

// seekTo moves the picture and the sound to t, decoding the frames between
// the keyframe and t without showing them.
func (p *player) seekTo(t time.Duration) {
	if t < 0 {
		t = 0
	}
	if d := p.duration(); t > d {
		t = d
	}
	start := time.Now()
	f, err := p.dec.SeekTo(t)
	p.embedded = append(p.embedded[:0], p.dec.Subtitles()...)
	p.eof = false
	p.eofAt = time.Time{}
	p.pending = nil
	p.base = t
	p.started = time.Now()
	p.stepping = false
	p.lateAudio = false
	landed := time.Duration(-1)
	if err == nil {
		if f != nil {
			landed = f.PTS
			p.shownPTS = f.PTS
			p.show(f)
		}
		p.shown++
	}
	if p.ap != nil {
		p.ap.Seek(t)
	}
	logf_("seek %v -> %v in %v", t.Round(time.Millisecond), landed, time.Since(start).Round(time.Millisecond))
}

// mediaInfoLines returns the two lines above the clock, and the marker
// that says what decodes the picture: this is the decoder at work now, so
// it reads 硬件 after a fallback too.
func mediaInfoLines(info decoder.Info) (lines [2]string, decode string) {
	fps := "帧率未知"
	if info.FPS > 0 {
		fps = fmt.Sprintf("%.2f fps", info.FPS)
	}
	audioRate := "无音频"
	if info.HasAudio {
		audioRate = "音频 " + formatBitRate(info.AudioBitRate)
	}
	decode = "软解"
	if info.HW != "" {
		decode = "硬解"
	}
	return [2]string{
		fmt.Sprintf("%s · 原始 %d×%d", fps, info.Width, info.Height),
		"视频 " + formatBitRate(info.VideoBitRate) + " · " + audioRate,
	}, decode
}

func formatBitRate(rate int64) string {
	if rate <= 0 {
		return "码率未知"
	}
	if rate >= 1000000 {
		return fmt.Sprintf("%.2f Mbps", float64(rate)/1000000)
	}
	return fmt.Sprintf("%.0f kbps", float64(rate)/1000)
}

func (p *player) stepFrame(backward bool) {
	if p.dec == nil || p.empty {
		return
	}
	p.setPaused(true)
	p.stepping = true
	from := p.shownPTS
	var f *decoder.Frame
	var err error
	if backward {
		f, err = p.dec.FrameBefore(from)
	} else {
		f, err = p.dec.SeekTo(from + time.Millisecond)
	}
	p.stepTo(f, err, from, "frame step")
}

// stepTo puts a stepped frame on screen, or stays where it was when the
// file has nothing that way.
func (p *player) stepTo(f *decoder.Frame, err error, from time.Duration, what string) {
	p.embedded = append(p.embedded[:0], p.dec.Subtitles()...)
	p.pending = nil
	p.eof, p.eofAt = false, time.Time{}
	p.bar, p.idle = 1, time.Now()
	if err != nil {
		if !errors.Is(err, decoder.ErrEOF) {
			logf_("%s: %v", what, err)
		}
		p.base = from
		return
	}
	p.shownPTS, p.base = f.PTS, f.PTS
	p.show(f)
	p.shown++
	if p.ap != nil {
		p.ap.Seek(f.PTS)
	}
	logf_("%s %v -> %v", what, from, f.PTS)
}

// newPicture readies the bitmaps for a video of p.info's size, which the
// first show makes.
func (p *player) newPicture() {
	p.img = &image.RGBA{Stride: p.info.Width * 4, Rect: image.Rect(0, 0, p.info.Width, p.info.Height)}
	p.cpuBm, p.gpuBm = nil, nil
}

// show puts f, the frame the decoder returned last, on screen: drawn into
// the decoder's texture on the GPU, or its bytes on the CPU. A device that
// fails moves the stream to the CPU, which decodes the frame again, and
// show reports false.
func (p *player) show(f *decoder.Frame) bool {
	if err := p.dec.Show(f); err != nil {
		logf_("hw: %v", err)
		return false
	}
	if p.dec.GPU() {
		if p.gpuBm == nil {
			p.gpuBm = ui.NewTextureBitmap(p.info.Width, p.info.Height, p.dec.Texture())
		}
		p.gpuBm.TextureChanged()
		p.bm = p.gpuBm
		return true
	}
	p.img.Pix = f.RGBA
	if p.cpuBm == nil {
		p.cpuBm = ui.NewBitmap(p.img)
	} else {
		p.cpuBm.Update(p.img)
	}
	p.bm = p.cpuBm
	return true
}

// pump shows decoded frames while they are due at pos.
func (p *player) pump(pos time.Duration, max int) {
	for i := 0; i < max && !p.eof; i++ {
		if p.pending == nil {
			f, err := p.dec.Next()
			p.embedded = append(p.embedded, p.dec.Subtitles()...)
			if err != nil {
				if p.loop && errors.Is(err, decoder.ErrEOF) {
					logf_("loop restart from %v", p.shownPTS)
					p.restart(false)
					return
				}
				p.eof = true
				p.eofAt = time.Now().Add(1200 * time.Millisecond)
				return
			}
			p.pending = f
		}
		if p.pending.PTS > pos+10*time.Millisecond {
			return
		}
		if p.pending.PTS < pos-150*time.Millisecond {
			p.dropped++
			p.pending = nil
			continue
		}
		if !p.show(p.pending) {
			p.pending = nil // the device failed: the CPU decodes it again
			continue
		}
		if !p.motionLogged && p.pending.PTS > p.shownPTS {
			p.motionLogged = true
			logf_("startup: video advanced from %v to %v at %v", p.shownPTS, p.pending.PTS, time.Since(t0))
		}
		p.shownPTS = p.pending.PTS
		p.shown++
		p.pending = nil
	}
}

// restart plays the file from its beginning, picture and sound together.
// Looping does it in silence, the overlay stays as it was; Space after the
// end shows the overlay, as it does when a file is opened.
func (p *player) restart(showOverlay bool) {
	p.seekTo(0)
	p.setPaused(false)
	if p.ap != nil {
		p.ap.Play() // an audio voice that reached EOF also needs restarting
	}
	if showOverlay {
		p.bar, p.idle = 1, time.Now()
	}
}

// Keep rounded window corners without Windows 11's visible border.
// Fullscreen uses square corners to cover the whole display.
func setDwm(hwnd uintptr, corners int32, border uint32) {
	if hr, _, _ := procDwmSetAttribute.Call(hwnd, dwmwaCornerPreference, uintptr(unsafe.Pointer(&corners)), 4); int32(hr) < 0 {
		logf_("DWM corner preference: HRESULT 0x%08X", uint32(hr))
	}
	if hr, _, _ := procDwmSetAttribute.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&border)), 4); int32(hr) < 0 {
		logf_("DWM border color: HRESULT 0x%08X", uint32(hr))
	}
}

func (p *player) toggleFullscreen() {
	if p.win == nil {
		return
	}
	// A picture shown to fit stays fitting in the other size: the window's
	// shape is what changed, not the view.
	wasFit := p.photoIsFit()
	hwnd := p.win.NativeHandle()
	if p.full {
		setWindowLong(hwnd, gwlStyle, p.savedStyle)
		w := p.saved.Right - p.saved.Left
		h := p.saved.Bottom - p.saved.Top
		setWindowPos(hwnd, p.zAfter(), p.saved.Left, p.saved.Top, w, h, swpFrameChanged)
		setDwm(hwnd, dwmcpRound, dwmColorNone)
		p.full = false
		p.refitPhoto(wasFit)
		return
	}
	m, ok := monitorOf(hwnd)
	if !ok {
		return
	}
	p.saved, _ = windowRect(hwnd)
	idx := int32(gwlStyle)
	style, _, _ := procGetWindowLong.Call(hwnd, uintptr(idx))
	p.savedStyle = uintptr(style)
	setWindowLong(hwnd, gwlStyle, uintptr(style&^(wsCaption|wsThickFrame)))
	setWindowPos(hwnd, hwndTop, m.Left, m.Top, m.Right-m.Left, m.Bottom-m.Top, swpShowWindow|swpFrameChanged)
	setDwm(hwnd, dwmcpDoNotRound, dwmColorNone)
	p.full = true
	p.refitPhoto(wasFit)
}

// refitPhoto shows a picture that was fitting the old window fitting the
// new one, or leaves its own zoom alone.
func (p *player) refitPhoto(wasFit bool) {
	if p.photo == nil || !wasFit {
		return
	}
	p.zoom, p.zoomTarget = 0, 0
	p.panX, p.panY, p.panning = 0, 0, false
}

func (p *player) update() {
	now := time.Now()
	x, y, _ := p.in.Pointer()
	w, h := p.in.Size()
	// Where the pointer really is: the last move event stays where it was
	// after the pointer leaves the window, and a pointer that stops over the
	// overlay never sends another one.
	over := false
	if p.win != nil {
		if c, ok := cursorPos(); ok {
			hwnd := p.win.NativeHandle()
			at, _, _ := procWindowFromPoint.Call(uintptr(uint32(c.X)) | uintptr(uint32(c.Y))<<32)
			root, _, _ := procGetAncestor.Call(at, 2) // GA_ROOT: ignore windows covering us
			var client rect
			ok, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&client)))
			converted, _, _ := procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&c)))
			if ok != 0 && converted != 0 && client.Right > 0 && client.Bottom > 0 {
				over = root == hwnd && c.X >= 0 && c.Y >= 0 && c.X < client.Right && c.Y < client.Bottom
				if over {
					x, y = float32(c.X)*w/float32(client.Right), float32(c.Y)*h/float32(client.Bottom)
				}
			}
		}
	}

	if p.in.Pressed(ui.KeyEscape) {
		switch {
		case p.help:
			p.help = false
		case p.full:
			p.toggleFullscreen() // a fullscreen picture goes back to its window
		default:
			mygo.App.Quit()
		}
		return
	}

	p.mu.Lock()
	pending := p.openPath
	p.openPath = ""
	p.mu.Unlock()
	if pending != "" {
		if err := p.load(pending); err != nil {
			p.openFailed(pending, err)
		}
	}
	p.adoptFolder()
	p.commonKeys(now)
	if p.photo != nil {
		p.updatePhoto(now, over, x, y, w, h)
		return
	}
	// PgUp and PgDn step through the folder's videos, also from the screen
	// a video ends on.
	if p.sourcePath != "" && (!p.empty || p.endingBM != nil) {
		if step := p.navKey(now, videoNavKeys); step != 0 {
			p.navigate(step, false)
			p.idle = now
			if p.photo != nil {
				return
			}
		}
	}
	if p.in.Pressed(ui.KeySpace) && (p.empty || p.eof) && p.sourcePath != "" {
		if p.empty {
			if err := p.load(p.sourcePath); err != nil {
				p.openFailed(p.sourcePath, err)
			}
		} else {
			p.restart(true)
		}
		logf_("replay from start")
		return // this Space starts playback; do not treat it as a pause too
	}
	if p.eof && !p.eofAt.IsZero() && now.After(p.eofAt) {
		p.reset()
	}

	if p.empty {
		return
	}
	// A and D step one frame a press. Held, they keep stepping: a short
	// pause first, so a tap stays one frame, then ten a second, slow enough
	// to watch the picture change.
	if p.in.Pressed(ui.KeyA) || p.in.Pressed(ui.KeyD) {
		p.stepFrame(p.in.Pressed(ui.KeyA))
		p.stepHeld, p.stepBegan = true, now
		p.stepAt = now.Add(stepHoldDelay)
		return
	}
	if p.stepHeld && (p.in.Down(ui.KeyA) || p.in.Down(ui.KeyD)) {
		if !now.Before(p.stepAt) {
			held := now.Sub(p.stepBegan)
			p.scanStep(p.in.Down(ui.KeyA), scanDelta(held, p.frameLength()))
			p.stepAt = now.Add(stepInterval(held))
			return
		}
		return
	}
	p.stepHeld = false
	if len(p.in.pressed) > 0 || p.in.bPressed[0] || p.in.wheelY != 0 {
		p.idle = now
	}
	if p.in.Pressed(ui.KeySpace) {
		p.setPaused(!p.paused)
		p.idle = now
	}
	if p.in.Pressed(ui.KeyM) {
		p.toggleMute(now)
	}
	if p.in.Pressed(ui.KeyL) {
		p.toggleLoop(now, true)
	}

	// Arrow keys: a tap steps two seconds; holding repeats the step as
	// fast as the picture can follow.
	step := func(k ui.Key, dir time.Duration) {
		if p.in.Pressed(k) {
			p.mute(true)
			p.seekTo(p.position() + dir)
			p.keyHeld, p.keyLast = true, now
			p.idle = now
		} else if p.in.Down(k) && p.keyHeld && now.Sub(p.keyLast) > 200*time.Millisecond {
			p.seekTo(p.position() + dir)
			p.keyLast = now
			p.idle = now
		} else if p.in.Released(k) && p.keyHeld {
			p.keyHeld = false
			p.mute(false)
		}
	}
	step(ui.KeyLeft, -2*time.Second)
	step(ui.KeyRight, 2*time.Second)

	// Volume: the wheel, and the up and down arrows.
	// The wheel arrives as about ±100 per notch: scrolling down is
	// positive here, and lowers the volume.
	if _, dy := p.in.Wheel(); dy != 0 && p.ap != nil {
		p.changeVolume(-float64(dy)/100*0.05, now)
	}
	if p.in.Pressed(ui.KeyUp) {
		p.changeVolume(0.05, now)
	}
	if p.in.Pressed(ui.KeyDown) {
		p.changeVolume(-0.05, now)
	}

	inBar := over && y >= h-barHeight
	p.overBar = inBar
	// The overlay stays while the pointer rests over it: the bar, the clock
	// above it, the scrim they sit on, and the name at the top.
	p.overUI = over && (y >= h-overlayHeight || y < topBarHeight)
	if p.in.PointerPressed(0) {
		if inRect(x, y, loopTagRect(ui.Rect{W: w, H: h})) {
			p.toggleLoop(now, false) // the tag shows it
		} else if inBar {
			p.dragging = true
			p.mute(true)
			p.idle = now
		}
	}
	if p.dragging {
		if p.in.PointerDown(0) {
			p.seekTo(time.Duration(seekFraction(x, w) * float64(p.duration())))
			p.idle = now
		} else {
			p.dragging = false
			p.mute(false)
		}
	}

	// Activity is entering the window, or moving more than a few pixels:
	// a hand resting on a mouse still reports a pixel of movement now and
	// then, which must not keep the overlay alive.
	p.fadeOverlayNow(now, over, x, y, w, h)

	if p.paused || p.eof || !p.ready || p.fileDrag {
		return
	}
	p.joinAudio()
	position := p.position()
	if p.ap != nil && !p.clockLogged {
		if position > 0 {
			p.clockLogged = true
			logf_("startup: audio clock advanced to %v at %v; output error=%v", position, time.Since(t0), audio.Err())
		} else if !p.clockWaitLogged && time.Since(p.started) > time.Second {
			p.clockWaitLogged = true
			logf_("startup: audio clock still at zero after %v; output error=%v", time.Since(p.started), audio.Err())
		}
	}
	p.pump(position, 4)

	// Forget the subtitles that are behind us.
	pos := p.position()
	keep := p.embedded[:0]
	for _, ev := range p.embedded {
		if ev.End > pos-2*time.Second {
			keep = append(keep, ev)
		}
	}
	p.embedded = keep
}

func (p *player) draw(pt *ui.Painter, r ui.Rect) {
	if !p.ready {
		p.ready = true
		p.started = time.Now()
		p.idle = time.Now()
		if ws := mygo.Windows(); len(ws) > 0 {
			p.win = ws[0]
		}
		if !p.empty {
			p.raise()
			p.prepareFolder()
		}
		logf_("first frame after %v", time.Since(t0).Round(time.Millisecond))
	}
	pt.Fill(r, ui.RGBA(0, 0, 0, 1), 0)
	now := time.Now()
	// Whatever is on screen, the toast and the list of keys go over it.
	defer func() {
		p.drawToast(pt, r, now)
		if p.help {
			p.drawHelp(pt, r)
		}
	}()

	if p.photo != nil {
		p.drawPhoto(pt, r)
		return
	}

	if p.empty {
		if p.endingBM != nil {
			pt.Image(p.endingBM, r, ui.Cover)
			// A veil over the blur, so that the words read on any picture.
			pt.Fill(r, ui.RGBA(0, 0, 0, 0.42), 0)
		}
		p.drawEmpty(pt, r)
		return
	}

	pt.Image(p.bm, r, ui.Contain)

	pos := p.position()
	if line := p.subs.at(pos); line != "" {
		p.drawSubtitle(pt, p.videoRect(r), line)
	} else {
		for _, ev := range p.embedded {
			if ev.Start <= pos+30*time.Millisecond && pos < ev.End {
				if ev.Bitmap != nil {
					p.drawBitmapSub(pt, r, ev)
				} else {
					p.drawEmbedded(pt, p.videoRect(r), ev)
				}
			}
		}
	}

	// Stepping through frames shows the count and nothing else: no bar, no
	// clock, no metadata over the picture being inspected.
	if p.stepping {
		if label := p.frameLabel(); label != "" {
			const size, off = float32(18), float32(4)
			lw, lh := pt.MeasureText(0, ui.Span{Text: label, Size: size})
			drawOutlined(pt, r.X+(r.W-lw)/2, r.Y+r.H-off-lh, label, size,
				ui.RGBA(255, 255, 255, 0.96), ui.RGBA(0, 0, 0, 0.85), 2)
		}
		return
	}

	if p.bar <= 0 {
		return
	}
	a := p.bar
	hit := ui.Rect{X: r.X, Y: r.Y + r.H - barHeight, W: r.W, H: barHeight}

	// The top: the file's name, and what it is made of.
	p.drawTopBar(pt, r, a, p.sourcePath, p.videoInfoSpans(a))

	// A scrim, not a slab: the picture stays visible under the bar, and the
	// text reads over a white frame.
	pt.FillGradient(ui.Rect{X: r.X, Y: r.Y + r.H - overlayHeight, W: r.W, H: overlayHeight},
		ui.LinearGradient{From: ui.RGBA(0, 0, 0, 0), To: ui.RGBA(0, 0, 0, 0.55*a), Angle: 180}, 0)

	const inset = 20
	th := float32(3)
	if p.overBar || p.dragging {
		th = 5
	}
	if p.dragging {
		th = 6
	}
	cy := hit.Y + hit.H - 20
	track := ui.Rect{X: hit.X + inset, Y: cy - th/2, W: hit.W - 2*inset, H: th}
	pt.Fill(track, ui.RGBA(255, 255, 255, 0.26*a), th/2)

	frac := float64(pos) / float64(p.duration())
	frac = min(max(frac, 0), 1)
	brand := ui.RGBA(255, 214, 10, 0.95*a)
	if p.overBar && !p.dragging {
		// Where a click would land, lighter than what has played.
		hx := track.X + float32(seekFraction(p.lastX, r.W))*track.W
		if px := track.X + float32(frac)*track.W; hx > px {
			pt.Fill(ui.Rect{X: px, Y: track.Y, W: hx - px, H: th}, ui.RGBA(255, 255, 255, 0.22*a), th/2)
		}
	}
	if frac > 0 {
		pt.Fill(ui.Rect{X: track.X, Y: track.Y, W: float32(frac) * track.W, H: th}, brand, th/2)
	}
	if p.overBar || p.dragging {
		x := track.X + float32(frac)*track.W
		pt.Fill(ui.Rect{X: x - 7, Y: cy - 7, W: 14, H: 14}, ui.RGBA(255, 214, 10, 0.16*a), 7)
		pt.Fill(ui.Rect{X: x - 4.5, Y: cy - 4.5, W: 9, H: 9}, brand, 4.5)
	}

	// The clock: elapsed is the lead, the whole is quiet behind it. Paused,
	// two bars stand before it.
	cur := clock(pos)
	tot := clock(p.duration())
	first := []ui.Span{
		{Text: cur, Size: 15, Weight: 600, Color: ui.RGBA(255, 255, 255, 0.92*a)},
		{Text: "  /  ", Size: 13, Color: ui.RGBA(255, 255, 255, 0.30*a)},
		{Text: tot, Size: 13, Color: ui.RGBA(255, 255, 255, 0.42*a)},
	}
	tw, thh := pt.MeasureText(0, first...)
	ty := hit.Y - thh - 10 + (1-a)*6
	cx := r.X + (r.W-tw)/2
	pt.RichText(cx, ty, 0, first...)
	if p.paused {
		drawPauseGlyph(pt, cx-10, ty+thh/2, a)
	}

	// The volume sits at the right edge, at the clock's baseline.
	flash := float32(time.Since(p.volAt)) / float32(700*time.Millisecond)
	flash = min(max(1-flash, 0), 1)
	vol := fmt.Sprintf("%d%%", int(p.volume*100+0.5))
	if p.muted {
		vol = "静音"
	} else if p.ap == nil {
		vol = "无音频"
	}
	vspan := []ui.Span{{Text: vol, Size: 12, Color: ui.RGBA(255, 255, 255, (0.45+0.45*flash)*a)}}
	vw, vh := pt.MeasureText(0, vspan...)
	pt.RichText(r.X+r.W-inset-vw, ty+thh-vh, 0, vspan...)

	// The loop tag at the left edge, opposite the volume: a pill that is
	// filled and yellow while looping, dim and outlined while not.
	tag := loopTagRect(r)
	fill, edge, ink := ui.Color{}, ui.RGBA(255, 255, 255, 0.24*a), ui.RGBA(255, 255, 255, 0.52*a)
	if p.loop {
		// Filled, like a pressed button: the state reads at a glance.
		fill, edge, ink = ui.RGBA(255, 214, 10, 0.92*a), ui.RGBA(255, 214, 10, 0.92*a), ui.RGBA(20, 18, 0, 0.92*a)
	}
	pt.Fill(tag, fill, tag.H/2)
	pt.Stroke(tag, edge, tag.H/2, 1)
	loopSpan := ui.Span{Text: "循环", Size: 11, Weight: 600, Color: ink}
	lw, lh := pt.MeasureText(0, loopSpan)
	pt.RichText(tag.X+(tag.W-lw)/2, tag.Y+(tag.H-lh)/2, 0, loopSpan)

	// Over the bar, the time under the pointer: where a click or a drag
	// goes, above the clock.
	if p.dragging || p.overBar {
		label := clock(time.Duration(seekFraction(p.lastX, r.W) * float64(p.duration())))
		drawTimeTip(pt, r, p.lastX, ty-6, label, a)
	}
}

// videoInfoSpans is the right of the top bar: rate, size, bit rates, and
// whether the GPU or the CPU decodes, which is the decoder at work now, so
// it reads 软解 after a fallback too.
func (p *player) videoInfoSpans(a float32) []ui.Span {
	info := p.info
	if p.dec != nil && !p.dec.HW() {
		info.HW = ""
	}
	lines, decode := mediaInfoLines(info)
	dim := ui.RGBA(255, 255, 255, 0.70*a)
	return []ui.Span{
		{Text: lines[0] + " · " + lines[1], Size: 12, Color: dim},
		{Text: "  ·  ", Size: 12, Color: ui.RGBA(255, 255, 255, 0.32*a)},
		{Text: decode, Size: 12, Weight: 600, Color: ui.RGBA(255, 255, 255, 0.92*a)},
	}
}

// loopTagRect is the loop tag at the left edge of the overlay, on the row
// the clock sits on: one function, so a click lands where the pill is drawn.
func loopTagRect(r ui.Rect) ui.Rect {
	const inset, w, h = 20, 46, 18
	return ui.Rect{X: r.X + inset, Y: r.Y + r.H - barHeight - 28, W: w, H: h}
}

// inRect reports whether x, y is inside r.
func inRect(x, y float32, r ui.Rect) bool {
	return x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H
}

// stepInterval is the wait before the next step of a held key: slow at
// first, so a short hold stays readable, then quicker and quicker as it
// goes on, up to a step every thirty-third of a second.
func stepInterval(held time.Duration) time.Duration {
	if held <= stepHoldDelay {
		return stepHoldSlow
	}
	t := min(float64(held-stepHoldDelay)/float64(stepHoldRamp), 1)
	return time.Duration(float64(stepHoldSlow) * math.Pow(float64(stepHoldFast)/float64(stepHoldSlow), t))
}

// frameLength is how long one picture of this file lasts.
func (p *player) frameLength() time.Duration {
	if p.info.FPS <= 0 {
		return 40 * time.Millisecond
	}
	return time.Duration(float64(time.Second) / p.info.FPS)
}

// scanDelta is how far one held step moves the picture: one frame at first,
// so the motion is easy to follow, then further and further, up to a second
// of video a step. Skipping the frames between is what makes holding
// feel fast.
func scanDelta(held, frame time.Duration) time.Duration {
	if frame <= 0 {
		frame = 40 * time.Millisecond
	}
	if held <= stepHoldDelay {
		return frame
	}
	t := min(float64(held-stepHoldDelay)/float64(stepHoldRamp), 1)
	d := min(float64(frame)*(1+29*t*t), float64(stepScanMax))
	return time.Duration(d)
}

// scanStep moves the picture by d, whichever way the held key points: the
// frames in between are skipped on purpose.
func (p *player) scanStep(backward bool, d time.Duration) {
	if p.dec == nil || p.empty {
		return
	}
	p.setPaused(true)
	p.stepping = true
	from := p.shownPTS
	target := from + max(d, time.Millisecond)
	if backward {
		target = from - d
	}
	f, err := p.dec.SeekTo(max(target, 0))
	p.stepTo(f, err, from, "scan")
}

// frameLabel is "12 / 32" while stepping: the picture on screen counted by
// its position in the track. Exact for constant-rate video, close for the
// rest. Empty when the file says nothing about its rate.
func (p *player) frameLabel() string {
	total := p.info.Frames
	if total <= 0 && p.info.FPS > 0 && p.info.Duration > 0 {
		total = int(math.Round(p.info.Duration.Seconds() * p.info.FPS))
	}
	if total <= 0 || p.info.FPS <= 0 {
		return ""
	}
	// Counted from the file's first picture: a transport stream or a file
	// with an edit list starts at a timestamp that is not zero, and the
	// first frame has to read 1 all the same.
	n := int(math.Round((p.shownPTS-p.firstPTS).Seconds()*p.info.FPS)) + 1
	return fmt.Sprintf("%d / %d", min(max(n, 1), total), total)
}

// drawOutlined writes s at x, y in color, over an outline of edge color:
// what makes the frame count readable on any picture.
func drawOutlined(pt *ui.Painter, x, y float32, s string, size float32, col, edge ui.Color, outline float32) {
	for i := 0; i < 8; i++ {
		angle := float64(i) * math.Pi / 4
		dx, dy := float32(math.Cos(angle))*outline, float32(math.Sin(angle))*outline
		pt.Text(x+dx, y+dy, s, size, edge)
	}
	pt.Text(x, y, s, size, col)
}

// overlayTarget says whether the overlay shows: over the UI, while dragging,
// or within hideAfter of the last activity.
func overlayTarget(inside, overUI, dragging bool, idle time.Duration) float32 {
	if dragging || inside && (overUI || idle < hideAfter) {
		return 1
	}
	return 0
}

// Fade by elapsed time, independent of video frame rate. Clamp both ends so
// a fully shown overlay actually becomes idle rather than animating forever.
func fadeOverlay(alpha, target float32, dt time.Duration) float32 {
	if target > alpha {
		return min(target, alpha+float32(dt)/float32(120*time.Millisecond))
	}
	return max(target, alpha-float32(dt)/float32(220*time.Millisecond))
}

// fadeOverlayNow moves the overlay towards where it belongs this frame:
// shown after activity, and while the pointer rests on it or a drag runs.
func (p *player) fadeOverlayNow(now time.Time, over bool, x, y, w, h float32) {
	if over {
		moved := movedFar(x, y, p.anchorX, p.anchorY)
		if !p.wasOver || moved {
			p.idle = now
		}
		if !p.wasOver || moved || p.anchorX == 0 && p.anchorY == 0 {
			p.anchorX, p.anchorY = x, y
		}
	}
	p.wasOver = over
	p.lastX, p.lastY, p.lastW, p.lastH = x, y, w, h
	// A paused video keeps its overlay while the pointer is in the window:
	// the clock and the bar say where it stopped.
	pausedVideo := p.paused && p.photo == nil && !p.empty && !p.stepping
	target := overlayTarget(over, p.overUI || pausedVideo, p.dragging || p.panning, now.Sub(p.idle))
	dt := now.Sub(p.overlayAt)
	if p.overlayAt.IsZero() {
		dt = 0
	}
	p.overlayAt = now
	previousBar := p.bar
	p.bar = fadeOverlay(p.bar, target, min(dt, 50*time.Millisecond))
	if p.bar != previousBar && (p.bar == 0 || p.bar == 1) {
		logf_("overlay: alpha=%.0f inside=%v controls=%v dragging=%v", p.bar, over, p.overUI, p.dragging || p.panning)
	}
}

func seekFraction(x, width float32) float64 {
	if width <= 40 {
		return 0
	}
	return min(max(float64(x-20)/float64(width-40), 0), 1)
}

// movedFar reports whether the pointer travelled far enough to count as
// activity: a hand resting on a mouse reports a pixel or two now and then.
func movedFar(x, y, ax, ay float32) bool {
	return math.Hypot(float64(x-ax), float64(y-ay)) > moveSlop
}

// drawEmpty paints the window with nothing in it: the mark, what to do, and
// what it plays.
func (p *player) drawEmpty(pt *ui.Painter, r ui.Rect) {
	if p.iconBmp != nil {
		const d = 88
		dst := ui.Rect{X: r.X + (r.W-d)/2, Y: r.Y + r.H/2 - d/2 - 58, W: d, H: d}
		pt.ImageRegion(p.iconBmp, ui.Rect{}, dst, ui.ImageOptions{Tint: ui.RGBA(255, 255, 255, 0.25)})
	}
	title := []ui.Span{{Text: "把视频或图片拖到这里", Size: 17, Color: ui.RGBA(255, 255, 255, 0.62)}}
	formats := []ui.Span{{Text: "MP4 · MKV · AVI · WebM · TS · WMV · MOV · FLV · PNG · JPG · WebP · GIF · ICO · SVG",
		Size: 12, Color: ui.RGBA(255, 255, 255, 0.30)}}
	if p.bm != nil {
		title[0].Text = "播放结束，把视频或图片拖到这里"
		title[0].Size *= 1.5
		title[0].Weight = 700
		title[0].Color = ui.RGBA(228, 230, 233, 1)
	}
	tw, th := pt.MeasureText(0, title...)
	fw, fh := pt.MeasureText(0, formats...)
	ty := r.Y + r.H/2 + 18
	pt.RichText(r.X+(r.W-tw)/2, ty, 0, title...)
	textY := ty + th + 10
	if p.bm != nil {
		// The screen a video ends on says what to do next, and leaves out
		// the list of formats a first start shows.
		replay := title[0]
		replay.Text = "按空格键重新播放"
		if l := p.list; l.matches(p.sourcePath, kindVideo) && len(l.paths) > 1 {
			replay.Text += "，PgUp / PgDn 换一个"
		}
		replay.Size, replay.Weight = 18, 600
		rw, _ := pt.MeasureText(0, replay)
		pt.RichText(r.X+(r.W-rw)/2, textY, 0, replay)
		return
	}
	pt.RichText(r.X+(r.W-fw)/2, textY, 0, formats...)
	hint := ui.Span{Text: "F1 查看快捷键", Size: 12, Color: ui.RGBA(255, 255, 255, 0.22)}
	hw, _ := pt.MeasureText(0, hint)
	pt.RichText(r.X+(r.W-hw)/2, textY+fh+18, 0, hint)
}

func (p *player) view(c *ui.Context) {
	p.mu.Lock()
	p.ctx = c
	p.mu.Unlock()
	e := ui.Box(c).Fill().Focusable().AutoFocus()
	e.HandleInput(p.handleInput)
	e.Draw(p.paint)
	// The picture is the drop target too: it reports the drag so the system
	// drag image can move while nothing else runs, and it takes the files.
	p.fileDrag = e.FileDragOver()
	if files := e.DroppedFiles(); len(files) > 0 {
		p.requestOpen(files[0])
	}
}

// paint runs one frame: it moves the picture on, draws it, and asks for
// another frame only while something moves. A still picture costs nothing,
// which keeps the window free while files are dragged over it.
func (p *player) paint(pt *ui.Painter, r ui.Rect) {
	first := !p.ready
	if first {
		logf_("startup: first paint begin")
	}
	p.in.w, p.in.h = r.W, r.H
	p.update()
	p.in.step()
	p.draw(pt, r)
	if first {
		logf_("startup: first paint built at %v", time.Since(t0))
		// Queue a UI callback from another goroutine. It runs after this
		// frame's synchronous renderer/presentation work has returned.
		go mygo.RunOnMain(func() {
			logf_("startup: UI responsive after first paint at %v", time.Since(t0))
		})
	}
	if p.animating() {
		pt.AnimationFrame()
	} else {
		p.armFade()
		p.armPhotoTick()
	}
}

// animating reports whether the next frame has something new to show.
func (p *player) animating() bool {
	if p.fileDrag {
		return false // let the drag image move about freely
	}
	if a := p.toastAlpha(time.Now()); a > 0 {
		return true
	}
	if p.photo != nil {
		if p.panning || p.zoom != p.zoomTarget || time.Now().Before(p.nudgeUntil) {
			return true
		}
		return p.bar > 0.001 && p.bar < 0.999
	}
	if p.dragging || p.stepHeld {
		return true
	}
	if p.bar > 0.001 && p.bar < 0.999 {
		return true
	}
	if p.eof && !p.eofAt.IsZero() && time.Now().Before(p.eofAt) {
		return true
	}
	return !p.empty && !p.paused && !p.eof
}

// Poll while a paused overlay is visible, including outside the window.
// Pointer leave does not necessarily deliver another input event.
func (p *player) armFade() {
	if p.ctx == nil || p.bar <= 0 {
		return
	}
	p.mu.Lock()
	if p.fadeTimer != nil {
		p.mu.Unlock()
		return
	}
	d := 100 * time.Millisecond
	p.fadeTimer = time.AfterFunc(d, func() {
		p.mu.Lock()
		p.fadeTimer = nil
		p.mu.Unlock()
		p.ctx.Invalidate()
	})
	p.mu.Unlock()
}

// reset releases playback and returns to the drop screen, retaining the
// last video bitmap as its background until another file is opened.
func (p *player) reset() {
	if p.dec != nil {
		logf_("playback ended: %d frames shown, %d dropped, on the %s", p.shown, p.dropped, map[bool]string{true: "GPU", false: "CPU"}[p.dec.GPU()])
	}
	if p.dec != nil && p.bm != nil {
		// Compute once at half the ending window's resolution. Scaling back
		// up gives the selected Gaussian blur without filtering every repaint.
		if pix, err := p.dec.Snapshot(); err == nil {
			last := &image.RGBA{Pix: pix, Stride: p.info.Width * 4, Rect: image.Rect(0, 0, p.info.Width, p.info.Height)}
			frame := imaging.Fill(last, emptyW/2, emptyH/2, imaging.Center, imaging.Linear)
			p.endingBM = ui.NewBitmap(imaging.Blur(frame, float64(endingBlur)/2))
		} else {
			logf_("ending picture: %v", err)
		}
	}
	p.closeMedia()
	p.photo = nil
	p.zoom, p.zoomTarget, p.panning = 0, 0, false
	p.empty, p.eof, p.paused = true, false, false
	p.eofAt = time.Time{}
	p.bar, p.shown, p.dropped = 0, 0, 0
	p.base, p.started = 0, time.Now()
	p.lateAudio = false
	p.stepping = false
	if p.full {
		p.toggleFullscreen()
	}
	if p.win != nil {
		p.win.SetContentSize(emptyW, emptyH)
		p.keepOnScreen()
	}
	p.setTitle()
	logf_("reset to empty")
}

// keepOnScreen leaves the window where it is, and only nudges it back if
// resizing pushed part of it off the monitor's work area.
func (p *player) keepOnScreen() {
	if p.win == nil {
		return
	}
	m, ok := workAreaOf(p.win.NativeHandle())
	if !ok {
		return
	}
	r, ok := windowRect(p.win.NativeHandle())
	if !ok {
		return
	}
	x, y := r.Left, r.Top
	w, h := r.Right-r.Left, r.Bottom-r.Top
	if x+w > m.Right {
		x = m.Right - w
	}
	if y+h > m.Bottom {
		y = m.Bottom - h
	}
	if x < m.Left {
		x = m.Left
	}
	if y < m.Top {
		y = m.Top
	}
	if x == r.Left && y == r.Top {
		return
	}
	setWindowPos(p.win.NativeHandle(), 0, x, y, 0, 0,
		swpNoSize|swpNoZOrder|swpNoActivate)
}

// drawSubtitle paints the cue centered above the bar: every line centered
// in x, the block centered as a whole. A shadow, not a background, keeps
// white text readable over a white picture.
func (p *player) drawSubtitle(pt *ui.Painter, r ui.Rect, text string) {
	const (
		size   = 24
		gap    = 2
		bottom = barHeight + 44
	)
	maxW := r.W * 0.8
	col := ui.RGBA(255, 255, 255, 0.97)
	shadow := ui.RGBA(0, 0, 0, 0.45)
	span := ui.Span{Text: text, Size: size, Color: col}

	lines := strings.Split(text, "\n")
	widths := make([]float32, len(lines))
	heights := make([]float32, len(lines))
	blockH := float32(0)
	for i, line := range lines {
		w, h := pt.MeasureText(0, ui.Span{Text: line, Size: size})
		if w > maxW {
			// Too long to center line by line: let the layout wrap it.
			tw, th := pt.MeasureText(maxW, span)
			x := r.X + (r.W-tw)/2
			y := r.Y + r.H - bottom - th
			sh := span
			sh.Color = shadow
			pt.RichText(x+1, y+1, maxW, sh)
			pt.RichText(x, y, maxW, span)
			return
		}
		widths[i], heights[i] = w, h
		blockH += h
	}
	blockH += gap * float32(len(lines)-1)

	y := r.Y + r.H - bottom - blockH
	for i, line := range lines {
		x := r.X + (r.W-widths[i])/2
		pt.Text(x+1, y+1, line, size, shadow)
		pt.Text(x, y, line, size, col)
		y += heights[i] + gap
	}
}

// videoRect is where the picture shows inside r: the window when they have
// the same shape, and letterboxed when not, as in fullscreen on another
// display's shape.
func (p *player) videoRect(r ui.Rect) ui.Rect {
	vw, vh := float32(p.info.Width), float32(p.info.Height)
	if vw <= 0 || vh <= 0 || r.W <= 0 || r.H <= 0 {
		return r
	}
	k := min(r.W/vw, r.H/vh)
	w, h := vw*k, vh*k
	return ui.Rect{X: r.X + (r.W-w)/2, Y: r.Y + (r.H-h)/2, W: w, H: h}
}

// drawBitmapSub paints a picture subtitle, as Blu-ray and DVD carry, in the
// place of the video it was made for.
func (p *player) drawBitmapSub(pt *ui.Painter, r ui.Rect, ev decoder.SubtitleEvent) {
	key := fmt.Sprint(ev.Start, ev.End, ev.X, ev.Y, ev.W, ev.H, len(ev.Bitmap))
	if p.subBmp == nil || p.subBmpAt != key {
		img := &image.RGBA{Pix: ev.Bitmap, Stride: ev.W * 4, Rect: image.Rect(0, 0, ev.W, ev.H)}
		p.subBmp = ui.NewBitmap(img)
		p.subBmpAt = key
	}
	v := p.videoRect(r)
	cw, ch := p.subW, p.subH
	if cw <= 0 || ch <= 0 {
		cw, ch = p.info.Width, p.info.Height
	}
	sx, sy := v.W/float32(cw), v.H/float32(ch)
	dst := ui.Rect{
		X: v.X + float32(ev.X)*sx,
		Y: v.Y + float32(ev.Y)*sy,
		W: float32(ev.W) * sx,
		H: float32(ev.H) * sy,
	}
	pt.Image(p.subBmp, dst, ui.FillBox)
}

// drawEmbedded paints one subtitle of the file's own track, in the place
// and colour its style asks for.
func (p *player) drawEmbedded(pt *ui.Painter, r ui.Rect, ev decoder.SubtitleEvent) {
	lines, st := parseASSLines(assDialogueText(ev.Text), p.subStyle)
	scale := float64(1)
	if st.playResY > 0 {
		scale = float64(r.H) / st.playResY
	}
	size := float32(st.fontSize * scale)
	col := color.RGBA(st.color)
	tint := ui.RGBA(col.R, col.G, col.B, float32(col.A)/255)
	shadow := ui.RGBA(0, 0, 0, 0.45)

	row := (st.align - 1) / 3 // 0 bottom, 1 middle, 2 top
	colIdx := (st.align - 1) % 3
	const side = 40
	var total, gap float32 = 0, 2
	widths := make([]float32, len(lines))
	heights := make([]float32, len(lines))
	for i, line := range lines {
		w, h := pt.MeasureText(0, ui.Span{Text: line, Size: size})
		widths[i], heights[i] = w, h
		total += h
	}
	total += gap * float32(len(lines)-1)

	var y float32
	switch row {
	case 0:
		y = r.Y + r.H - (barHeight + 44) - total
	case 1:
		y = r.Y + (r.H-total)/2
	default:
		y = r.Y + side
	}
	for i, line := range lines {
		var x float32
		switch colIdx {
		case 0:
			x = r.X + side
		case 1:
			x = r.X + (r.W-widths[i])/2
		default:
			x = r.X + r.W - side - widths[i]
		}
		pt.Text(x+1, y+1, line, size, shadow)
		pt.Text(x, y, line, size, tint)
		y += heights[i] + gap
	}
}

// clock formats d as m:ss, or h:mm:ss when it is an hour or longer.
func clock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int(d.Seconds())
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}
