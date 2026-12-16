package main

import (
	"fmt"
	"math"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"
)

// toastFor is how long a toast stays: long enough to read four words.
const toastFor = 1600 * time.Millisecond

// toast says something the picture does not show by itself, as a pill at
// the top of the window: "已静音", "已是最后一张".
func (p *player) toast(msg string) {
	p.toastText, p.toastAt = msg, time.Now()
	logf_("toast: %s", msg)
}

func (p *player) toastAlpha(now time.Time) float32 {
	if p.toastText == "" {
		return 0
	}
	t := now.Sub(p.toastAt)
	switch {
	case t >= toastFor:
		return 0
	case t < 120*time.Millisecond:
		return float32(t) / float32(120*time.Millisecond)
	case t > toastFor-300*time.Millisecond:
		return float32(toastFor-t) / float32(300*time.Millisecond)
	}
	return 1
}

// effectiveVolume is what the speakers get: nothing while muted.
func (p *player) effectiveVolume() float64 {
	if p.muted {
		return 0
	}
	return p.volume
}

func (p *player) applyVolume() {
	if p.ap != nil {
		p.ap.SetVolume(p.effectiveVolume())
	}
}

// changeVolume moves the volume by d, and unmutes: turning it up is asking
// to hear it.
func (p *player) changeVolume(d float64, now time.Time) {
	p.volume = min(max(math.Round((p.volume+d)*100)/100, 0), 1)
	p.muted = false
	p.applyVolume()
	p.idle, p.volAt = now, now
	logf_("volume %.0f%%", p.volume*100)
}

func (p *player) toggleMute(now time.Time) {
	p.muted = !p.muted
	p.applyVolume()
	p.idle, p.volAt = now, now
	if p.muted {
		p.toast("已静音")
	} else {
		p.toast(fmt.Sprintf("音量 %d%%", int(p.volume*100+0.5)))
	}
}

// videoNavKeys step through the folder's videos: the page keys and a
// mouse's back and forward buttons (the arrows seek).
var videoNavKeys = map[ui.Key]int{
	ui.KeyPageUp: -1, ui.KeyPageDown: 1,
	ui.KeyBack: -1, ui.KeyForward: 1,
}

// toggleLoop turns looping on or off, saying so when say is set (the key;
// the tag shows its own state).
func (p *player) toggleLoop(now time.Time, say bool) {
	p.loop = !p.loop
	p.idle = now
	logf_("loop %v", p.loop)
	if !say {
		return
	}
	if p.loop {
		p.toast("循环播放：开")
	} else {
		p.toast("循环播放：关")
	}
}

// toggleTopmost keeps the window above the others, for a clip watched
// beside work.
func (p *player) toggleTopmost() {
	if p.win == nil {
		return
	}
	p.topmost = !p.topmost
	p.win.SetAlwaysOnTop(p.topmost)
	if p.topmost {
		p.toast("窗口置顶：开")
	} else {
		p.toast("窗口置顶：关")
	}
}

// zAfter is where SetWindowPos puts the window back in the z-order.
func (p *player) zAfter() uintptr {
	if p.topmost {
		return hwndTop
	}
	return hwndNotTop
}

// windowTitle is what the taskbar and Alt+Tab call the window: the file.
func windowTitle(path string) string {
	if path == "" {
		return "Cupbox"
	}
	return filepath.Base(path) + " - Cupbox"
}

func (p *player) setTitle() {
	if p.win == nil {
		return
	}
	if p.empty {
		p.win.SetTitle("Cupbox")
		return
	}
	p.win.SetTitle(windowTitle(p.sourcePath))
}

