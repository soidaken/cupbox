package main

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

// Pictures open in one fixed 4:3 window, whatever their size: the whole
// picture is fitted inside it, so every pixel shows, and the window does
// not jump about from one file to the next.
const (
	photoBoxW = 960
	photoBoxH = 720
)

// photoNudge is how long a window keeps painting after a picture opens: it
// covers the surface swap of a window resized by the picture, and the frame
// at which MYGO_GPU=lateGPU swaps in the GPU renderer.
const photoNudge = 450 * time.Millisecond

// photoWindowSize is that window, shrunk evenly when the screen is small.
func photoWindowSize() (int, int) {
	return fitToScreen(photoBoxW, photoBoxH)
}

// photoFit is the scale that shows the whole picture in a window.
func photoFitScale(iw, ih int, w, h float32) float32 {
	if iw <= 0 || ih <= 0 || w <= 0 || h <= 0 {
		return 1
	}
	return min(w/float32(iw), h/float32(ih))
}

// photoSize is the picture's size as shown: turned a quarter, its width
// and height trade places.
func (p *player) photoSize() (int, int) {
	if p.photo == nil {
		return 0, 0
	}
	if p.photoRot%2 == 1 {
		return p.photo.h, p.photo.w
	}
	return p.photo.w, p.photo.h
}

func (p *player) photoFit(w, h float32) float32 {
	if p.photo == nil {
		return 1
	}
	iw, ih := p.photoSize()
	return photoFitScale(iw, ih, w, h)
}

// photoZoomRange is how far the wheel goes: out to the whole picture (or
// its own size, for a picture smaller than the window), and sixteen times
// past that in.
func (p *player) photoZoomRange(w, h float32) (float32, float32) {
	fit := p.photoFit(w, h)
	return min(fit, 1), max(fit, 1) * 16
}

func (p *player) initPhotoZoom(w, h float32) {
	if p.photo == nil || p.zoom > 0 {
		return
	}
	fit := p.photoFit(w, h)
	iw, ih := p.photoSize()
	p.zoom, p.zoomTarget = fit, fit
	p.zoomX, p.zoomY = w/2, h/2
	p.zoomU, p.zoomV = float64(iw)/2, float64(ih)/2
	p.panX, p.panY = 0, 0
}

// photoZoomTo aims the zoom at target, keeping the picture point under
// ax, ay where it is while the scale glides there.
func (p *player) photoZoomTo(target, ax, ay, w, h float32) {
	if p.photo == nil || p.zoom <= 0 {
		return
	}
	lo, hi := p.photoZoomRange(w, h)
	p.zoomTarget = min(max(target, lo), hi)
	iw, ih := p.photoSize()
	p.zoomX, p.zoomY = ax, ay
	p.zoomU = float64(ax-(w/2+p.panX))/float64(p.zoom) + float64(iw)/2
	p.zoomV = float64(ay-(h/2+p.panY))/float64(p.zoom) + float64(ih)/2
}

// settlePhotoZoom puts the anchored point back under the pointer at the
// scale the frame reached.
func (p *player) settlePhotoZoom(w, h float32) {
	if p.photo == nil || p.zoom <= 0 {
		return
	}
	iw, ih := p.photoSize()
	p.panX = p.zoomX - w/2 - float32((p.zoomU-float64(iw)/2)*float64(p.zoom))
	p.panY = p.zoomY - h/2 - float32((p.zoomV-float64(ih)/2)*float64(p.zoom))
	p.clampPhotoPan(w, h)
}

// clampPhotoPan keeps the picture from being dragged away from the window:
// centred when it fits, and with an edge never past the window's edge.
func (p *player) clampPhotoPan(w, h float32) {
	if p.photo == nil {
		return
	}
	iw, ih := p.photoSize()
	dw := float32(iw) * p.zoom
	dh := float32(ih) * p.zoom
	if dw <= w {
		p.panX = 0
	} else {
		p.panX = min(max(p.panX, (w-dw)/2), (dw-w)/2)
	}
	if dh <= h {
		p.panY = 0
	} else {
		p.panY = min(max(p.panY, (h-dh)/2), (dh-h)/2)
	}
}

