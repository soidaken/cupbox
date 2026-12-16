package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"
)

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestImageKind(t *testing.T) {
	pngData := encodePNG(t, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"png", pngData, "png"},
		{"jpeg", jpg.Bytes(), "jpeg"},
		{"gif", []byte("GIF89a\x01\x00\x01\x00"), "gif"},
		{"webp", []byte("RIFF\x24\x00\x00\x00WEBPVP8L"), "webp"},
		{"ico", []byte{0, 0, 1, 0, 1, 0}, "ico"},
		{"svg", []byte("<?xml version=\"1.0\"?>\n<svg xmlns=\"http://www.w3.org/2000/svg\"/>"), "svg"},
		{"svg with a BOM", []byte("\xEF\xBB\xBF<svg xmlns=\"http://www.w3.org/2000/svg\"/>"), "svg"},
		{"a video", []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p'}, ""},
		{"empty", nil, ""},
	}
	for _, c := range cases {
		if got := imageKind(c.data); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPNGMeta(t *testing.T) {
	meta := pngMeta(encodePNG(t, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	if meta.bitLabel() != "32 位 RGBA" {
		t.Errorf("RGBA: got %q", meta.bitLabel())
	}
	if meta.compressionLabel() != "无损压缩" {
		t.Errorf("compression: got %q", meta.compressionLabel())
	}

	gray := image.NewGray(image.Rect(0, 0, 2, 2))
	if meta := pngMeta(encodePNG(t, gray)); meta.bitLabel() != "8 位灰度" {
		t.Errorf("gray: got %q", meta.bitLabel())
	}

	pal := image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{
		color.RGBA{255, 0, 0, 255},
		color.RGBA{0, 0, 255, 255},
	})
	pal.Pix = []byte{0, 1, 1, 0}
	if meta := pngMeta(encodePNG(t, pal)); !strings.Contains(meta.bitLabel(), "索引色") {
		t.Errorf("palette: got %q", meta.bitLabel())
	}
}

func TestJPEGOrientation(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 2)), nil); err != nil {
		t.Fatal(err)
	}
	// A little-endian TIFF with one entry: Orientation = 6 (a quarter turn).
	tiff := []byte{'I', 'I', 0x2A, 0x00, 8, 0, 0, 0, 1, 0,
		0x12, 0x01, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	app1 := []byte{0xFF, 0xE1, 0, byte(len(tiff) + 8), 'E', 'x', 'i', 'f', 0, 0}
	app1 = append(app1, tiff...)
	data := buf.Bytes()
	out := append(append(append([]byte{}, data[:2]...), app1...), data[2:]...)
	if got := jpegOrientation(out); got != 6 {
		t.Errorf("got %d, want 6", got)
	}
	if got := jpegOrientation(data); got != 1 {
		t.Errorf("plain JPEG: got %d, want 1", got)
	}
}

func TestJPEGMeta(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8)), &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	meta := jpegMeta(buf.Bytes())
	if got := meta.describe(); got != "24 位 RGB · 有损压缩" {
		t.Errorf("got %q", got)
	}
}

func TestWebPMeta(t *testing.T) {
	lossy := []byte("RIFF\x00\x00\x00\x00WEBPVP8 \x00\x00\x00\x00")
	if m := webpMeta(lossy); !m.lossy || m.channels != 3 || m.compressionLabel() != "有损压缩" {
		t.Errorf("lossy: %+v", m)
	}
	alpha := []byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x10\x00\x00\x00VP8L\x00\x00\x00\x00")
	if m := webpMeta(alpha); m.lossy || m.channels != 4 {
		t.Errorf("alpha: %+v", m)
	}
	lossless := []byte("RIFF\x00\x00\x00\x00WEBPVP8L\x05\x00\x00\x00\x2f\x00\x00\x00\x00")
	if m := webpMeta(lossless); m.lossy || m.compressionLabel() != "无损压缩" {
		t.Errorf("lossless: %+v", m)
	}
}

func TestGIFAnim(t *testing.T) {
	pal := color.Palette{
		color.RGBA{255, 0, 0, 255},
		color.RGBA{0, 0, 255, 255},
		color.RGBA{0, 0, 0, 0},
	}
	f0 := image.NewPaletted(image.Rect(0, 0, 2, 2), pal)
	f1 := image.NewPaletted(image.Rect(0, 0, 1, 1), pal)
	f1.Pix[0] = 1
	g := &gif.GIF{
		Image:           []*image.Paletted{f0, f1},
		Delay:           []int{5, 5},
		Disposal:        []byte{gif.DisposalBackground, gif.DisposalNone},
		Config:          image.Config{ColorModel: pal, Width: 2, Height: 2},
		BackgroundIndex: 1, // blue: what frame 1's disposal restores
		LoopCount:       0,
	}
	a := newGIFAnim(g)
	if a.canvas.RGBAAt(0, 0) != (color.RGBA{255, 0, 0, 255}) {
		t.Fatalf("first frame: %v", a.canvas.RGBAAt(0, 0))
	}
	if fps := a.fps(); fps < 19.9 || fps > 20.1 {
		t.Errorf("fps: %v", fps)
	}
	if !a.step() {
		t.Fatal("step stopped early")
	}
	if c := a.canvas.RGBAAt(0, 0); c != (color.RGBA{0, 0, 255, 255}) {
		t.Errorf("frame 2 at 0,0: %v", c)
	}
	// Frame 1's disposal cleared it to the background: no red left behind.
	if c := a.canvas.RGBAAt(1, 1); c != (color.RGBA{0, 0, 255, 255}) {
		t.Errorf("disposal left %v", c)
	}
	if !a.step() { // wraps to the first frame
		t.Fatal("wrap stopped early")
	}
	if c := a.canvas.RGBAAt(0, 0); c != (color.RGBA{255, 0, 0, 255}) {
		t.Errorf("wrapped frame: %v", c)
	}
}

