package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/xo/resvg"
	"golang.org/x/image/webp"
)

// errNotImage says that a file is not a picture, so it goes to the decoder.
var errNotImage = errors.New("not a picture")

// photo is a picture on screen: a PNG, JPEG, WebP, GIF, ICO or SVG, and
// for a GIF the frames that follow the first.
type photo struct {
	path   string
	format string // PNG, JPEG, GIF, WebP, ICO, SVG
	bytes  int64  // the file's size
	w, h   int    // the picture's own size: an SVG's declared size, not the raster
	pixW   int    // the bitmap's pixels, which for an SVG may be more than w×h
	pixH   int
	bm     *ui.Bitmap  // what draws
	canvas *image.RGBA // the pixels bm shows: the picture, or the frame composed so far
	meta   imageMeta
	anim   *gifAnim  // nil for a still picture
	nextAt time.Time // when the next frame is due, zero when there is none
}

// imageMeta is what the information line says about the file's pixels.
type imageMeta struct {
	bits       int // bits a channel, 0 for a vector picture
	channels   int
	palette    bool // indexed colour
	cmyk       bool
	lossy      bool
	compressed bool
	vector     bool
	frames     int
	fps        float64
}

// openPhoto reads path as a picture. It reports errNotImage for anything
// else, which then goes to the video decoder.
func openPhoto(path string) (*photo, error) {
	// Only the head is read first: a video must not be loaded into memory
	// just to find out it is not a picture.
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	var head [4096]byte
	n, _ := io.ReadFull(f, head[:])
	f.Close()
	kind := imageKind(head[:n])
	if kind == "" {
		kind = extImageKind(filepath.Ext(path))
	}
	if kind == "" {
		return nil, errNotImage
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	ph := &photo{path: path, bytes: int64(len(data))}
	switch kind {
	case "png", "jpeg", "webp":
		img, err := decodeStill(kind, data)
		if err != nil {
			return nil, err
		}
		ph.format = formatName(kind)
		ph.canvas = img
		ph.meta = stillMeta(kind, data)
	case "gif":
		ph.format = "GIF"
		g, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		if len(g.Image) == 0 {
			return nil, errors.New("GIF 没有画面")
		}
		a := newGIFAnim(g)
		ph.canvas = a.canvas
		if len(g.Image) > 1 {
			ph.anim = a
			ph.meta.fps = a.fps()
		}
		ph.meta.bits, ph.meta.palette, ph.meta.compressed = 8, true, true
		ph.meta.frames = len(g.Image)
	case "ico":
		img, meta, err := decodeICO(data)
		if err != nil {
			return nil, err
		}
		ph.format = "ICO"
		ph.canvas = img
		ph.meta = meta
	case "svg":
		img, err := decodeSVG(data)
		if err != nil {
			return nil, err
		}
		ph.format = "SVG"
		ph.canvas = img
		ph.meta = imageMeta{vector: true}
		// A vector picture's own size is what the file declares, though it
		// was drawn larger so that zooming in keeps it sharp.
		if w, h := svgSize(data); w > 0 && h > 0 {
			ph.w, ph.h = w, h
		}
	default:
		return nil, errNotImage
	}
	ph.pixW, ph.pixH = ph.canvas.Bounds().Dx(), ph.canvas.Bounds().Dy()
	if ph.pixW <= 0 || ph.pixH <= 0 {
		return nil, errors.New("画面是空的")
	}
	if ph.w <= 0 || ph.h <= 0 {
		ph.w, ph.h = ph.pixW, ph.pixH
	}
	ph.bm = ui.NewBitmap(ph.canvas)
	return ph, nil
}

// imageKind tells what a file is from its first bytes.
func imageKind(data []byte) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "jpeg"
	case len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return "gif"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "webp"
	case len(data) >= 4 && data[0] == 0 && data[1] == 0 && data[2] == 1 && data[3] == 0:
		return "ico"
	}
	head := bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))
	head = bytes.TrimSpace(head)
	if len(head) > 0 && head[0] == '<' {
		if len(head) > 4096 {
			head = head[:4096]
		}
		if bytes.Contains(bytes.ToLower(head), []byte("<svg")) {
			return "svg"
		}
	}
	return ""
}

// extImageKind is the picture kind a name promises, for a file whose bytes
// say nothing (a broken one), and for SVG with a comment first.
func extImageKind(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "png"
	case ".jpg", ".jpeg", ".jpe", ".jfif":
		return "jpeg"
	case ".gif":
		return "gif"
	case ".webp":
		return "webp"
	case ".ico":
		return "ico"
	case ".svg":
		return "svg"
	}
	return ""
}