// photoOverflows reports whether the picture is larger than the window,
// and a drag should move the picture rather than the window.
func (p *player) photoOverflows(w, h float32) bool {
	if p.photo == nil || p.zoom <= 0 {
		return false
	}
	iw, ih := p.photoSize()
	return float32(iw)*p.zoom > w+0.5 || float32(ih)*p.zoom > h+0.5
}

// togglePhotoZoom is Space: one picture pixel to one screen pixel, and
// back to the whole picture.
func (p *player) togglePhotoZoom(w, h float32) {
	if p.photo == nil || p.zoom <= 0 {
		return
	}
	target := float32(1)
	if math.Abs(float64(p.zoomTarget)-1) < 0.01 {
		target = p.photoFit(w, h)
	}
	p.photoZoomTo(target, w/2, h/2, w, h)
	p.zoomFlash = time.Now()
}

func (p *player) startPhotoPan(x, y float32) {
	p.panning = true
	p.panTX, p.panTY = x, y
	p.panBX, p.panBY = p.panX, p.panY
	p.zoomTarget = p.zoom // a drag stops the zoom gliding
}

// easePhotoZoom closes a share of the distance each frame, so the wheel
// gives a glide rather than a jump, whichever rate it is called at.
func easePhotoZoom(cur, target float32, dt time.Duration) float32 {
	if cur == target {
		return target
	}
	if dt <= 0 {
		dt = 16 * time.Millisecond
	}
	dt = min(dt, 50*time.Millisecond)
	k := 1 - math.Exp(-float64(dt)/float64(55*time.Millisecond))
	next := float32(float64(cur) + float64(target-cur)*k)
	if math.Abs(float64(target-next)) < 0.0005*math.Abs(float64(target)) {
		return target
	}
	return next
}

// photoNavKeys step through the folder's pictures: the arrows, the page
// keys and a mouse's back and forward buttons.
var photoNavKeys = map[ui.Key]int{
	ui.KeyLeft: -1, ui.KeyRight: 1,
	ui.KeyPageUp: -1, ui.KeyPageDown: 1,
	ui.KeyBack: -1, ui.KeyForward: 1,
}

// updatePhoto runs the picture's own input: the folder, Space and the
// wheel for the zoom, a drag for the picture, and the GIF's frames.
func (p *player) updatePhoto(now time.Time, over bool, x, y, w, h float32) {
	if step := p.navKey(now, photoNavKeys); step != 0 {
		p.navigate(step, false)
		p.idle = now
	}
	if p.in.Pressed(ui.KeyHome) {
		p.navigate(-1, true)
	}
	if p.in.Pressed(ui.KeyEnd) {
		p.navigate(1, true)
	}
	if p.photo == nil {
		return // the folder moved on to a video
	}
	if p.in.Pressed(ui.KeyR) {
		p.rotatePhoto(p.in.mods&ui.Shift != 0)
		p.idle = now
	}
	p.initPhotoZoom(w, h)
	if _, dy := p.in.Wheel(); dy != 0 {
		k := float32(math.Pow(1.2, -float64(dy)/100))
		lo, hi := p.photoZoomRange(w, h)
		target := min(max(p.zoomTarget*k, lo), hi)
		p.photoZoomTo(target, min(max(x, 0), w), min(max(y, 0), h), w, h)
		p.idle, p.zoomFlash = now, now
	}
	if p.in.Pressed(ui.KeySpace) || p.in.Pressed(ui.Key0) {
		p.togglePhotoZoom(w, h)
		p.idle = now
	}
	pill := photoPillRect(ui.Rect{W: w, H: h})
	if p.in.PointerPressed(0) && inRect(x, y, pill) {
		p.togglePhotoZoom(w, h)
		p.idle = now
	}
	if p.zoom != p.zoomTarget {
		dt := now.Sub(p.zoomAt)
		p.zoomAt = now
		p.zoom = easePhotoZoom(p.zoom, p.zoomTarget, dt)
		p.settlePhotoZoom(w, h)
	}
	if p.panning {
		if !p.in.PointerDown(0) {
			p.panning = false
		} else if over {
			p.panX = p.panBX + (x - p.panTX)
			p.panY = p.panBY + (y - p.panTY)
			p.clampPhotoPan(w, h)
		}
	}
	p.advancePhotoGIF(now)
	p.overBar = over && y >= h-barHeight
	p.overUI = over && (y >= h-overlayHeight || y < topBarHeight)
	p.fadeOverlayNow(now, over, x, y, w, h)
}