// scaleWindow makes the window k times larger about its centre, keeping
// its shape: Ctrl with the wheel, for a small clip that should be bigger
// without going fullscreen.
func (p *player) scaleWindow(k float64) {
	if p.win == nil || p.full || p.empty {
		return
	}
	hwnd := p.win.NativeHandle()
	r, ok := windowRect(hwnd)
	work, ok2 := workAreaOf(hwnd)
	cw, ch := p.win.ContentSize()
	if !ok || !ok2 || cw <= 0 || ch <= 0 {
		return
	}
	rw, rh := float64(r.Right-r.Left), float64(r.Bottom-r.Top)
	if rw <= 0 || rh <= 0 {
		return
	}
	s := rw / float64(cw) // screen pixels to a DIP
	nw, nh := scaledSize(rw, rh, k, 320*s, float64(work.Right-work.Left), float64(work.Bottom-work.Top))
	if math.Abs(nw-rw) < 1 {
		return
	}
	wasFit := p.photoIsFit()
	p.win.SetContentSize(int(nw/s+0.5), int(nh/s+0.5))
	cx, cy := (r.Left+r.Right)/2, (r.Top+r.Bottom)/2
	if nr, ok := windowRect(hwnd); ok {
		w, h := nr.Right-nr.Left, nr.Bottom-nr.Top
		setWindowPos(hwnd, 0, cx-w/2, cy-h/2, 0, 0, swpNoSize|swpNoZOrder|swpNoActivate)
	}
	p.keepOnScreen()
	p.refitPhoto(wasFit)
}

// scaledSize is w×h made k times larger, its shape kept, no narrower than
// minW and no larger than the work area maxW×maxH.
func scaledSize(w, h, k, minW, maxW, maxH float64) (float64, float64) {
	nw := w * k
	nw = min(max(nw, minW), maxW)
	nh := nw * h / w
	if nh > maxH {
		nh = maxH
		nw = nh * w / h
	}
	return nw, nh
}

// photoIsFit reports whether a picture is shown whole, as it opens: a
// window that changes size shows it whole again.
func (p *player) photoIsFit() bool {
	return p.photo != nil && p.zoom > 0 && p.in.w > 0 &&
		math.Abs(float64(p.zoom-p.photoFit(p.in.w, p.in.h))) < 0.005
}

// commonKeys are the keys that do the same for a video and a picture:
// help, fullscreen, keeping on top, and Ctrl with the wheel for the size
// of the window. The wheel it used is taken, so that it does not zoom or
// change the volume too.
func (p *player) commonKeys(now time.Time) {
	in := p.in
	if in.Pressed(ui.KeyF1) || in.Pressed(ui.KeySlash) || in.Pressed(ui.KeyH) {
		p.help = !p.help
		p.idle = now
	}
	if p.empty {
		return
	}
	if in.Pressed(ui.KeyF) || in.Pressed(ui.KeyEnter) {
		p.dragWin = false
		p.toggleFullscreen()
		p.idle = now
	}
	if in.Pressed(ui.KeyT) {
		p.toggleTopmost()
	}
	if _, dy := in.Wheel(); dy != 0 && in.mods&ui.Ctrl != 0 {
		in.wheelY = 0
		p.scaleWindow(math.Pow(1.1, -float64(dy)/100))
		p.idle = now
	}
	if in.mods&ui.Ctrl != 0 {
		switch {
		case in.Pressed(ui.KeyEqual):
			p.scaleWindow(1.1)
		case in.Pressed(ui.KeyMinus):
			p.scaleWindow(1 / 1.1)
		}
	}
}

// navKey reports the step the navigation keys ask for this frame: ±1 for
// a press, and again every navRepeat while one is held past navHoldDelay.
// keys pairs each key with its direction.
func (p *player) navKey(now time.Time, keys map[ui.Key]int) int {
	for k, dir := range keys {
		if p.in.Pressed(k) {
			p.navHeld, p.navKeyDown, p.navAt = true, k, now.Add(navHoldDelay)
			return dir
		}
	}
	if p.navHeld {
		if !p.in.Down(p.navKeyDown) {
			p.navHeld = false
			return 0
		}
		if !now.Before(p.navAt) {
			p.navAt = now.Add(navRepeat)
			return keys[p.navKeyDown]
		}
	}
	return 0
}

const (
	navHoldDelay = 380 * time.Millisecond
	navRepeat    = 110 * time.Millisecond
)

// folderKind is the kind the navigation steps through from what is shown.
func (p *player) folderKind() mediaKind {
	if p.photo != nil {
		return kindPicture
	}
	return kindVideo
}