func formatName(kind string) string {
	switch kind {
	case "png":
		return "PNG"
	case "jpeg":
		return "JPEG"
	case "webp":
		return "WebP"
	case "gif":
		return "GIF"
	case "ico":
		return "ICO"
	case "svg":
		return "SVG"
	}
	return strings.ToUpper(kind)
}

func decodeStill(kind string, data []byte) (*image.RGBA, error) {
	var img image.Image
	var err error
	switch kind {
	case "png":
		img, err = png.Decode(bytes.NewReader(data))
	case "jpeg":
		img, err = jpeg.Decode(bytes.NewReader(data))
	case "webp":
		img, err = webp.Decode(bytes.NewReader(data))
	default:
		return nil, errNotImage
	}
	if err != nil {
		return nil, err
	}
	rgba := toRGBA(img)
	if kind == "jpeg" {
		rgba = orientRGBA(rgba, jpegOrientation(data))
	}
	return rgba, nil
}

// toRGBA copies any picture into an RGBA of its own, which the bitmaps take
// without a further conversion. A large picture is converted in strips on
// every core: turning a camera's 12-megapixel YCbCr into RGBA takes a
// single core about 25ms.
func toRGBA(src image.Image) *image.RGBA {
	if r, ok := src.(*image.RGBA); ok && r.Rect.Min == (image.Point{}) {
		return r
	}
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	n := min(runtime.NumCPU(), 8)
	if b.Dx()*b.Dy() < 1<<20 || n < 2 {
		draw.Draw(dst, dst.Rect, src, b.Min, draw.Src)
		return dst
	}
	var wg sync.WaitGroup
	rows := (b.Dy() + n - 1) / n
	for y := 0; y < b.Dy(); y += rows {
		strip := image.Rect(0, y, b.Dx(), min(y+rows, b.Dy()))
		wg.Go(func() {
			draw.Draw(dst, strip, src, b.Min.Add(strip.Min), draw.Src)
		})
	}
	wg.Wait()
	return dst
}

func stillMeta(kind string, data []byte) imageMeta {
	switch kind {
	case "png":
		return pngMeta(data)
	case "jpeg":
		return jpegMeta(data)
	case "webp":
		return webpMeta(data)
	}
	return imageMeta{}
}

// pngMeta reads IHDR: bit depth and the channels the colour type carries.
func pngMeta(data []byte) imageMeta {
	m := imageMeta{compressed: true} // IDAT is always deflated
	if len(data) < 26 || !bytes.Equal(data[12:16], []byte("IHDR")) {
		return m
	}
	m.bits = int(data[24])
	switch data[25] {
	case 0:
		m.channels = 1
	case 2:
		m.channels = 3
	case 3:
		m.palette = true
	case 4:
		m.channels = 2
	case 6:
		m.channels = 4
	}
	return m
}

// jpegMeta reads the frame header: precision and channels.
func jpegMeta(data []byte) imageMeta {
	m := imageMeta{bits: 8, channels: 3, lossy: true, compressed: true}
	for i := 2; i+4 <= len(data); {
		if data[i] != 0xFF {
			i++
			continue
		}
		marker := data[i+1]
		if marker == 0xFF {
			i++
			continue
		}
		if marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			i += 2
			continue
		}
		if marker == 0xD9 || marker == 0xDA {
			break
		}
		size := int(binary.BigEndian.Uint16(data[i+2 : i+4]))
		if size < 2 || i+2+size > len(data) {
			break
		}
		if marker >= 0xC0 && marker <= 0xCF && marker != 0xC4 && marker != 0xC8 && marker != 0xCC {
			if size >= 8 {
				m.bits = int(data[i+4])
				m.channels = int(data[i+9])
				m.cmyk = m.channels == 4
			}
			break
		}
		i += 2 + size
	}
	return m
}

