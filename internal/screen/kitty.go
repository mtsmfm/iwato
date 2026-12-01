package screen

import (
	"bytes"
	"cmp"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"slices"
	"strconv"
)

// Kitty's graphics protocol (APC G): images the program sends in the
// escape codes themselves (t=d: PNG, or raw RGB/RGBA, optionally zlib
// compressed, in chunks), placed at the cursor. The sandbox's files are
// not the host's, so file and shared-memory transmissions are refused,
// which programs take as "send the data inline".
//
// A placement is an image's box on the screen; each row it covers holds a
// Frag of it, so it scrolls with the text and goes to the history with its
// rows. Text written over it does not remove it (as in kitty); clearing the
// whole screen, deleting it with a=d or a full reset does. Unicode
// placeholders (U=1) and animation are not supported.
//
// Output can make images with a few bytes each, so they are bounded like
// the OSC 8 links: by their bytes and their number, evicting first the
// images and placements nothing on the screens or in the history shows,
// then the least recently used. Ids are never reused: a fragment whose
// placement or image was evicted shows nothing.
const (
	maxAPC        = 4 << 20  // one APC string: a command and its base64 chunk
	maxUpload     = 16 << 20 // one image's data as sent, decoded from base64
	maxImageBytes = 32 << 20 // the stored images (PNG) of a terminal
	maxImages     = 1024
	maxPlacements = 4096
	maxImageSide  = 10000
	maxPixels     = 16 << 20 // width × height of one image
	maxPlaceRows  = 1000
)

// Image is an image the program sent, as PNG.
type Image struct {
	PNG  []byte
	W, H int
}

type storedImage struct {
	Image
	id, number uint32 // the program's i= and I=
	used       uint64
}

// Placement is an image placed on the screen. Lengths are thousandths of a
// cell, so that it keeps its place in the grid whatever the font: the box
// it is drawn in (OffX, OffY, W, H) is relative to the top left corner of
// its first cell, column X of its first row. SrcX..SrcH is the part of the
// image shown, in the image's pixels. Below zero, Z draws it under the
// text.
type Placement struct {
	Image                  uint32
	ImageW, ImageH         int
	X                      int
	OffX, OffY, W, H       int
	SrcX, SrcY, SrcW, SrcH int
	Z                      int32
	Cols                   int    // the columns it covers
	ID, ImageID            uint32 // the program's p= and i=
}

type storedPlacement struct {
	Placement
	used uint64
}

// Frag is the part of placement P on a row: the placement's row Y.
type Frag struct {
	P uint32
	Y int
}

// Image returns the image with key (Placement.Image).
func (t *Term) Image(key uint32) (Image, bool) {
	img, ok := t.images[key]
	if !ok {
		return Image{}, false
	}
	return img.Image, true
}

// Placement returns placement key (Frag.P).
func (t *Term) Placement(key uint32) (Placement, bool) {
	p, ok := t.places[key]
	if !ok {
		return Placement{}, false
	}
	return p.Placement, true
}

// SetPixels sets the screen's size in pixels as the client draws it (0 when
// unknown): images are sized in cells from it, and CSI 14 t / 16 t answer
// it.
func (t *Term) SetPixels(width, height int) {
	t.pixelW, t.pixelH = max(width, 0), max(height, 0)
}

// cellPixels is a cell's size in pixels, guessed when the client did not
// say.
func (t *Term) cellPixels() (float64, float64) {
	if t.pixelW <= 0 || t.pixelH <= 0 {
		return 10, 20
	}
	return float64(t.pixelW) / float64(t.cols), float64(t.pixelH) / float64(t.rows)
}

// gcmd is a graphics command's control data: key=value pairs.
type gcmd map[byte]string

func parseGcmd(b []byte) gcmd {
	c := gcmd{}
	for _, kv := range bytes.Split(b, []byte{','}) {
		if len(kv) >= 3 && kv[1] == '=' {
			c[kv[0]] = string(kv[2:])
		}
	}
	return c
}

func (c gcmd) char(k, def byte) byte {
	if v := c[k]; len(v) == 1 {
		return v[0]
	}
	return def
}

func (c gcmd) num(k byte) int {
	// Out of range, n is the nearest int32.
	n, err := strconv.ParseInt(c[k], 10, 32)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0
	}
	return int(n)
}