func TestGIFPlaysOnce(t *testing.T) {
	pal := color.Palette{color.RGBA{255, 0, 0, 255}}
	f0 := image.NewPaletted(image.Rect(0, 0, 1, 1), pal)
	g := &gif.GIF{
		Image:     []*image.Paletted{f0},
		Delay:     []int{5},
		Config:    image.Config{ColorModel: pal, Width: 1, Height: 1},
		LoopCount: -1,
	}
	a := newGIFAnim(g)
	if a.step() {
		t.Fatal("a once-only GIF stepped")
	}
	if c := a.canvas.RGBAAt(0, 0); c != (color.RGBA{255, 0, 0, 255}) {
		t.Errorf("the last frame was cleared: %v", c)
	}
}

// iconWith builds an ICO file holding one picture.
func iconWith(payload []byte, w, h, bits int) []byte {
	out := make([]byte, 22+len(payload))
	binary.LittleEndian.PutUint16(out[2:], 1) // type: icon
	binary.LittleEndian.PutUint16(out[4:], 1) // one picture
	out[6], out[7] = byte(w), byte(h)
	binary.LittleEndian.PutUint16(out[10:], 1) // planes
	binary.LittleEndian.PutUint16(out[12:], uint16(bits))
	binary.LittleEndian.PutUint32(out[14:], uint32(len(payload)))
	binary.LittleEndian.PutUint32(out[18:], 22)
	copy(out[22:], payload)
	return out
}

func TestICODecodePNG(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, color.RGBA{0, 255, 0, 255})
	data := iconWith(encodePNG(t, img), 2, 2, 32)
	got, meta, err := decodeICO(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds().Dx() != 2 || got.RGBAAt(0, 0) != (color.RGBA{0, 255, 0, 255}) {
		t.Errorf("pixels: %v %v", got.Bounds(), got.RGBAAt(0, 0))
	}
	if meta.bitLabel() != "32 位 RGBA" || meta.compressionLabel() != "无损压缩" {
		t.Errorf("meta: %s", meta.describe())
	}
}

// dib builds a bottom-up 32-bit icon bitmap with the alpha bytes given.
func dib(w, h int, alpha []byte, mask bool) []byte {
	row := w * 4
	out := make([]byte, 40+row*h+((w+31)/32)*4*h)
	binary.LittleEndian.PutUint32(out[0:], 40)
	binary.LittleEndian.PutUint32(out[4:], uint32(w))
	binary.LittleEndian.PutUint32(out[8:], uint32(h*2))
	binary.LittleEndian.PutUint16(out[12:], 1)
	binary.LittleEndian.PutUint16(out[14:], 32)
	for y := 0; y < h; y++ {
		o := 40 + (h-1-y)*row
		for x := 0; x < w; x++ {
			out[o+4*x] = 255 // blue
			out[o+4*x+1] = 0 // green
			out[o+4*x+2] = 0 // red
			out[o+4*x+3] = alpha[x+y*w]
		}
	}
	if mask {
		m := 40 + row*h
		maskRow := ((w + 31) / 32) * 4
		out[m] = 0x80 // leftmost pixel transparent
		_ = maskRow
	}
	return out
}

