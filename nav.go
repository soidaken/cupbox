package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// mediaKind is what a file is to the folder navigation: the arrows step
// through pictures, PgUp and PgDn through videos, each among its own kind.
type mediaKind int

const (
	kindNone mediaKind = iota
	kindPicture
	kindVideo
)

var pictureExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".jpe": true, ".jfif": true,
	".gif": true, ".webp": true, ".ico": true, ".svg": true,
}

// videoExts are the types the installer offers Cupbox for.
var videoExts = map[string]bool{
	".mp4": true, ".m4v": true, ".mkv": true, ".webm": true, ".avi": true, ".mov": true,
	".flv": true, ".ts": true, ".m2ts": true, ".mts": true, ".mpg": true, ".mpeg": true,
	".vob": true, ".wmv": true, ".asf": true, ".ogv": true,
}

// kindOf tells a file's kind by its name: the folder is listed by name
// only, without opening thousands of files to look at their bytes.
func kindOf(path string) mediaKind {
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case pictureExts[ext]:
		return kindPicture
	case videoExts[ext]:
		return kindVideo
	}
	return kindNone
}

// folderList is the files of one kind in a folder, in Explorer's order.
type folderList struct {
	dir   string
	kind  mediaKind
	paths []string
}

func listFolder(dir string, kind mediaKind) *folderList {
	l := &folderList{dir: dir, kind: kind}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return l
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || kindOf(e.Name()) != kind {
			continue
		}
		names = append(names, e.Name())
	}
	sort.SliceStable(names, func(i, j int) bool { return naturalLess(names[i], names[j]) })
	l.paths = make([]string, len(names))
	for i, n := range names {
		l.paths[i] = filepath.Join(dir, n)
	}
	return l
}

// index is where path is in the list, or -1.
func (l *folderList) index(path string) int {
	if l == nil {
		return -1
	}
	base := filepath.Base(path)
	for i, p := range l.paths {
		if strings.EqualFold(filepath.Base(p), base) {
			return i
		}
	}
	return -1
}

// matches reports whether the list is the one path belongs to.
func (l *folderList) matches(path string, kind mediaKind) bool {
	return l != nil && l.kind == kind && strings.EqualFold(filepath.Clean(l.dir), filepath.Clean(filepath.Dir(path)))
}

// naturalLess orders names as Explorer does: without regard to case, and
// with runs of digits compared by their value, so that 2.png comes before
// 10.png.
func naturalLess(a, b string) bool {
	if c := naturalCompare(a, b); c != 0 {
		return c < 0
	}
	return a < b
}

func naturalCompare(a, b string) int {
	zeros := 0 // equal numbers written with fewer leading zeros go first, if nothing else differs
	for a != "" && b != "" {
		ra, _ := utf8.DecodeRuneInString(a)
		rb, _ := utf8.DecodeRuneInString(b)
		if isDigit(ra) && isDigit(rb) {
			da, db := digitRun(a), digitRun(b)
			na, nb := strings.TrimLeft(da, "0"), strings.TrimLeft(db, "0")
			if len(na) != len(nb) {
				return sign(len(na) - len(nb))
			}
			if na != nb {
				return strings.Compare(na, nb)
			}
			if zeros == 0 {
				zeros = sign(len(da) - len(db))
			}
			a, b = a[len(da):], b[len(db):]
			continue
		}
		la, lb := unicode.ToLower(ra), unicode.ToLower(rb)
		if la != lb {
			return sign(int(la) - int(lb))
		}
		a, b = a[utf8.RuneLen(ra):], b[utf8.RuneLen(rb):]
	}
	if c := sign(len(a) - len(b)); c != 0 {
		return c
	}
	return zeros
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

func digitRun(s string) string {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i]
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}

// photoCache holds the pictures around the one on screen, decoded ahead on
// goroutines of their own, so that the next one shows the moment its key
// is pressed.
type photoCache struct {
	mu sync.Mutex
	m  map[string]*photoLoad
}

// photoLoad is a picture being read, or read.
type photoLoad struct {
	done chan struct{}
	ph   *photo
	err  error
}

// preloadMaxBytes keeps a huge file from being read on a guess.
const preloadMaxBytes = 64 << 20

func newPhotoCache() *photoCache { return &photoCache{m: map[string]*photoLoad{}} }

func cacheKey(path string) string { return strings.ToLower(filepath.Clean(path)) }

// put records a picture already on screen.
func (c *photoCache) put(ph *photo) {
	l := &photoLoad{done: make(chan struct{}), ph: ph}
	close(l.done)
	c.mu.Lock()
	c.m[cacheKey(ph.path)] = l
	c.mu.Unlock()
}

// load returns path's picture, reading it on a goroutine when it is not
// there yet. A guess (ahead) leaves out files too large to read on spec.
func (c *photoCache) load(path string, ahead bool) *photoLoad {
	key := cacheKey(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if l, ok := c.m[key]; ok {
		return l
	}
	if ahead {
		if st, err := os.Stat(path); err != nil || st.Size() > preloadMaxBytes {
			return nil
		}
	}
	l := &photoLoad{done: make(chan struct{})}
	c.m[key] = l
	go func() {
		l.ph, l.err = openPhoto(path)
		close(l.done)
	}()
	return l
}

// keep forgets every picture but those of paths: the ones around the
// picture on screen.
func (c *photoCache) keep(paths ...string) {
	want := map[string]bool{}
	for _, p := range paths {
		want[cacheKey(p)] = true
	}
	c.mu.Lock()
	for k := range c.m {
		if !want[k] {
			delete(c.m, k)
		}
	}
	c.mu.Unlock()
}