// advancePhotoGIF puts the next frame of an animation on screen when it is
// due, skipping at most a few if the window was away for a while.
func (p *player) advancePhotoGIF(now time.Time) {
	a := p.photo.anim
	if a == nil || a.stopped {
		return
	}
	if p.photo.nextAt.IsZero() {
		p.photo.nextAt = now.Add(a.delay())
		return
	}
	for i := 0; i < 4 && !now.Before(p.photo.nextAt); i++ {
		if !a.step() {
			p.photo.nextAt = time.Time{}
			return
		}
		p.photo.bm.Update(p.photo.canvas)
		p.photo.nextAt = p.photo.nextAt.Add(a.delay())
		if p.photo.nextAt.Before(now) {
			p.photo.nextAt = now.Add(a.delay())
		}
	}
}

// armPhotoTick wakes the window when the next GIF frame is due: a picture
// with a second between frames should not be drawn sixty times a second.
func (p *player) armPhotoTick() {
	if p.ctx == nil || p.photo == nil || p.photo.anim == nil || p.photo.nextAt.IsZero() {
		return
	}
	p.mu.Lock()
	if p.photoTimer != nil {
		p.mu.Unlock()
		return
	}
	d := max(time.Until(p.photo.nextAt), 5*time.Millisecond)
	p.photoTimer = time.AfterFunc(d, func() {
		p.mu.Lock()
		p.photoTimer = nil
		p.mu.Unlock()
		if p.ctx != nil {
			p.ctx.Invalidate()
		}
	})
	p.mu.Unlock()
}

// photoPillRect is the "空格 1:1" tag at the left of the information line,
// where a click toggles the same thing the key does.
const photoPillWidth = 66

func photoPillRect(r ui.Rect) ui.Rect {
	y := r.Y + r.H - 66
	if r.W < 520 {
		y = r.Y + r.H - 100
	}
	return ui.Rect{X: r.X + 20, Y: y, W: photoPillWidth, H: 18}
}

func (p *player) photoInfoLines() (string, string, string) {
	ph := p.photo
	if ph == nil {
		return "", "", ""
	}
	head := fmt.Sprintf("%s · %d × %d · %s", ph.format, ph.w, ph.h, formatBytes(ph.bytes))
	detail := ph.meta.describe()
	var extra string
	if ph.meta.frames > 1 {
		extra = fmt.Sprintf("%d 帧", ph.meta.frames)
		if ph.meta.fps > 0 {
			extra += fmt.Sprintf(" · %.1f fps", ph.meta.fps)
		}
	}
	return head, detail, extra
}

// photoPosition is "3 / 27": where the picture is among its folder's,
// once the folder is listed and holds more than one.
func (p *player) photoPosition() string {
	if !p.list.matches(p.sourcePath, kindPicture) || len(p.list.paths) < 2 {
		return ""
	}
	i := p.list.index(p.sourcePath)
	if i < 0 {
		return ""
	}
	return fmt.Sprintf("%d / %d", i+1, len(p.list.paths))
}