func TestICODecodeDIB(t *testing.T) {
	data := iconWith(dib(2, 2, []byte{255, 255, 255, 255}, false), 2, 2, 32)
	got, meta, err := decodeICO(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.RGBAAt(0, 0) != (color.RGBA{0, 0, 255, 255}) {
		t.Errorf("pixel: %v", got.RGBAAt(0, 0))
	}
	if meta.bitLabel() != "32 位 RGBA" || meta.compressionLabel() != "未压缩" {
		t.Errorf("meta: %s", meta.describe())
	}

	// An old icon with no alpha bytes: the AND mask says what is clear.
	data = iconWith(dib(2, 2, []byte{0, 0, 0, 0}, true), 2, 2, 32)
	got, _, err = decodeICO(data)
	if err != nil {
		t.Fatal(err)
	}
	// The mask's first row is the picture's bottom row.
	if a := got.RGBAAt(0, 1).A; a != 0 {
		t.Errorf("masked pixel alpha: %d", a)
	}
	if a := got.RGBAAt(1, 0).A; a != 255 {
		t.Errorf("kept pixel alpha: %d", a)
	}
}

func TestSVGSize(t *testing.T) {
	cases := []struct {
		svg  string
		w, h int
	}{
		{`<svg xmlns="http://www.w3.org/2000/svg" width="512" height="256"></svg>`, 512, 256},
		{`<svg viewBox="0 0 24 12"></svg>`, 24, 12},
		{`<svg width="2in" height="1in"></svg>`, 192, 96},
		{`<svg width="100%" height="100%" viewBox="0 0 40 30"></svg>`, 40, 30},
		{`<svg width="300" viewBox="0 0 40 30"></svg>`, 300, 225},
		{`<svg></svg>`, 0, 0},
	}
	for _, c := range cases {
		if w, h := svgSize([]byte(c.svg)); w != c.w || h != c.h {
			t.Errorf("%s: got %d×%d, want %d×%d", c.svg, w, h, c.w, c.h)
		}
	}
}

func TestDecodeSVG(t *testing.T) {
	img, err := decodeSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="4" height="2">` +
		`<rect width="4" height="2" fill="#00ff00"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	// A small vector picture is drawn larger than it declares, to stay
	// sharp when it fills a window.
	if img.Bounds().Dx() != minSVGPixels || img.Bounds().Dy() != minSVGPixels/2 {
		t.Fatalf("raster size: %v", img.Bounds())
	}
	if c := img.RGBAAt(500, 250); c.R > 8 || c.G < 247 || c.B > 8 {
		t.Errorf("pixel: %v", c)
	}
}

func TestOpenPhotoSVGKeepsDeclaredSize(t *testing.T) {
	path := t.TempDir() + `\icon.svg`
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24">` +
		`<circle cx="12" cy="12" r="10" fill="#FFD60A"/></svg>`
	if err := os.WriteFile(path, []byte(svg), 0o644); err != nil {
		t.Fatal(err)
	}
	ph, err := openPhoto(path)
	if err != nil {
		t.Fatal(err)
	}
	if ph.format != "SVG" || ph.w != 24 || ph.h != 24 {
		t.Errorf("declared: %s %d×%d", ph.format, ph.w, ph.h)
	}
	if ph.pixW != minSVGPixels || ph.pixH != minSVGPixels {
		t.Errorf("raster: %d×%d", ph.pixW, ph.pixH)
	}
	if !ph.meta.vector || ph.meta.describe() != "矢量图形" {
		t.Errorf("meta: %s", ph.meta.describe())
	}
}

func TestOrientImage(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2, 1))
	src.SetRGBA(0, 0, color.RGBA{255, 0, 0, 255})
	src.SetRGBA(1, 0, color.RGBA{0, 0, 255, 255})
	// Orientation 6 rotates the picture a quarter turn clockwise.
	got := orientRGBA(src, 6)
	if got.Bounds().Dx() != 1 || got.Bounds().Dy() != 2 {
		t.Fatalf("size: %v", got.Bounds())
	}
	if got.RGBAAt(0, 0) != (color.RGBA{255, 0, 0, 255}) {
		t.Errorf("top: %v", got.RGBAAt(0, 0))
	}
	if got.RGBAAt(0, 1) != (color.RGBA{0, 0, 255, 255}) {
		t.Errorf("bottom: %v", got.RGBAAt(0, 1))
	}
	// Orientation 3 is half a turn.
	got = orientRGBA(src, 3)
	if got.RGBAAt(0, 0) != (color.RGBA{0, 0, 255, 255}) {
		t.Errorf("half turn: %v", got.RGBAAt(0, 0))
	}
}

func TestEasePhotoZoom(t *testing.T) {
	z := float32(1)
	for i := 0; i < 200; i++ {
		z = easePhotoZoom(z, 2, 16*time.Millisecond)
		if z > 2 {
			t.Fatalf("overshot: %v", z)
		}
	}
	if z != 2 {
		t.Errorf("did not settle: %v", z)
	}
	z = easePhotoZoom(1, 1, 16*time.Millisecond)
	if z != 1 {
		t.Errorf("moving when already there: %v", z)
	}
}

func TestFormatBytes(t *testing.T) {
	cases := []struct {
		n    int64
		want string
	}{
		{512, "512 B"},
		{2048, "2.0 KB"},
		{5 * 1024 * 1024, "5.00 MB"},
	}
	for _, c := range cases {
		if got := formatBytes(c.n); got != c.want {
			t.Errorf("%d: got %q, want %q", c.n, got, c.want)
		}
	}
}

func TestOpenPhotoRejectsOtherFiles(t *testing.T) {
	path := t.TempDir() + `\not-a-picture.mp4`
	if err := os.WriteFile(path, []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p'}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := openPhoto(path); err != errNotImage {
		t.Errorf("got %v, want errNotImage", err)
	}
}
