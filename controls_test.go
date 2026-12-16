package main

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestNaturalLess(t *testing.T) {
	names := []string{"img10.png", "IMG2.png", "img1.png", "a.png", "img02.png", "B.png", "img2b.png", "10.jpg", "9.jpg"}
	slices.SortStableFunc(names, func(a, b string) int {
		if naturalLess(a, b) {
			return -1
		}
		if naturalLess(b, a) {
			return 1
		}
		return 0
	})
	want := []string{"9.jpg", "10.jpg", "a.png", "B.png", "img1.png", "IMG2.png", "img02.png", "img2b.png", "img10.png"}
	if !slices.Equal(names, want) {
		t.Fatalf("got %v\nwant %v", names, want)
	}
}

func TestListFolder(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"b10.jpg", "b2.PNG", "clip.mp4", "notes.txt", "a.svg", "c.mkv"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	pics := listFolder(dir, kindPicture)
	var names []string
	for _, p := range pics.paths {
		names = append(names, filepath.Base(p))
	}
	if want := []string{"a.svg", "b2.PNG", "b10.jpg"}; !slices.Equal(names, want) {
		t.Fatalf("pictures: got %v, want %v", names, want)
	}
	if i := pics.index(filepath.Join(dir, "B2.png")); i != 1 {
		t.Fatalf("index ignores case: got %d", i)
	}
	if !pics.matches(filepath.Join(dir, "x.png"), kindPicture) || pics.matches(filepath.Join(dir, "x.mp4"), kindVideo) {
		t.Fatal("matches is wrong about the folder or the kind")
	}
	if v := listFolder(dir, kindVideo); len(v.paths) != 2 {
		t.Fatalf("videos: got %v", v.paths)
	}
}

func TestPhotoCache(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.png")
	if err := os.WriteFile(path, encodePNG(t, image.NewRGBA(image.Rect(0, 0, 3, 2))), 0o644); err != nil {
		t.Fatal(err)
	}
	c := newPhotoCache()
	l := c.load(path, true)
	<-l.done
	if l.err != nil || l.ph.w != 3 || l.ph.h != 2 {
		t.Fatalf("load: %v %+v", l.err, l.ph)
	}
	if c.load(path, true) != l {
		t.Fatal("a second load read the file again")
	}
	c.keep()
	if c.load(path, true) == l {
		t.Fatal("keep did not forget")
	}
	if c.load(filepath.Join(dir, "missing.png"), true) != nil {
		t.Fatal("a guess at a missing file started a read")
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Cupbox", "settings.json")
	if got := loadSettings(path); got != defaultSettings() {
		t.Fatalf("missing file: got %+v", got)
	}
	want := settings{Volume: 0.35, Muted: true, Loop: false}
	if err := saveSettings(path, want); err != nil {
		t.Fatal(err)
	}
	if got := loadSettings(path); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	os.WriteFile(path, []byte(`{"volume": 7, "loop": false}`), 0o644)
	if got := loadSettings(path); got.Volume != 1 || got.Loop {
		t.Fatalf("out-of-range volume: got %+v", got)
	}
	os.WriteFile(path, []byte(`not json`), 0o644)
	if got := loadSettings(path); got != defaultSettings() {
		t.Fatalf("broken file: got %+v", got)
	}
}

func TestScaledSize(t *testing.T) {
	w, h := scaledSize(1280, 720, 1.1, 320, 2560, 1400)
	if int(w) != 1408 || int(h) != 792 {
		t.Fatalf("grow: got %vx%v", w, h)
	}
	w, h = scaledSize(1280, 720, 10, 320, 2560, 1400)
	if h != 1400 || w > 2560 || int(w*720/h) != 1280*720/1280 && w/h-1280.0/720 > 0.01 {
		t.Fatalf("capped: got %vx%v", w, h)
	}
	if w, _ = scaledSize(400, 300, 0.1, 320, 2560, 1400); w != 320 {
		t.Fatalf("floor: got %v", w)
	}
}

func TestPhotoRotationSwapsSize(t *testing.T) {
	p := &player{photo: &photo{w: 400, h: 100}}
	if w, h := p.photoSize(); w != 400 || h != 100 {
		t.Fatalf("upright: %dx%d", w, h)
	}
	p.photoRot = 1
	if w, h := p.photoSize(); w != 100 || h != 400 {
		t.Fatalf("turned: %dx%d", w, h)
	}
	// A tall picture in a wide window fits by its height once turned.
	if fit := p.photoFit(800, 800); fit != 2 {
		t.Fatalf("fit turned: %v", fit)
	}
}

func TestToastAlpha(t *testing.T) {
	p := &player{}
	now := time.Now()
	if p.toastAlpha(now) != 0 {
		t.Fatal("no toast, yet visible")
	}
	p.toastText, p.toastAt = "x", now.Add(-500*time.Millisecond)
	if p.toastAlpha(now) != 1 {
		t.Fatal("mid toast not fully shown")
	}
	p.toastAt = now.Add(-toastFor)
	if p.toastAlpha(now) != 0 {
		t.Fatal("toast outstays its time")
	}
}

func TestNavKeyRepeats(t *testing.T) {
	p := &player{in: newInput()}
	keys := map[ui.Key]int{ui.KeyLeft: -1, ui.KeyRight: 1}
	now := time.Now()
	p.in.handle(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyRight, PhysicalKey: ui.KeyRight})
	if got := p.navKey(now, keys); got != 1 {
		t.Fatalf("press: got %d", got)
	}
	p.in.step()
	if got := p.navKey(now.Add(100*time.Millisecond), keys); got != 0 {
		t.Fatalf("held briefly: got %d", got)
	}
	if got := p.navKey(now.Add(navHoldDelay), keys); got != 1 {
		t.Fatalf("held long: got %d", got)
	}
	p.in.handle(ui.InputEvent{Kind: ui.InputKeyUp, Key: ui.KeyRight, PhysicalKey: ui.KeyRight})
	if got := p.navKey(now.Add(2*navHoldDelay), keys); got != 0 {
		t.Fatalf("released: got %d", got)
	}
}