// webpMeta reads the chunks: VP8 is lossy, VP8L lossless, and either can
// carry an alpha channel.
func webpMeta(data []byte) imageMeta {
	m := imageMeta{bits: 8, channels: 3, compressed: true}
	alpha := false
	for i := 12; i+8 <= len(data); {
		fourcc := string(data[i : i+4])
		size := int(binary.LittleEndian.Uint32(data[i+4 : i+8]))
		body := i + 8
		if size < 0 || body > len(data) {
			break
		}
		switch fourcc {
		case "VP8 ":
			m.lossy = true
		case "VP8L":
			m.lossy = false
			// Signature 0x2f, then 14+14 bits of size, then a bit for alpha.
			if body+5 <= len(data) {
				v := binary.LittleEndian.Uint32(data[body+1 : body+5])
				if v>>28&1 == 1 {
					alpha = true
				}
			}
		case "VP8X":
			if body < len(data) && data[body]&0x10 != 0 {
				alpha = true
			}
		case "ALPH":
			alpha = true
		}
		i = body + size + size%2
	}
	if alpha {
		m.channels = 4
	}
	return m
}

// decodeICO picks the largest picture in the icon and decodes it, as a PNG
// or as the bitmap the format has always carried.
func decodeICO(data []byte) (*image.RGBA, imageMeta, error) {
	if len(data) < 6 || data[2] != 1 || data[3] != 0 {
		return nil, imageMeta{}, errors.New("不是有效的 ICO")
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	bestArea, bestBits, bestOff, bestSize, bestW, bestH := -1, -1, 0, 0, 0, 0
	for i := 0; i < count; i++ {
		o := 6 + 16*i
		if o+16 > len(data) {
			break
		}
		w, h := int(data[o]), int(data[o+1])
		if w == 0 {
			w = 256
		}
		if h == 0 {
			h = 256
		}
		bits := int(binary.LittleEndian.Uint16(data[o+6 : o+8]))
		size := int(binary.LittleEndian.Uint32(data[o+8 : o+12]))
		off := int(binary.LittleEndian.Uint32(data[o+12 : o+16]))
		if off < 0 || size <= 0 || off+size > len(data) {
			continue
		}
		if area := w * h; area > bestArea || (area == bestArea && bits > bestBits) {
			bestArea, bestBits, bestOff, bestSize, bestW, bestH = area, bits, off, size, w, h
		}
	}
	if bestArea <= 0 {
		return nil, imageMeta{}, errors.New("ICO 里没有可用的画面")
	}
	payload := data[bestOff : bestOff+bestSize]
	if bytes.HasPrefix(payload, []byte("\x89PNG")) {
		img, err := png.Decode(bytes.NewReader(payload))
		if err != nil {
			return nil, imageMeta{}, err
		}
		meta := pngMeta(payload)
		meta.frames = 1
		return toRGBA(img), meta, nil
	}
	img, bits, palette, compressed, err := decodeDIB(payload, bestW, bestH)
	if err != nil {
		return nil, imageMeta{}, err
	}
	meta := imageMeta{bits: bits, palette: palette, compressed: compressed, frames: 1}
	if !palette {
		switch {
		case bits >= 32:
			meta.channels = 4
		case bits == 24:
			meta.channels = 3
		default:
			meta.channels = 1
		}
		if bits == 32 {
			meta.bits = 8
		} else if bits == 24 {
			meta.bits = 8
		}
	}
	return img, meta, nil
}

// decodeDIB turns the bottom-up device independent bitmap of an icon into
// RGBA, taking transparency from its alpha bytes or its AND mask.
func decodeDIB(p []byte, w, h int) (*image.RGBA, int, bool, bool, error) {
	if len(p) < 40 {
		return nil, 0, false, false, errors.New("ICO 位图不完整")
	}
	header := int(binary.LittleEndian.Uint32(p[0:4]))
	if header < 40 || header > len(p) {
		return nil, 0, false, false, errors.New("ICO 位图头无效")
	}
	width := int(int32(binary.LittleEndian.Uint32(p[4:8])))
	height := int(int32(binary.LittleEndian.Uint32(p[8:12]))) / 2
	if width <= 0 || height <= 0 {
		width, height = w, h
	}
	bitCount := int(binary.LittleEndian.Uint16(p[14:16]))
	compression := binary.LittleEndian.Uint32(p[16:20])
	switch bitCount {
	case 1, 4, 8, 24, 32:
	default:
		return nil, 0, false, false, fmt.Errorf("不支持 %d 位的 ICO", bitCount)
	}
	if compression != 0 && compression != 3 {
		return nil, 0, false, false, errors.New("不支持压缩的 ICO 位图")
	}
	colors := 0
	if bitCount <= 8 {
		colors = int(binary.LittleEndian.Uint32(p[32:36]))
		if colors == 0 {
			colors = 1 << bitCount
		}
	}
	masks := 0
	if compression == 3 && header == 40 {
		masks = 12 // three channel masks after the header
	}
	pixStart := header + masks + 4*colors
	rowBytes := ((width*bitCount + 31) / 32) * 4
	if pixStart+rowBytes*height > len(p) {
		return nil, 0, false, false, errors.New("ICO 像素数据不完整")
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))

	// 32-bit icons may carry no alpha at all, and leave transparency to the
	// mask, as old ones do.
	hasAlpha := false
	if bitCount == 32 {
		for i := pixStart + 3; i < pixStart+rowBytes*height; i += 4 {
			if p[i] != 0 {
				hasAlpha = true
				break
			}
		}
	}
	maskStart := pixStart + rowBytes*height
	maskRow := ((width + 31) / 32) * 4
	palette := func(i int) color.RGBA {
		if i < 0 || i >= colors || header+4*i+3 >= len(p) {
			return color.RGBA{A: 255}
		}
		o := header + masks + 4*i
		return color.RGBA{R: p[o+2], G: p[o+1], B: p[o], A: 255}
	}
	for y := 0; y < height; y++ {
		row := pixStart + (height-1-y)*rowBytes
		maskRowAt := maskStart + (height-1-y)*maskRow
		for x := 0; x < width; x++ {
			var c color.RGBA
			switch bitCount {
			case 32:
				o := row + 4*x
				c = color.RGBA{R: p[o+2], G: p[o+1], B: p[o], A: p[o+3]}
				if !hasAlpha {
					c.A = 255
				}
			case 24:
				o := row + 3*x
				c = color.RGBA{R: p[o+2], G: p[o+1], B: p[o], A: 255}
			default:
				var idx int
				switch bitCount {
				case 8:
					idx = int(p[row+x])
				case 4:
					idx = int(p[row+x/2])
					if x%2 == 0 {
						idx >>= 4
					} else {
						idx &= 0x0F
					}
				case 1:
					idx = int(p[row+x/8]>>(7-uint(x%8))) & 1
				}
				c = palette(idx)
			}
			if maskRowAt < len(p) {
				bit := maskRowAt + x/8
				if bit < len(p) && p[bit]>>(7-uint(x%8))&1 == 1 {
					c.A = 0
				}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img, bitCount, bitCount <= 8, compression == 1 || compression == 2, nil
}

// An SVG is drawn at least this large on its longest side, so that a 24px
// icon stays sharp when it fills a window, and at most maxSVGPixels, so
// that a 4K picture is enough for any screen.
const (
	minSVGPixels = 1024
	maxSVGPixels = 4096
)

// decodeSVG draws the vectors into pixels with resvg, the reference SVG
// renderer, through its C API. Text uses the system's Segoe UI and
// Microsoft YaHei; the whole font directory is not scanned, so a picture
// opens at once. Only fonts for a file that has text are loaded.
func decodeSVG(data []byte) (*image.RGBA, error) {
	w, h := svgSize(data)
	// The whole font directory is never scanned: a text-less picture needs
	// no fonts at all, and one with text gets the few families Windows
	// documents, plus YaHei for Chinese.
	opts := []resvg.Option{resvg.WithScaleMode(resvg.ScaleBestFit), resvg.WithLoadSystemFonts(false)}
	if bytes.Contains(bytes.ToLower(data), []byte("<text")) {
		var fonts []string
		for _, name := range []string{
			"segoeui.ttf", "segoeuib.ttf", "msyh.ttc",
			"arial.ttf", "arialbd.ttf", "times.ttf", "timesbd.ttf",
			"cour.ttf", "courbd.ttf",
		} {
			f := `C:\Windows\Fonts\` + name
			if _, err := os.Stat(f); err == nil {
				fonts = append(fonts, f)
			}
		}
		opts = append(opts, resvg.WithFontFiles(fonts...),
			resvg.WithSansSerifFamily("Segoe UI"),
			resvg.WithSerifFamily("Times New Roman"),
			resvg.WithMonospaceFamily("Courier New"),
			resvg.WithCursiveFamily("Segoe Script"),
			resvg.WithFantasyFamily("Segoe UI"))
	}
	if w > 0 && h > 0 {
		k := 1.0
		if big := max(w, h); big < minSVGPixels {
			k = float64(minSVGPixels) / float64(big)
		} else if big > maxSVGPixels {
			k = float64(maxSVGPixels) / float64(big)
		}
		rw, rh := int(float64(w)*k+0.5), int(float64(h)*k+0.5)
		opts = append(opts, resvg.WithWidth(rw), resvg.WithHeight(rh))
	} else {
		opts = append(opts, resvg.WithWidth(minSVGPixels), resvg.WithHeight(minSVGPixels))
	}
	img, err := resvg.Render(data, opts...)
	if err != nil {
		return nil, err
	}
	return img, nil
}

// svgSize is the pixel size an SVG asks for: width and height when they are
// absolute lengths, otherwise the viewBox. Zero, zero when the file says
// nothing, and then resvg's own default decides.
func svgSize(data []byte) (int, int) {
	head := data
	if len(head) > 8192 {
		head = head[:8192]
	}
	s := string(head)
	at := strings.Index(strings.ToLower(s), "<svg")
	if at < 0 {
		return 0, 0
	}
	tag := s[at:]
	if end := strings.IndexByte(tag, '>'); end >= 0 {
		tag = tag[:end]
	}
	vw, vh := 0.0, 0.0
	if vb := svgAttr(tag, "viewBox"); vb != "" {
		f := strings.FieldsFunc(vb, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' })
		if len(f) == 4 {
			a, errA := strconv.ParseFloat(f[2], 64)
			b, errB := strconv.ParseFloat(f[3], 64)
			if errA == nil && errB == nil && a > 0 && b > 0 {
				vw, vh = a, b
			}
		}
	}
	w := svgLength(svgAttr(tag, "width"))
	h := svgLength(svgAttr(tag, "height"))
	switch {
	case w > 0 && h > 0:
		return int(math.Round(w)), int(math.Round(h))
	case w > 0 && vw > 0 && vh > 0:
		return int(math.Round(w)), int(math.Round(w * vh / vw))
	case h > 0 && vw > 0 && vh > 0:
		return int(math.Round(h * vw / vh)), int(math.Round(h))
	case vw > 0 && vh > 0:
		return int(math.Round(vw)), int(math.Round(vh))
	}
	return 0, 0
}

// svgAttr returns an attribute of the root tag, whatever the case of its
// name. It only has to read the tag's own four attributes.
func svgAttr(tag, name string) string {
	lower := strings.ToLower(tag)
	name = strings.ToLower(name)
	for i := 0; ; {
		at := strings.Index(lower[i:], name)
		if at < 0 {
			return ""
		}
		at += i
		i = at + len(name)
		if at > 0 && isNameByte(lower[at-1]) {
			continue // part of a longer name
		}
		for i < len(tag) && (tag[i] == ' ' || tag[i] == '\t' || tag[i] == '\n' || tag[i] == '\r') {
			i++
		}
		if i >= len(tag) || tag[i] != '=' {
			continue
		}
		i++
		for i < len(tag) && (tag[i] == ' ' || tag[i] == '\t' || tag[i] == '\n' || tag[i] == '\r') {
			i++
		}
		if i >= len(tag) {
			return ""
		}
		q := tag[i]
		if q != '"' && q != '\'' {
			end := i
			for end < len(tag) && tag[end] != ' ' && tag[end] != '>' {
				end++
			}
			return tag[i:end]
		}
		end := strings.IndexByte(tag[i+1:], q)
		if end < 0 {
			return ""
		}
		return tag[i+1 : i+1+end]
	}
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == ':'
}

// svgLength turns width and height into pixels at 96 DPI. A length in a
// relative unit or a percentage says nothing, and returns zero.
func svgLength(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	unit := 1.0
	switch {
	case strings.HasSuffix(strings.ToLower(s), "px"):
		s = s[:len(s)-2]
	case strings.HasSuffix(strings.ToLower(s), "pt"):
		s, unit = s[:len(s)-2], 96.0/72
	case strings.HasSuffix(strings.ToLower(s), "pc"):
		s, unit = s[:len(s)-2], 16
	case strings.HasSuffix(strings.ToLower(s), "mm"):
		s, unit = s[:len(s)-2], 96.0/25.4
	case strings.HasSuffix(strings.ToLower(s), "cm"):
		s, unit = s[:len(s)-2], 96.0/2.54
	case strings.HasSuffix(strings.ToLower(s), "in"):
		s, unit = s[:len(s)-2], 96
	case strings.HasSuffix(s, "%"), strings.HasSuffix(strings.ToLower(s), "em"),
		strings.HasSuffix(strings.ToLower(s), "ex"), strings.HasSuffix(strings.ToLower(s), "rem"):
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v * unit
}

// gifAnim plays a GIF: it composes each frame on the one before, as the
// file's disposal method says, so only the first picture is kept whole.
type gifAnim struct {
	frames    []*image.Paletted
	delays    []time.Duration
	disposals []byte
	canvas    *image.RGBA
	saved     *image.RGBA // the picture before a frame that restores it
	bg        color.RGBA
	index     int
	once      bool // the file asks to be played once
	stopped   bool
}

func newGIFAnim(g *gif.GIF) *gifAnim {
	a := &gifAnim{
		frames:    g.Image,
		canvas:    image.NewRGBA(image.Rect(0, 0, g.Config.Width, g.Config.Height)),
		disposals: g.Disposal,
		once:      g.LoopCount < 0,
	}
	a.delays = make([]time.Duration, len(g.Image))
	for i := range g.Image {
		d := 100 * time.Millisecond // what browsers show for a missing delay
		if i < len(g.Delay) && g.Delay[i] >= 2 {
			d = time.Duration(g.Delay[i]) * 10 * time.Millisecond
		}
		a.delays[i] = d
	}
	if p, ok := g.Config.ColorModel.(color.Palette); ok && int(g.BackgroundIndex) < len(p) {
		r, gg, b, _ := p[g.BackgroundIndex].RGBA()
		a.bg = color.RGBA{R: uint8(r >> 8), G: uint8(gg >> 8), B: uint8(b >> 8), A: 255}
	}
	a.compose(0)
	return a
}

// fps is the average rate the file plays at.
func (a *gifAnim) fps() float64 {
	var total time.Duration
	for _, d := range a.delays {
		total += d
	}
	if total <= 0 || len(a.delays) <= 1 {
		return 0
	}
	return float64(len(a.delays)) / total.Seconds()
}

func (a *gifAnim) delay() time.Duration {
	if a.index < len(a.delays) {
		return a.delays[a.index]
	}
	return 100 * time.Millisecond
}

func (a *gifAnim) disposal(i int) byte {
	if i < len(a.disposals) {
		return a.disposals[i]
	}
	return gif.DisposalNone
}

// compose draws frame i onto the canvas, skipping its transparent pixels.
func (a *gifAnim) compose(i int) {
	if i < 0 || i >= len(a.frames) {
		return
	}
	f := a.frames[i]
	if a.disposal(i) == gif.DisposalPrevious {
		if a.saved == nil {
			a.saved = image.NewRGBA(a.canvas.Rect)
		}
		copy(a.saved.Pix, a.canvas.Pix)
	}
	b := f.Bounds()
	cw, ch := a.canvas.Rect.Dx(), a.canvas.Rect.Dy()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		if y < 0 || y >= ch {
			continue
		}
		row := (y - b.Min.Y) * f.Stride
		for x := b.Min.X; x < b.Max.X; x++ {
			if x < 0 || x >= cw {
				continue
			}
			c := f.Palette[f.Pix[row+x-b.Min.X]]
			r, g, bb, al := c.RGBA()
			if al == 0 {
				continue
			}
			a.canvas.SetRGBA(x, y, color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(bb >> 8), A: 255})
		}
	}
}

// applyDisposal clears what frame i left behind, as the file asks.
func (a *gifAnim) applyDisposal(i int) {
	if i < 0 || i >= len(a.frames) {
		return
	}
	switch a.disposal(i) {
	case gif.DisposalBackground:
		b := a.frames[i].Bounds().Intersect(a.canvas.Rect)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				a.canvas.SetRGBA(x, y, a.bg)
			}
		}
	case gif.DisposalPrevious:
		if a.saved != nil {
			copy(a.canvas.Pix, a.saved.Pix)
		}
	}
}

// step moves to the next frame and reports whether there is one.
func (a *gifAnim) step() bool {
	if a.stopped {
		return false
	}
	if a.index+1 >= len(a.frames) && a.once {
		// The last frame stays on screen: a GIF that plays once.
		a.stopped = true
		return false
	}
	a.applyDisposal(a.index)
	next := a.index + 1
	if next >= len(a.frames) {
		clear(a.canvas.Pix)
		next = 0
	}
	a.index = next
	a.compose(next)
	return true
}

// bitLabel is the depth line: how many bits a pixel takes, and what they
// mean.
func (m imageMeta) bitLabel() string {
	if m.vector {
		return "矢量图形"
	}
	if m.palette {
		return fmt.Sprintf("%d 位索引色", m.bits)
	}
	if m.bits <= 0 || m.channels <= 0 {
		return "色深未知"
	}
	total := m.bits * m.channels
	switch m.channels {
	case 1:
		return fmt.Sprintf("%d 位灰度", total)
	case 2:
		return fmt.Sprintf("%d 位灰度+透明", total)
	case 3:
		return fmt.Sprintf("%d 位 RGB", total)
	case 4:
		if m.cmyk {
			return fmt.Sprintf("%d 位 CMYK", total)
		}
		return fmt.Sprintf("%d 位 RGBA", total)
	}
	return fmt.Sprintf("%d 位", total)
}

func (m imageMeta) compressionLabel() string {
	switch {
	case m.vector:
		return "矢量图形"
	case m.lossy:
		return "有损压缩"
	case m.compressed:
		return "无损压缩"
	}
	return "未压缩"
}

// describe is the depth and compression part of the information line.
func (m imageMeta) describe() string {
	if m.vector {
		return "矢量图形"
	}
	return m.bitLabel() + " · " + m.compressionLabel()
}

func formatBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.2f MB", float64(n)/(1024*1024))
}

// jpegOrientation is the EXIF rotation a camera wrote, which the pixels
// need to show upright.
func jpegOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	for i := 2; i+4 <= len(data); {
		if data[i] != 0xFF {
			i++
			continue
		}
		marker := data[i+1]
		if marker == 0xFF {
			i++
			continue
		}
		if marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			i += 2
			continue
		}
		if marker == 0xD9 || marker == 0xDA {
			break
		}
		size := int(binary.BigEndian.Uint16(data[i+2 : i+4]))
		if size < 2 || i+2+size > len(data) {
			break
		}
		if marker == 0xE1 && size >= 8 && bytes.Equal(data[i+4:i+10], []byte("Exif\x00\x00")) {
			if o := tiffOrientation(data[i+10 : i+2+size]); o >= 2 && o <= 8 {
				return o
			}
		}
		i += 2 + size
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 0
	}
	var order binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	if order.Uint16(t[2:4]) != 42 {
		return 0
	}
	off := int(order.Uint32(t[4:8]))
	if off < 8 || off+2 > len(t) {
		return 0
	}
	n := int(order.Uint16(t[off : off+2]))
	for k := 0; k < n; k++ {
		e := off + 2 + 12*k
		if e+12 > len(t) {
			return 0
		}
		if order.Uint16(t[e:e+2]) == 0x0112 {
			return int(order.Uint16(t[e+8 : e+10]))
		}
	}
	return 0
}

// orientRGBA turns a picture the way its EXIF orientation says, a pixel
// at a time so that a camera's photo opens at once.
func orientRGBA(src *image.RGBA, o int) *image.RGBA {
	if o <= 1 || o > 8 {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	var dst *image.RGBA
	if o >= 5 {
		dst = image.NewRGBA(image.Rect(0, 0, h, w))
	} else {
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
	}
	turn := func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			row := src.Pix[y*src.Stride:]
			for x := 0; x < w; x++ {
				var dx, dy int
				switch o {
				case 2:
					dx, dy = w-1-x, y
				case 3:
					dx, dy = w-1-x, h-1-y
				case 4:
					dx, dy = x, h-1-y
				case 5:
					dx, dy = y, x
				case 6:
					dx, dy = h-1-y, x
				case 7:
					dx, dy = h-1-y, w-1-x
				case 8:
					dx, dy = y, w-1-x
				}
				si := 4 * x
				di := dy*dst.Stride + 4*dx
				dst.Pix[di+0] = row[si+0]
				dst.Pix[di+1] = row[si+1]
				dst.Pix[di+2] = row[si+2]
				dst.Pix[di+3] = row[si+3]
			}
		}
	}
	// Rows of the source go to different pixels of the turned picture, so
	// strips of them turn on several cores at once.
	n := min(runtime.NumCPU(), 8)
	if w*h < 1<<20 || n < 2 {
		turn(0, h)
		return dst
	}
	var wg sync.WaitGroup
	rows := (h + n - 1) / n
	for y := 0; y < h; y += rows {
		y0, y1 := y, min(y+rows, h)
		wg.Go(func() { turn(y0, y1) })
	}
	wg.Wait()
	return dst
}
