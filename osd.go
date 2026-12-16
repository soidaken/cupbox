package main

import (
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"
)

// topBarHeight is the scrim at the top of the overlay: the file's name on
// the left, what it is on the right.
const topBarHeight = 56

// mutedSpans is a quiet line of text for the right of the top bar.
func mutedSpans(s string, a float32) []ui.Span {
	if s == "" {
		return nil
	}
	return []ui.Span{{Text: s, Size: 12, Color: ui.RGBA(255, 255, 255, 0.70*a)}}
}

// drawTopBar paints the top of the overlay: a scrim, the name of path on
// the left and right on the right. The name gives way when the window is
// narrow: it is cut short with an ellipsis rather than run under the rest.
func (p *player) drawTopBar(pt *ui.Painter, r ui.Rect, a float32, path string, right []ui.Span) {
	if a <= 0 || path == "" {
		return
	}
	pt.FillGradient(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: topBarHeight},
		ui.LinearGradient{From: ui.RGBA(0, 0, 0, 0.55*a), To: ui.RGBA(0, 0, 0, 0), Angle: 180}, 0)
	const inset, top = 20, 14
	y := r.Y + top - (1-a)*6
	rw := float32(0)
	if len(right) > 0 {
		var rh float32
		rw, rh = pt.MeasureText(0, right...)
		if rw > r.W*0.55 {
			k := r.W * 0.55 / rw
			for i := range right {
				right[i].Size *= k
			}
			rw, rh = pt.MeasureText(0, right...)
		}
		drawShadowed(pt, r.X+r.W-inset-rw, y+(17-rh)/2+1, right, a)
	}
	name := ui.Span{Text: filepath.Base(path), Size: 13, Weight: 600, Color: ui.RGBA(255, 255, 255, 0.92*a)}
	room := r.W - 2*inset - rw - 16
	if room < 40 {
		return
	}
	name.Text = ellipsize(pt, name, room)
	drawShadowed(pt, r.X+inset, y, []ui.Span{name}, a)
}

// drawShadowed writes spans at x, y over a one-pixel shadow, which keeps
// them readable on a white picture.
func drawShadowed(pt *ui.Painter, x, y float32, spans []ui.Span, a float32) {
	shadow := make([]ui.Span, len(spans))
	for i, s := range spans {
		s.Color = ui.RGBA(0, 0, 0, 0.55*a)
		shadow[i] = s
	}
	pt.RichText(x+1, y+1, 0, shadow...)
	pt.RichText(x, y, 0, spans...)
}