// folder is the list of the file on screen's folder, listed now if the
// listing that started when it opened has not come in.
func (p *player) folder() *folderList {
	if p.sourcePath == "" {
		return nil
	}
	kind := p.folderKind()
	p.adoptFolder()
	if !p.list.matches(p.sourcePath, kind) {
		p.list = listFolder(filepath.Dir(p.sourcePath), kind)
	}
	return p.list
}

// prepareFolder lists the folder of the file just opened on a goroutine,
// so that the first arrow press needs no listing, and then reads the
// pictures on either side.
func (p *player) prepareFolder() {
	path, kind := p.sourcePath, p.folderKind()
	if path == "" || p.list.matches(path, kind) {
		p.preloadAround()
		return
	}
	go func() {
		// Right after start the cores have a window and a GPU to bring
		// up: the folder can wait that long.
		if d := 400*time.Millisecond - time.Since(t0); d > 0 {
			time.Sleep(d)
		}
		l := listFolder(filepath.Dir(path), kind)
		p.mu.Lock()
		p.listed = l
		ctx := p.ctx
		p.mu.Unlock()
		if ctx != nil {
			ctx.Invalidate()
		}
	}()
}

// adoptFolder takes a listing that came in from prepareFolder.
func (p *player) adoptFolder() {
	p.mu.Lock()
	l := p.listed
	p.listed = nil
	p.mu.Unlock()
	if l == nil {
		return
	}
	if l.matches(p.sourcePath, p.folderKind()) {
		p.list = l
		p.preloadAround()
	}
}

// preloadAround reads the pictures next to the one on screen, the next one
// first, and forgets the others.
func (p *player) preloadAround() {
	if p.photo == nil || !p.list.matches(p.sourcePath, kindPicture) {
		return
	}
	i := p.list.index(p.sourcePath)
	if i < 0 {
		return
	}
	keep := []string{p.sourcePath}
	for _, j := range []int{i + 1, i - 1} {
		if j >= 0 && j < len(p.list.paths) {
			keep = append(keep, p.list.paths[j])
		}
	}
	p.cache.keep(keep...)
	for _, path := range keep[1:] {
		p.cache.load(path, true)
	}
}

// navigate opens the file step places along in the folder (to the first
// or last with toEnd), skipping files that do not open.
func (p *player) navigate(step int, toEnd bool) {
	l := p.folder()
	if l == nil || len(l.paths) == 0 {
		return
	}
	i := l.index(p.sourcePath)
	j := i + step
	if toEnd {
		j = 0
		if step > 0 {
			j = len(l.paths) - 1
		}
	} else if i < 0 && step > 0 {
		j = 0
	}
	what := "个视频"
	if l.kind == kindPicture {
		what = "张"
	}
	if j == i {
		return
	}
	for skipped := 0; skipped < len(l.paths); skipped++ {
		if j < 0 {
			p.toast("已是第一" + what)
			return
		}
		if j >= len(l.paths) {
			p.toast("已是最后一" + what)
			return
		}
		err := p.openSibling(l.paths[j])
		if err == nil {
			return
		}
		logf_("navigate: %s: %v", l.paths[j], err)
		p.toast("跳过打不开的 " + filepath.Base(l.paths[j]))
		if toEnd {
			step = -step // from the end, look back inwards
			toEnd = false
		}
		if step == 0 {
			return
		}
		j += sign(step)
	}
}

// openSibling opens a neighbour from the folder in the same window.
func (p *player) openSibling(path string) error {
	if kindOf(path) == kindPicture {
		ld := p.cache.load(path, false)
		<-ld.done
		if ld.err != nil {
			p.cache.keep(p.sourcePath)
			return ld.err
		}
		p.showPhoto(ld.ph, true)
		return nil
	}
	return p.load(path)
}

// rotatePhoto turns the picture a quarter clockwise (or back), shown whole
// again. Only the view turns: the file is not touched.
func (p *player) rotatePhoto(back bool) {
	if p.photo == nil {
		return
	}
	if back {
		p.photoRot = (p.photoRot + 3) % 4
	} else {
		p.photoRot = (p.photoRot + 1) % 4
	}
	p.zoom, p.zoomTarget = 0, 0
	p.panX, p.panY, p.panning = 0, 0, false
	p.zoomFlash = time.Now()
	p.toast(fmt.Sprintf("旋转 %d°", p.photoRot*90))
}