func (c gcmd) uint(k byte) uint32 {
	n, err := strconv.ParseUint(c[k], 10, 32)
	if err != nil {
		return 0
	}
	return uint32(n)
}

// upload is a chunked transmission in progress (m=1).
type upload struct {
	cmd    gcmd
	data   []byte
	failed string // the error, once it failed: later chunks are dropped
}

// graphics handles a command; big marks one cut short at maxAPC, whose
// data is lost.
func (t *Term) graphics(b []byte, big bool) {
	ctrl, payload, _ := bytes.Cut(b, []byte{';'})
	if big {
		payload = nil
	}
	c := parseGcmd(ctrl)
	// Chunks after the first carry only m (and q).
	if u := t.upload; u != nil && c['a'] == "" && c['i'] == "" && c['I'] == "" {
		if c['q'] != "" {
			u.cmd['q'] = c['q']
		}
		t.chunk(u, payload, big)
		if c.num('m') != 1 {
			t.upload = nil
			t.transmitted(u)
		}
		return
	}
	t.upload = nil
	switch c.char('a', 't') {
	case 't', 'T', 'q':
		u := &upload{cmd: c}
		t.chunk(u, payload, big)
		if c.num('m') == 1 {
			t.upload = u
			return
		}
		t.transmitted(u)
	case 'p':
		key, ok := t.findImage(c)
		if !ok {
			t.graphicsReply(c, "ENOENT:no such image")
			return
		}
		t.graphicsReply(c, t.put(key, c))
	case 'd':
		t.deleteImages(c)
	default:
		t.graphicsReply(c, "EINVAL:unsupported action")
	}
}

func (t *Term) chunk(u *upload, payload []byte, big bool) {
	if u.failed != "" {
		return
	}
	if big {
		u.failed, u.data = "EFBIG:chunk too large", nil
		return
	}
	if m := u.cmd.char('t', 'd'); m != 'd' {
		u.failed = "EBADF:only direct transmission is supported"
		return
	}
	payload = bytes.TrimRight(payload, "=")
	n := base64.RawStdEncoding.DecodedLen(len(payload))
	if len(u.data)+n > maxUpload {
		u.failed, u.data = "EFBIG:image too large", nil
		return
	}
	u.data = slices.Grow(u.data, n)
	k, err := base64.RawStdEncoding.Decode(u.data[len(u.data):len(u.data)+n], payload)
	if err != nil {
		u.failed, u.data = "EINVAL:bad base64", nil
		return
	}
	u.data = u.data[:len(u.data)+k]
}

// transmitted handles a transmission once its last chunk came.
func (t *Term) transmitted(u *upload) {
	c := u.cmd
	if u.failed != "" {
		t.graphicsReply(c, u.failed)
		return
	}
	img, msg := decodeImage(c, u.data)
	if msg != "" {
		t.graphicsReply(c, msg)
		return
	}
	if c.char('a', 't') == 'q' {
		t.graphicsReply(c, "OK")
		return
	}
	id, number := c.uint('i'), c.uint('I')
	if id != 0 && number != 0 {
		t.graphicsReply(c, "EINVAL:both i and I")
		return
	}
	if number != 0 {
		id = t.freeImageID()
		c['i'] = strconv.FormatUint(uint64(id), 10)
	}
	key := t.addImage(img, id, number)
	if c.char('a', 't') == 'T' {
		t.graphicsReply(c, t.put(key, c))
		return
	}
	t.graphicsReply(c, "OK")
}

// decodeImage turns the data of a transmission into PNG.
func decodeImage(c gcmd, data []byte) (Image, string) {
	f := c.num('f')
	if f == 0 {
		f = 32
	}
	w, h := c.num('s'), c.num('v')
	limit := maxUpload
	switch f {
	case 24, 32:
		if w <= 0 || h <= 0 || w > maxImageSide || h > maxImageSide || w*h > maxPixels {
			return Image{}, "EINVAL:bad size"
		}
		limit = w * h * f / 8
	case 100:
	default:
		return Image{}, "EINVAL:unsupported format"
	}
	if c.char('o', 0) == 'z' {
		r, err := zlib.NewReader(bytes.NewReader(data))
		if err != nil {
			return Image{}, "EINVAL:bad zlib data"
		}
		data, err = io.ReadAll(io.LimitReader(r, int64(limit)+1))
		if err != nil {
			return Image{}, "EINVAL:bad zlib data"
		}
	}
	if f == 100 {
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return Image{}, "EBADPNG:not a PNG"
		}
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImageSide || cfg.Height > maxImageSide || cfg.Width*cfg.Height > maxPixels || len(data) > min(limit, maxImageBytes/2) {
			return Image{}, "EFBIG:image too large"
		}
		return Image{PNG: data, W: cfg.Width, H: cfg.Height}, ""
	}
	if len(data) < limit {
		return Image{}, "ENODATA:insufficient image data"
	}
	img, msg := encodeRaw(data, w, h, f)
	if msg == "" && len(img.PNG) > maxImageBytes/2 {
		return Image{}, "EFBIG:image too large"
	}
	return img, msg
}