// drawPhoto paints the picture at its zoom and offset, with the part
// outside the window left out, and the information over it.
func (p *player) drawPhoto(pt *ui.Painter, r ui.Rect) {
	ph := p.photo
	if ph != nil && ph.bm != nil && p.zoom > 0 {
		sw, sh := p.photoSize()
		dw, dh := float32(sw)*p.zoom, float32(sh)*p.zoom
		x := r.X + (r.W-dw)/2 + p.panX
		y := r.Y + (r.H-dh)/2 + p.panY
		if p.photoRot != 0 {
			// Turned: the whole bitmap, drawn upright about the centre of
			// where it shows, and turned there.
			cx, cy := x+dw/2, y+dh/2
			nw, nh := float32(ph.w)*p.zoom, float32(ph.h)*p.zoom
			dst := ui.Rect{X: cx - nw/2, Y: cy - nh/2, W: nw, H: nh}
			pt.Transform(ui.Rotation(float32(90*p.photoRot)), cx, cy, func() {
				pt.ImageRegion(ph.bm, ui.Rect{}, dst, ui.ImageOptions{})
			})
		} else {
			iw, ih := float32(ph.w), float32(ph.h)
			x0, x1 := max(x, r.X), min(x+dw, r.X+r.W)
			y0, y1 := max(y, r.Y), min(y+dh, r.Y+r.H)
			if x1 > x0 && y1 > y0 {
				// An SVG is drawn with more pixels than it declares, so the
				// part taken from the bitmap is scaled back to its own size.
				kx, ky := float32(ph.pixW)/iw, float32(ph.pixH)/ih
				src := ui.Rect{
					X: (x0 - x) / p.zoom * kx,
					Y: (y0 - y) / p.zoom * ky,
					W: (x1 - x0) / p.zoom * kx,
					H: (y1 - y0) / p.zoom * ky,
				}
				dst := ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
				pt.ImageRegion(ph.bm, src, dst, ui.ImageOptions{})
			}
		}
	}
	if p.bar > 0 {
		p.drawTopBar(pt, r, p.bar, p.sourcePath, mutedSpans(p.photoPosition(), p.bar))
		p.drawPhotoInfo(pt, r)
	}
}

func (p *player) drawPhotoInfo(pt *ui.Painter, r ui.Rect) {
	a := p.bar
	pt.FillGradient(ui.Rect{X: r.X, Y: r.Y + r.H - overlayHeight, W: r.W, H: overlayHeight},
		ui.LinearGradient{From: ui.RGBA(0, 0, 0, 0), To: ui.RGBA(0, 0, 0, 0.62*a), Angle: 180}, 0)

	const inset = 20
	head, detail, extra := p.photoInfoLines()

	// A narrow window cannot hold the tag, the zoom and a long line side by
	// side: there the tag takes its own row and the details use two.
	narrow := r.W < 520
	top := r.Y + r.H - 66
	lineTop := top + 1
	reserve := float32(photoPillWidth) + 8
	var rows []string
	if narrow {
		top = r.Y + r.H - 100
		lineTop = top + 22
		reserve = 0
		rows = []string{head, detail, extra}
	} else {
		rows = []string{head + " · " + detail, extra}
	}

	pill := photoPillRect(r)
	atOne := math.Abs(float64(p.zoomTarget)-1) < 0.01
	fill, edge, ink := ui.Color{}, ui.RGBA(255, 255, 255, 0.24*a), ui.RGBA(255, 255, 255, 0.52*a)
	if atOne {
		// Filled yellow, with a dark edge so that the tag still reads on a
		// bright picture.
		fill, ink = ui.RGBA(255, 214, 10, 0.92*a), ui.RGBA(20, 18, 0, 0.92*a)
		edge = ui.RGBA(0, 0, 0, 0.28*a)
	}
	pt.Fill(pill, fill, pill.H/2)
	pt.Stroke(pill, edge, pill.H/2, 1)
	tag := ui.Span{Text: "空格 1:1", Size: 11, Weight: 600, Color: ink}
	tw, th := pt.MeasureText(0, tag)
	if tw > pill.W-8 {
		tag.Size *= (pill.W - 8) / tw
		tw, th = pt.MeasureText(0, tag)
	}
	pt.RichText(pill.X+(pill.W-tw)/2, pill.Y+(pill.H-th)/2, 0, tag)

	flash := 1 - float32(time.Since(p.zoomFlash))/float32(700*time.Millisecond)
	flash = min(max(flash, 0), 1)
	zoom := fmt.Sprintf("%d%%", int(p.zoom*100+0.5))
	if p.photoRot != 0 {
		zoom = fmt.Sprintf("%d° · %s", p.photoRot*90, zoom)
	}
	zspan := ui.Span{Text: zoom, Size: 12, Color: ui.RGBA(255, 255, 255, (0.45+0.45*flash)*a)}
	zw, _ := pt.MeasureText(0, zspan)
	zshadow := zspan
	zshadow.Color = ui.RGBA(0, 0, 0, 0.5*a)
	pt.RichText(r.X+r.W-inset-zw+1, top+2, 0, zshadow)
	pt.RichText(r.X+r.W-inset-zw, top+1, 0, zspan)

	for i, line := range rows {
		if line == "" {
			continue
		}
		spans := []ui.Span{{Text: line, Size: 12, Color: ui.RGBA(255, 255, 255, 0.78*a)}}
		mw, _ := pt.MeasureText(0, spans...)
		if available := r.W - 2*(inset+reserve); mw > available && available > 0 {
			shrink := available / mw
			for k := range spans {
				spans[k].Size *= shrink
			}
			mw, _ = pt.MeasureText(0, spans...)
		}
		x, y := r.X+(r.W-mw)/2, lineTop+float32(i)*19
		shadow := make([]ui.Span, len(spans))
		for k, sp := range spans {
			sp.Color = ui.RGBA(0, 0, 0, 0.5*a)
			shadow[k] = sp
		}
		pt.RichText(x+1, y+1, 0, shadow...)
		pt.RichText(x, y, 0, spans...)
	}
}