func TestToRGBAParallelMatches(t *testing.T) {
	src := image.NewNRGBA(image.Rect(5, 7, 1205, 1007)) // over a megapixel, off the origin
	for y := src.Rect.Min.Y; y < src.Rect.Max.Y; y += 3 {
		for x := src.Rect.Min.X; x < src.Rect.Max.X; x += 5 {
			src.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), uint8(x ^ y), uint8(x + y)})
		}
	}
	got := toRGBA(src)
	for _, pt := range []image.Point{{0, 0}, {600, 500}, {1199, 999}, {35, 333}} {
		want := color.RGBAModel.Convert(src.At(pt.X+5, pt.Y+7)).(color.RGBA)
		if c := got.RGBAAt(pt.X, pt.Y); c != want {
			t.Fatalf("%v: got %v, want %v", pt, c, want)
		}
	}
}

func TestDeviceHelps(t *testing.T) {
	t.Setenv("CUPBOX_HW", "")
	if deviceHelps(1920, 1080) || !deviceHelps(3840, 2160) || deviceHelps(1080, 1920) {
		t.Fatal("automatic: up to 1080p by pixels on the CPU")
	}
	t.Setenv("CUPBOX_HW", "off")
	if deviceHelps(3840, 2160) {
		t.Fatal("off: never")
	}
	t.Setenv("CUPBOX_HW", "on")
	if !deviceHelps(640, 360) {
		t.Fatal("on: always")
	}
}

func TestWindowTitle(t *testing.T) {
	if got := windowTitle(`C:\v\clip.mp4`); got != "clip.mp4 - Cupbox" {
		t.Fatalf("got %q", got)
	}
	if got := windowTitle(""); got != "Cupbox" {
		t.Fatalf("got %q", got)
	}
}
