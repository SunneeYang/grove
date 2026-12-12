package views

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/skip2/go-qrcode"

	"grove/internal/remote/peer"
)

func TestPairingQRWindow(t *testing.T) {
	now := time.Now()
	uri, err := peer.FormatInvite("127.0.0.1:29418", "sha256:"+strings.Repeat("ab", 32), make([]byte, 16))
	if err != nil {
		t.Fatal(err)
	}
	w := peer.PairingWindowState{Active: true, InviteURI: uri, ExpiresAt: now.Add(120 * time.Second)}
	data, err := pairingQR(w, now)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	code, err := qrcode.New(uri, qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	bits := code.Bitmap()
	for y, row := range bits {
		for x, on := range row {
			r, _, _, _ := img.At(x*8+4, y*8+4).RGBA()
			if (r == 0) != on {
				t.Fatal("QR does not match invite")
			}
		}
	}
	if data, err := pairingQR(w, w.ExpiresAt); data != nil || err == nil {
		t.Fatal("expired QR")
	}
	w.Active = false
	if data, err := pairingQR(w, now); data != nil || err == nil {
		t.Fatal("cancelled QR")
	}
}

func TestPairingImageCache(t *testing.T) {
	now := time.Now()
	uri, err := peer.FormatInvite("127.0.0.1:29418", "sha256:"+strings.Repeat("ab", 32), make([]byte, 16))
	if err != nil {
		t.Fatal(err)
	}
	w := peer.PairingWindowState{Active: true, InviteURI: uri, ExpiresAt: now.Add(120 * time.Second)}
	var q pairingImage
	var timer func()
	var expiry time.Time
	starts := 0
	after := func(d time.Duration, f func()) func() {
		starts++
		timer = f
		return func() { timer = nil }
	}
	expire := func(deadline time.Time) { expiry = deadline }
	q.update(w, now, after, expire)
	src := q.source
	q.update(w, now.Add(time.Second), after, expire)
	if starts != 1 || src == nil || q.source != src {
		t.Fatal("re-encoded live invite")
	}
	timer()
	if q.window.Active || q.source != nil || expiry != w.ExpiresAt {
		t.Fatal("cache survived expiry")
	}
	q.update(w, now, after, expire)
	q.update(peer.PairingWindowState{}, now, after, expire)
	if timer != nil || q.source != nil || q.window.InviteURI != "" {
		t.Fatal("cache survived cancellation")
	}
}