// photoPointerDown decides what a press does to a picture: the right
// button always moves the window, the left one pans a picture zoomed past
// the window, and a picture that fits moves the window as video does.
func (p *player) photoPointerDown(ev ui.InputEvent) {
	now := time.Now()
	p.idle = now
	if ev.Button == 1 {
		if c, ok := p.pointerScreen(ev); ok {
			p.startWindowDrag(c, ev.Button)
		}
		return
	}
	if ev.Button != 0 {
		return
	}
	if now.Sub(p.lastTap) < 400*time.Millisecond {
		p.dragWin, p.panning = false, false
		p.toggleFullscreen()
	} else if inRect(ev.X, ev.Y, photoPillRect(ui.Rect{W: p.in.w, H: p.in.h})) {
		// The pill toggles the zoom in updatePhoto, where the click lands.
	} else if p.photoOverflows(p.in.w, p.in.h) {
		p.startPhotoPan(ev.X, ev.Y)
	} else if c, ok := p.pointerScreen(ev); ok {
		p.startWindowDrag(c, ev.Button)
	}
	p.lastTap = now
}

// showPhoto puts a picture on screen in place of a video or another
// picture, releasing the decoder, the sound and the old picture. A picture
// from the folder (sibling) keeps the window as it is; otherwise the
// window takes the picture box's size.
func (p *player) showPhoto(ph *photo, sibling bool) {
	p.closeMedia()
	p.img, p.bm, p.cpuBm, p.gpuBm = nil, nil, nil, nil
	p.endingBM = nil
	wasPhoto := p.photo != nil
	p.photo = ph
	p.photoRot = 0
	p.sourcePath = ph.path
	p.empty, p.eof, p.eofAt = false, false, time.Time{}
	p.paused, p.stepping = false, false
	p.zoom, p.zoomTarget = 0, 0
	p.panX, p.panY, p.panning = 0, 0, false
	if !sibling {
		p.bar, p.idle = 1, time.Now()
	}
	// Keep painting for a moment: a window resized by the opening picture
	// asks for its new surface, and a frame or two more makes sure the
	// picture lands on it rather than a blank window.
	p.nudgeUntil = time.Now().Add(photoNudge)
	if !(sibling && wasPhoto) {
		if p.full {
			p.toggleFullscreen()
		}
		if p.win != nil {
			w, h := photoWindowSize()
			p.win.SetContentSize(w, h)
			p.keepOnScreen()
		}
		p.raise()
	}
	p.cache.put(ph)
	p.setTitle()
	p.prepareFolder()
	logf_("picture: %s %dx%d, %s, %s", ph.path, ph.w, ph.h, ph.format, ph.meta.describe())
}