// ellipsize cuts s's text short with "…" until it fits in w.
func ellipsize(pt *ui.Painter, s ui.Span, w float32) string {
	if tw, _ := pt.MeasureText(0, s); tw <= w {
		return s.Text
	}
	runes := []rune(s.Text)
	lo, hi := 0, len(runes)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		t := s
		t.Text = string(runes[:mid]) + "…"
		if tw, _ := pt.MeasureText(0, t); tw <= w {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return string(runes[:lo]) + "…"
}

// drawToast paints the toast, a dark pill below the top bar.
func (p *player) drawToast(pt *ui.Painter, r ui.Rect, now time.Time) {
	a := p.toastAlpha(now)
	if a <= 0 {
		return
	}
	span := ui.Span{Text: p.toastText, Size: 13, Weight: 600, Color: ui.RGBA(255, 255, 255, 0.95*a)}
	tw, th := pt.MeasureText(0, span)
	if tw > r.W-48 {
		span.Text = ellipsize(pt, span, r.W-48)
		tw, th = pt.MeasureText(0, span)
	}
	bw, bh := tw+28, th+14
	box := ui.Rect{X: r.X + (r.W-bw)/2, Y: r.Y + 52 - (1-a)*6, W: bw, H: bh}
	pt.Fill(box, ui.RGBA(18, 18, 22, 0.82*a), bh/2)
	pt.Stroke(box, ui.RGBA(255, 255, 255, 0.10*a), bh/2, 1)
	pt.RichText(box.X+14, box.Y+7, 0, span)
}

// helpRows are the keys the help panel lists for what is on screen.
func (p *player) helpRows() [][2]string {
	switch {
	case p.photo != nil:
		return [][2]string{
			{"← →  PgUp PgDn", "上一张 / 下一张（按住连续翻）"},
			{"Home  End", "第一张 / 最后一张"},
			{"滚轮", "以指针为中心缩放"},
			{"空格  0", "适应窗口 ↔ 1:1"},
			{"左键拖动", "放大后平移，否则移动窗口"},
			{"右键拖动", "移动窗口"},
			{"R  Shift+R", "顺时针 / 逆时针旋转 90°"},
			{"双击  F  Enter", "全屏"},
			{"Ctrl+滚轮", "调整窗口大小"},
			{"T", "窗口置顶"},
			{"Esc", "退出全屏 / 关闭"},
		}
	case p.empty:
		return [][2]string{
			{"拖入文件", "播放视频或查看图片"},
			{"空格", "重新播放刚才的视频"},
			{"PgUp  PgDn", "上一个 / 下一个视频"},
			{"Esc", "关闭"},
		}
	}
	return [][2]string{
		{"空格", "播放 / 暂停"},
		{"← →", "后退 / 前进 2 秒（按住连跳）"},
		{"A  D", "上一帧 / 下一帧（按住加速扫描）"},
		{"↑ ↓  滚轮", "音量"},
		{"M", "静音"},
		{"L", "循环播放开关"},
		{"PgUp  PgDn", "上一个 / 下一个视频"},
		{"双击  F  Enter", "全屏"},
		{"Ctrl+滚轮", "调整窗口大小"},
		{"T", "窗口置顶"},
		{"右键拖动", "移动窗口"},
		{"Esc", "退出全屏 / 关闭"},
	}
}

// drawHelp paints the list of keys in a panel over the picture, scaled
// down to fit a small window.
func (p *player) drawHelp(pt *ui.Painter, r ui.Rect) {
	rows := p.helpRows()
	const keySize, textSize, rowGap, colGap, pad = 13, 13, 9, 22, 22
	keyW, textW := float32(0), float32(0)
	var rowH float32
	for _, row := range rows {
		kw, kh := pt.MeasureText(0, ui.Span{Text: row[0], Size: keySize, Weight: 600})
		tw, _ := pt.MeasureText(0, ui.Span{Text: row[1], Size: textSize})
		keyW, textW, rowH = max(keyW, kw), max(textW, tw), max(rowH, kh)
	}
	title := ui.Span{Text: "快捷键", Size: 15, Weight: 700, Color: ui.RGBA(255, 255, 255, 0.95)}
	_, titleH := pt.MeasureText(0, title)
	foot := ui.Span{Text: "F1 / Esc 关闭", Size: 11, Color: ui.RGBA(255, 255, 255, 0.40)}
	_, footH := pt.MeasureText(0, foot)
	w := pad*2 + keyW + colGap + textW
	h := pad*2 + titleH + 14 + float32(len(rows))*(rowH+rowGap) - rowGap + 14 + footH
	k := min(1, (r.W-24)/w, (r.H-24)/h)
	if k <= 0.3 {
		return
	}
	box := ui.Rect{X: r.X + (r.W-w*k)/2, Y: r.Y + (r.H-h*k)/2, W: w * k, H: h * k}
	pt.Fill(r, ui.RGBA(0, 0, 0, 0.35), 0)
	pt.Fill(box, ui.RGBA(16, 16, 20, 0.92), 14*k)
	pt.Stroke(box, ui.RGBA(255, 255, 255, 0.08), 14*k, 1)
	x, y := box.X+pad*k, box.Y+pad*k
	title.Size *= k
	pt.RichText(x, y, 0, title)
	y += (titleH + 14) * k
	for _, row := range rows {
		pt.RichText(x, y, 0, ui.Span{Text: row[0], Size: keySize * k, Weight: 600, Color: ui.RGBA(255, 214, 10, 0.95)})
		pt.RichText(x+(keyW+colGap)*k, y, 0, ui.Span{Text: row[1], Size: textSize * k, Color: ui.RGBA(255, 255, 255, 0.82)})
		y += (rowH + rowGap) * k
	}
	y += (14 - rowGap) * k
	foot.Size *= k
	pt.RichText(x, y, 0, foot)
}

// drawPauseGlyph paints the two bars of "paused" with their right edge at
// x, centred on cy.
func drawPauseGlyph(pt *ui.Painter, x, cy, a float32) {
	const bw, bh, gap = 3.5, 12, 3.5
	c := ui.RGBA(255, 255, 255, 0.92*a)
	pt.Fill(ui.Rect{X: x - bw, Y: cy - bh/2, W: bw, H: bh}, c, 1)
	pt.Fill(ui.Rect{X: x - 2*bw - gap, Y: cy - bh/2, W: bw, H: bh}, c, 1)
}

// drawTimeTip paints the time under the pointer, its bottom at bottom:
// while the bar is dragged, and while the pointer only hovers over it.
func drawTimeTip(pt *ui.Painter, r ui.Rect, x, bottom float32, label string, a float32) {
	span := []ui.Span{{Text: label, Size: 11, Weight: 600, Color: ui.RGBA(255, 255, 255, 0.95*a)}}
	lw, lh := pt.MeasureText(0, span...)
	bw, bh := lw+18, lh+10
	bx := x - bw/2
	bx = min(max(bx, r.X+8), r.X+r.W-8-bw)
	by := bottom - bh
	pt.Fill(ui.Rect{X: bx, Y: by, W: bw, H: bh}, ui.RGBA(0, 0, 0, 0.72*a), bh/2)
	pt.RichText(bx+9, by+5, 0, span...)
}
