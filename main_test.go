package main

import (
	"testing"
	"time"

	"cupbox/decoder"

	"github.com/egoist/mygo/ui"
)

func TestOverlayTarget(t *testing.T) {
	cases := []struct {
		name     string
		inside   bool
		overUI   bool
		dragging bool
		idle     time.Duration
		want     float32
	}{
		{"pointer over the bar stays, however long", true, true, false, time.Hour, 1},
		{"just moved, inside the window", true, false, false, 0, 1},
		{"just short of the delay", true, false, false, hideAfter - time.Millisecond, 1},
		{"rested inside the window", true, false, false, hideAfter + time.Millisecond, 0},
		{"left immediately after moving", false, false, false, 0, 0},
		{"old hover coordinates outside", false, true, false, 0, 0},
		{"dragging outside the window", false, false, true, time.Hour, 1},
	}
	for _, c := range cases {
		if got := overlayTarget(c.inside, c.overUI, c.dragging, c.idle); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestOverlayFade(t *testing.T) {
	for _, fps := range []int{24, 30, 60, 144} {
		dt := time.Second / time.Duration(fps)
		alpha := float32(0)
		for elapsed := time.Duration(0); elapsed < 150*time.Millisecond; elapsed += dt {
			alpha = fadeOverlay(alpha, 1, dt)
		}
		if alpha != 1 {
			t.Fatalf("%d fps: fade-in did not settle: %v", fps, alpha)
		}
		for elapsed := time.Duration(0); elapsed < 250*time.Millisecond; elapsed += dt {
			alpha = fadeOverlay(alpha, 0, dt)
		}
		if alpha != 0 {
			t.Fatalf("%d fps: fade-out did not settle: %v", fps, alpha)
		}
	}
}

func TestSeekTrack(t *testing.T) {
	for _, c := range []struct{ x, want float64 }{{0, 0}, {20, 0}, {500, .5}, {980, 1}, {1000, 1}} {
		if got := seekFraction(float32(c.x), 1000); got != c.want {
			t.Errorf("x=%v: got %v, want %v", c.x, got, c.want)
		}
	}
}

func TestChooseClock(t *testing.T) {
	cases := []struct {
		name     string
		audioPos time.Duration
		late     bool
		since    time.Duration
		want     clockChoice
	}{
		{"the sound plays", 100 * time.Millisecond, false, 0, clockSound},
		{"the sound has not started yet", 0, false, 100 * time.Millisecond, clockWait},
		{"still inside the grace", 0, false, audioStartGrace - time.Millisecond, clockWait},
		{"the grace is over", 0, false, audioStartGrace, clockPicture},
		{"the sound is late, whatever it reports", 0, true, time.Second, clockPicture},
		{"the sound joined but has to be skipped first", 100 * time.Millisecond, true, time.Second, clockPicture},
	}
	for _, c := range cases {
		if got := chooseClock(c.audioPos, c.late, c.since); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMovedFar(t *testing.T) {
	cases := []struct {
		name         string
		x, y, ax, ay float32
		want         bool
	}{
		{"a pixel of jitter", 101, 100, 100, 100, false},
		{"four pixels", 104, 100, 100, 100, false},
		{"exactly the threshold", 105, 100, 100, 100, false},
		{"past the threshold", 106, 100, 100, 100, true},
		{"diagonal past it", 104, 104, 100, 100, true},
	}
	for _, c := range cases {
		if got := movedFar(c.x, c.y, c.ax, c.ay); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMediaInfoLines(t *testing.T) {
	info := decoder.Info{FPS: 30, Width: 1920, Height: 1080, HasAudio: true, VideoBitRate: 5707475, AudioBitRate: 68975}
	lines, decode := mediaInfoLines(info)
	if decode != "软解" {
		t.Fatalf("decode marker = %q, want 软解", decode)
	}
	if want := "30.00 fps · 原始 1920×1080"; lines[0] != want {
		t.Fatalf("first line = %q, want %q", lines[0], want)
	}
	if want := "视频 5.71 Mbps · 音频 69 kbps"; lines[1] != want {
		t.Fatalf("second line = %q, want %q", lines[1], want)
	}

	info.HW = "d3d11va"
	if _, decode := mediaInfoLines(info); decode != "硬解" {
		t.Fatalf("decode marker = %q, want 硬解", decode)
	}
}

func TestLoopTagRect(t *testing.T) {
	r := ui.Rect{W: 1280, H: 720}
	tag := loopTagRect(r)
	if !inRect(tag.X+tag.W/2, tag.Y+tag.H/2, tag) {
		t.Fatal("the middle of the tag is not in it")
	}
	if tag.Y+tag.H > r.H-barHeight {
		t.Fatalf("tag %+v reaches into the bar", tag)
	}
	if tag.Y < r.H-overlayHeight {
		t.Fatalf("tag %+v sits above the overlay", tag)
	}
	if inRect(tag.X+tag.W+1, tag.Y+tag.H/2, tag) {
		t.Fatal("a point right of the tag counts as inside it")
	}
}

func TestFrameLabel(t *testing.T) {
	p := &player{info: decoder.Info{FPS: 8, Frames: 32}}
	cases := []struct {
		pts  time.Duration
		want string
	}{
		{0, "1 / 32"},
		{125 * time.Millisecond, "2 / 32"},
		{3875 * time.Millisecond, "32 / 32"},
		{9 * time.Second, "32 / 32"}, // past the end: stays on the last frame
	}
	for _, c := range cases {
		p.shownPTS = c.pts
		if got := p.frameLabel(); got != c.want {
			t.Errorf("%v: got %q, want %q", c.pts, got, c.want)
		}
	}

	// A file that does not count its frames: the duration and rate stand in.
	p = &player{info: decoder.Info{FPS: 8, Duration: 4 * time.Second}}
	p.shownPTS = 250 * time.Millisecond
	if got := p.frameLabel(); got != "3 / 32" {
		t.Fatalf("from duration: got %q, want 3 / 32", got)
	}

	// A file whose pictures start at a timestamp that is not zero (a
	// transport stream, an edit list): its first frame still reads 1.
	p = &player{info: decoder.Info{FPS: 30, Frames: 150}, firstPTS: 1433 * time.Millisecond}
	p.shownPTS = 1433 * time.Millisecond
	if got := p.frameLabel(); got != "1 / 150" {
		t.Fatalf("offset start: got %q, want 1 / 150", got)
	}
	p.shownPTS = 1433*time.Millisecond + 100*time.Millisecond
	if got := p.frameLabel(); got != "4 / 150" {
		t.Fatalf("offset start, third of a second in: got %q, want 4 / 150", got)
	}

	// Nothing known: no label rather than a wrong one.
	p = &player{info: decoder.Info{}}
	if got := p.frameLabel(); got != "" {
		t.Fatalf("unknown rate: got %q, want empty", got)
	}
}

func TestStepInterval(t *testing.T) {
	// Just after the hold starts: the slow pace, about seven a second.
	if got := stepInterval(stepHoldDelay); got != stepHoldSlow {
		t.Fatalf("at the start: got %v, want %v", got, stepHoldSlow)
	}
	// Halfway through the ramp: between the two, by the geometric middle.
	mid := stepInterval(stepHoldDelay + stepHoldRamp/2)
	if mid >= stepHoldSlow || mid <= stepHoldFast {
		t.Fatalf("halfway: got %v, want between %v and %v", mid, stepHoldFast, stepHoldSlow)
	}
	// Held long enough: the fastest step, and no faster.
	if got := stepInterval(stepHoldDelay + stepHoldRamp); got > stepHoldFast+time.Millisecond {
		t.Fatalf("at the end of the ramp: got %v, want about %v", got, stepHoldFast)
	}
	if got := stepInterval(2 * time.Hour); got > stepHoldFast+time.Millisecond {
		t.Fatalf("held for an hour: got %v, want about %v", got, stepHoldFast)
	}
	// It only ever quickens.
	last := time.Hour
	for held := stepHoldDelay; held < stepHoldDelay+2*stepHoldRamp; held += 50 * time.Millisecond {
		got := stepInterval(held)
		if got > last+time.Millisecond {
			t.Fatalf("%v held: got %v, slower than %v before it", held, got, last)
		}
		last = got
	}
}

func TestScanDelta(t *testing.T) {
	frame := 33 * time.Millisecond // 30fps
	// A hold that has just started still moves one frame.
	if got := scanDelta(stepHoldDelay, frame); got != frame {
		t.Fatalf("at the start: got %v, want one frame %v", got, frame)
	}
	// It grows with the hold, and never past half a second of video.
	prev := scanDelta(stepHoldDelay, frame)
	for held := stepHoldDelay; held < stepHoldDelay+2*stepHoldRamp; held += 50 * time.Millisecond {
		got := scanDelta(held, frame)
		if got < prev {
			t.Fatalf("%v held: got %v, shorter than %v before it", held, got, prev)
		}
		if got > stepScanMax {
			t.Fatalf("%v held: got %v, past the %v cap", held, got, stepScanMax)
		}
		prev = got
	}
	if prev < 4*frame {
		t.Fatalf("held long: got %v, expected several frames at least", prev)
	}
	// A short clip's long frames are capped too: 8fps means 125ms a frame.
	if got := scanDelta(10*stepHoldRamp, 125*time.Millisecond); got > stepScanMax {
		t.Fatalf("8fps held long: got %v, past the %v cap", got, stepScanMax)
	}
}