func encodeRaw(data []byte, w, h, f int) (Image, string) {
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	if f == 32 {
		copy(m.Pix, data)
	} else {
		for i, j := 0, 0; i < w*h*3; i, j = i+3, j+4 {
			m.Pix[j], m.Pix[j+1], m.Pix[j+2], m.Pix[j+3] = data[i], data[i+1], data[i+2], 255
		}
	}
	var b bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, m); err != nil {
		return Image{}, "EINVAL:cannot encode"
	}
	return Image{PNG: b.Bytes(), W: w, H: h}, ""
}

// freeImageID is an image id for a transmission that gave only a number.
func (t *Term) freeImageID() uint32 {
	for {
		t.autoID++
		id := 1<<31 | t.autoID&(1<<31-1)
		if _, ok := t.imageKeys[id]; !ok {
			return id
		}
	}
}

func (t *Term) findImage(c gcmd) (uint32, bool) {
	if id := c.uint('i'); id != 0 {
		key, ok := t.imageKeys[id]
		return key, ok
	}
	if n := c.uint('I'); n != 0 {
		// The newest image with that number.
		best := uint32(0)
		for key, img := range t.images {
			if img.number == n && key > best {
				best = key
			}
		}
		if best != 0 {
			c['i'] = strconv.FormatUint(uint64(t.images[best].id), 10)
			return best, true
		}
	}
	return 0, false
}

// addImage stores img under a new key. An image with the same id is
// replaced and its placements on the screen go.
func (t *Term) addImage(img Image, id, number uint32) uint32 {
	if old, ok := t.imageKeys[id]; ok && id != 0 {
		t.removePlacements(func(_ uint32, p *storedPlacement) bool { return p.Image == old })
		t.dropImage(old)
	}
	if t.lastImage == math.MaxUint32 {
		return 0
	}
	t.evictImages(len(img.PNG))
	t.lastImage++
	key := t.lastImage
	t.imageUse++
	t.images[key] = &storedImage{Image: img, id: id, number: number, used: t.imageUse}
	if id != 0 {
		t.imageKeys[id] = key
	}
	t.imageBytes += len(img.PNG)
	return key
}

func (t *Term) dropImage(key uint32) {
	img, ok := t.images[key]
	if !ok {
		return
	}
	delete(t.images, key)
	if t.imageKeys[img.id] == key {
		delete(t.imageKeys, img.id)
	}
	t.imageBytes -= len(img.PNG)
}

// evictImages makes room for an image of n bytes: images no placement in
// use shows go first, then the least recently used.
func (t *Term) evictImages(n int) {
	full := func() bool { return len(t.images) >= maxImages || t.imageBytes+n > maxImageBytes }
	if !full() {
		return
	}
	shown := map[uint32]bool{}
	for key := range t.placesInUse() {
		if p, ok := t.places[key]; ok {
			shown[p.Image] = true
		}
	}
	keys := make([]uint32, 0, len(t.images))
	for key := range t.images {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b uint32) int {
		if shown[a] != shown[b] {
			if shown[a] {
				return 1
			}
			return -1
		}
		return cmp.Compare(t.images[a].used, t.images[b].used)
	})
	for _, key := range keys {
		if !full() {
			break
		}
		t.dropImage(key)
	}
}

