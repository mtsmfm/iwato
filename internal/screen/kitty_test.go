package screen

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func pngData(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func replies(tm *Term) *[]string {
	var out []string
	tm.Reply = func(b []byte) { out = append(out, string(b)) }
	return &out
}

// frags lists each screen row's fragments as "row:placement/y".
func frags(tm *Term) []Frag {
	var out []Frag
	for y := range tm.rows {
		for _, f := range tm.Row(y).Img {
			out = append(out, Frag{P: f.P, Y: y*100 + f.Y})
		}
	}
	return out
}

func TestKittyTransmitAndPlace(t *testing.T) {
	tm := New(20, 5)
	tm.SetPixels(200, 100) // 10×20 pixel cells
	got := replies(tm)
	tm.Write([]byte("ab\x1b_Ga=T,f=100,i=7;" + base64.StdEncoding.EncodeToString(pngData(t, 25, 50)) + "\x1b\\"))
	if strings.Join(*got, "|") != "\x1b_Gi=7;OK\x1b\\" {
		t.Fatalf("replies %q", *got)
	}
	p, ok := tm.Placement(1)
	// 25×50 pixels at 10×20 per cell: 2.5×2.5 cells over 3 columns and 3 rows.
	if !ok || p.X != 2 || p.W != 2500 || p.H != 2500 || p.Cols != 3 || p.ImageID != 7 {
		t.Fatalf("placement %+v", p)
	}
	if f := frags(tm); len(f) != 3 || f[0] != (Frag{1, 0}) || f[2] != (Frag{1, 202}) {
		t.Fatalf("fragments %v", f)
	}
	// The cursor ends after the image on its last row.
	if x, y := tm.Cursor(); x != 5 || y != 2 {
		t.Fatalf("cursor %d,%d", x, y)
	}
	img, ok := tm.Image(p.Image)
	if !ok || img.W != 25 || img.H != 50 {
		t.Fatalf("image %v %+v", ok, img)
	}
	// Scrolling takes the fragments to the history with their rows.
	tm.Write([]byte("\r\n\r\n\r\n\r\n"))
	if l, _ := tm.HistLine(0); len(l.Img) != 1 || l.Img[0] != (Frag{1, 0}) {
		t.Fatalf("history %+v", l)
	}
}

func TestKittyChunkedRawAndQueries(t *testing.T) {
	tm := New(20, 5)
	got := replies(tm)
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	zw.Write(bytes.Repeat([]byte{255, 0, 0}, 4*2))
	zw.Close()
	data := base64.StdEncoding.EncodeToString(z.Bytes())
	half := len(data) / 8 * 4
	tm.Write([]byte("\x1b_Ga=t,f=24,s=4,v=2,o=z,i=3,m=1;" + data[:half] + "\x1b\\\x1b_Gm=0;" + data[half:] + "\x1b\\"))
	tm.Write([]byte("\x1b_Ga=q,t=f,i=31;" + base64.StdEncoding.EncodeToString([]byte("/tmp/x.png")) + "\x1b\\"))
	tm.Write([]byte("\x1b_Ga=p,i=4\x1b\\"))
	tm.Write([]byte("\x1b_Ga=t,f=32,s=4,v=2,i=5,q=1;AAAA\x1b\\"))
	want := []string{"\x1b_Gi=3;OK\x1b\\", "\x1b_Gi=31;EBADF:only direct transmission is supported\x1b\\", "\x1b_Gi=4;ENOENT:no such image\x1b\\", "\x1b_Gi=5;ENODATA:insufficient image data\x1b\\"}
	if strings.Join(*got, "|") != strings.Join(want, "|") {
		t.Fatalf("replies %q", *got)
	}
	key := tm.imageKeys[3]
	if img, ok := tm.Image(key); !ok || img.W != 4 || img.H != 2 {
		t.Fatalf("image %+v", img)
	} else if m, err := png.Decode(bytes.NewReader(img.PNG)); err != nil || color.NRGBAModel.Convert(m.At(3, 1)) != (color.NRGBA{255, 0, 0, 255}) {
		t.Fatalf("pixels %v %v", err, m.At(3, 1))
	}
}

func TestKittyBounds(t *testing.T) {
	tm := New(20, 4)
	png := base64.StdEncoding.EncodeToString(pngData(t, 10, 20))
	tm.Write([]byte("\x1b_Ga=t,f=100,i=1,q=2;" + png + "\x1b\\"))
	// Placing over the same cell again and again: evicted placements
	// leave no fragments behind.
	for range maxPlacements + 10 {
		tm.Write([]byte("\x1b_Ga=p,i=1,C=1,q=2\x1b\\"))
	}
	if n := len(tm.Row(0).Img); n > maxPlacements {
		t.Fatalf("%d fragments on the row", n)
	}
	// An image the history still shows outlives d=A.
	tm.Write([]byte("\x1b[2J\x1b[H\x1b_Ga=p,i=1,q=2\x1b\\\r\n\r\n\r\n\r\n\r\n\x1b_Ga=d,d=A\x1b\\"))
	if _, ok := tm.imageKeys[1]; !ok {
		t.Fatal("image shown by the history was freed")
	}
}

func TestKittyDeleteAndClear(t *testing.T) {
	tm := New(20, 6)
	tm.SetPixels(200, 120)
	png := base64.StdEncoding.EncodeToString(pngData(t, 10, 20))
	// Two placements of image 1 (p=1 twice: the second replaces the first)
	// and one of image 2, none moving the cursor.
	tm.Write([]byte("\x1b_Ga=t,f=100,i=1,q=2;" + png + "\x1b\\\x1b_Ga=t,f=100,i=2,q=2;" + png + "\x1b\\"))
	tm.Write([]byte("\x1b_Ga=p,i=1,p=1,C=1,q=2\x1b\\\x1b[3;1H\x1b_Ga=p,i=1,p=1,C=1,q=2\x1b\\\x1b[5;5H\x1b_Ga=p,i=2,C=1,q=2\x1b\\"))
	if f := frags(tm); len(f) != 2 || f[0].Y != 200 || f[1].Y != 400 {
		t.Fatalf("fragments %v", f)
	}
	// Erasing below the cursor keeps them; deleting image 1's frees it.
	tm.Write([]byte("\x1b[H\x1b[J\x1b_Ga=d,d=I,i=1\x1b\\"))
	if f := frags(tm); len(f) != 1 || f[0].Y != 400 {
		t.Fatalf("fragments after delete %v", f)
	}
	if _, ok := tm.imageKeys[1]; ok {
		t.Fatal("image 1 kept")
	}
	tm.Write([]byte("\x1b[2J"))
	if f := frags(tm); len(f) != 0 {
		t.Fatalf("fragments after clear %v", f)
	}
}