// put places image key at the cursor and, unless C=1, moves the cursor
// past it (scrolling as line feeds would).
func (t *Term) put(key uint32, c gcmd) string {
	img, ok := t.images[key]
	if !ok {
		return "ENOENT:no such image"
	}
	if c.num('U') != 0 {
		return "EINVAL:unicode placeholders are not supported"
	}
	t.imageUse++
	img.used = t.imageUse
	p := Placement{Image: key, ImageW: img.W, ImageH: img.H, Z: int32(c.num('z')), ID: c.uint('p'), ImageID: img.id}
	p.SrcX, p.SrcY = min(max(c.num('x'), 0), img.W), min(max(c.num('y'), 0), img.H)
	p.SrcW, p.SrcH = img.W-p.SrcX, img.H-p.SrcY
	if w := c.num('w'); w > 0 {
		p.SrcW = min(w, p.SrcW)
	}
	if h := c.num('h'); h > 0 {
		p.SrcH = min(h, p.SrcH)
	}
	if p.SrcW <= 0 || p.SrcH <= 0 {
		return "EINVAL:empty source rectangle"
	}
	cw, ch := t.cellPixels()
	offX, offY := min(max(float64(c.num('X')), 0), cw-1), min(max(float64(c.num('Y')), 0), ch-1)
	w, h := float64(p.SrcW), float64(p.SrcH)
	cols, rows := max(c.num('c'), 0), max(c.num('r'), 0)
	switch {
	case cols > 0 && rows > 0:
		w, h = float64(cols)*cw-offX, float64(rows)*ch-offY
	case cols > 0:
		w = float64(cols)*cw - offX
		h = float64(p.SrcH) * w / float64(p.SrcW)
	case rows > 0:
		h = float64(rows)*ch - offY
		w = float64(p.SrcW) * h / float64(p.SrcH)
	}
	milli := func(v, cell float64) int { return int(math.Round(v * 1000 / cell)) }
	p.OffX, p.OffY, p.W, p.H = milli(offX, cw), milli(offY, ch), milli(w, cw), milli(h, ch)
	p.Cols = max(1, (p.OffX+p.W+999)/1000)
	rows = min(max(1, (p.OffY+p.H+999)/1000), maxPlaceRows)
	s := t.scr()
	if p.ID != 0 && p.ImageID != 0 {
		t.removePlacements(func(_ uint32, q *storedPlacement) bool { return q.ImageID == p.ImageID && q.ID == p.ID })
	}
	p.X = s.x
	pk := t.addPlacement(p)
	if pk == 0 {
		return "ENOSPC:too many placements"
	}
	move := c.num('C') != 1
	x0, y0 := s.x, s.y
	for r := 0; r < rows; r++ {
		y := y0 + r
		if move {
			if r > 0 {
				t.index()
			}
			y = s.y
		} else if y >= t.rows {
			break
		}
		s.rows[y].Img = append(s.rows[y].Img, Frag{P: pk, Y: r})
	}
	if move {
		s.x, s.wrapNext = min(x0+p.Cols, t.cols-1), false
	}
	return "OK"
}

func (t *Term) addPlacement(p Placement) uint32 {
	if t.lastPlace == math.MaxUint32 {
		return 0
	}
	if len(t.places) >= maxPlacements {
		t.evictPlacements()
		t.pruneFrags()
	}
	t.lastPlace++
	t.imageUse++
	t.places[t.lastPlace] = &storedPlacement{Placement: p, used: t.imageUse}
	return t.lastPlace
}

// evictPlacements drops the placements no row shows, then, while over
// half the bound, the least recently made.
func (t *Term) evictPlacements() {
	inUse := t.placesInUse()
	for key := range t.places {
		if !inUse[key] {
			delete(t.places, key)
		}
	}
	if len(t.places) <= maxPlacements/2 {
		return
	}
	keys := make([]uint32, 0, len(t.places))
	for key := range t.places {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b uint32) int { return cmp.Compare(t.places[a].used, t.places[b].used) })
	for _, key := range keys[:len(keys)-maxPlacements/2] {
		delete(t.places, key)
	}
}

// pruneFrags drops the screens' fragments of evicted placements, which
// would otherwise pile up on rows a program keeps placing images over.
func (t *Term) pruneFrags() {
	none := func(uint32, *storedPlacement) bool { return false }
	t.removeFrags(&t.main, none)
	t.removeFrags(&t.alt, none)
}

// placesInUse is the set of placements a row of the screens, the history
// or a resize's undo shows.
func (t *Term) placesInUse() map[uint32]bool {
	inUse := map[uint32]bool{}
	add := func(fs []Frag) {
		for _, f := range fs {
			inUse[f.P] = true
		}
	}
	grids := []*grid{&t.main, &t.alt}
	if t.undo != nil {
		grids = append(grids, &t.undo.main, &t.undo.alt)
	}
	for _, g := range grids {
		for _, r := range g.rows {
			add(r.Img)
		}
	}
	for _, l := range t.hist {
		add(l.Img)
	}
	return inUse
}

// removePlacements takes the placements that match off the screen shown,
// and fragments whose placement was evicted.
func (t *Term) removePlacements(match func(key uint32, p *storedPlacement) bool) {
	t.removeFrags(t.scr(), match)
}

func (t *Term) removeFrags(g *grid, match func(key uint32, p *storedPlacement) bool) {
	for _, r := range g.rows {
		if !slices.ContainsFunc(r.Img, func(f Frag) bool { p, ok := t.places[f.P]; return !ok || match(f.P, p) }) {
			continue
		}
		r.Img = slices.DeleteFunc(slices.Clone(r.Img), func(f Frag) bool {
			p, ok := t.places[f.P]
			return !ok || match(f.P, p)
		})
		if len(r.Img) == 0 {
			r.Img = nil
		}
	}
}

// deleteImages handles a=d: lowercase d= removes the placements, uppercase
// also frees the images they show unless a row still shows them (the
// other screen, the history).
func (t *Term) deleteImages(c gcmd) {
	d := c.char('d', 'a')
	free := d >= 'A' && d <= 'Z'
	d |= 0x20
	s := t.scr()
	x, y, z := c.num('x')-1, c.num('y')-1, int32(c.num('z'))
	id, pid := c.uint('i'), c.uint('p')
	if d == 'n' {
		key, ok := t.findImage(c)
		if !ok {
			return
		}
		id = t.images[key].id
	}
	hit := map[uint32]bool{}
	for ry, r := range s.rows {
		for _, f := range r.Img {
			p, ok := t.places[f.P]
			if !ok {
				continue
			}
			covers := func(cx, cy int) bool { return cy == ry && cx >= p.X && cx < p.X+p.Cols }
			var m bool
			switch d {
			case 'a':
				m = true
			case 'i', 'n':
				m = p.ImageID == id && id != 0 && (pid == 0 || p.ID == pid)
			case 'c':
				m = covers(s.x, s.y)
			case 'p':
				m = covers(x, y)
			case 'q':
				m = covers(x, y) && p.Z == z
			case 'x':
				m = x >= p.X && x < p.X+p.Cols
			case 'y':
				m = ry == y
			case 'z':
				m = p.Z == z
			case 'r':
				m = p.ImageID >= uint32(max(x+1, 0)) && p.ImageID <= uint32(max(y+1, 0))
			}
			if m {
				hit[f.P] = true
			}
		}
	}
	images := map[uint32]bool{}
	for key := range hit {
		images[t.places[key].Image] = true
	}
	if (d == 'i' || d == 'n') && id != 0 {
		if key, ok := t.imageKeys[id]; ok {
			images[key] = true
		}
	}
	t.removePlacements(func(key uint32, _ *storedPlacement) bool { return hit[key] })
	if !free {
		return
	}
	shown := map[uint32]bool{}
	for key := range t.placesInUse() {
		if p, ok := t.places[key]; ok {
			shown[p.Image] = true
		}
	}
	for key := range images {
		if !shown[key] {
			t.dropImage(key)
		}
	}
}

// graphicsReply answers a command that named an image (i= or I=), unless
// q= silences it (1: errors only, 2: nothing).
func (t *Term) graphicsReply(c gcmd, msg string) {
	q := c.num('q')
	if q >= 2 || q == 1 && msg == "OK" || c.uint('i') == 0 && c.uint('I') == 0 {
		return
	}
	var b []byte
	b = append(b, "\x1b_G"...)
	sep := ""
	for _, k := range []byte{'i', 'I', 'p'} {
		if c[k] != "" && c[k] != "0" {
			b = fmt.Appendf(b, "%s%c=%d", sep, k, c.uint(k))
			sep = ","
		}
	}
	b = append(b, ';')
	b = append(b, msg...)
	b = append(b, "\x1b\\"...)
	t.reply(string(b))
}

// clearImages forgets every image and placement (a full reset).
func (t *Term) clearImages() {
	clear(t.images)
	clear(t.imageKeys)
	clear(t.places)
	t.imageBytes, t.upload = 0, nil
}
