package main

import (
	"fmt"
	"strings"
	"testing"
	"unsafe"
)

// rec logs actions; consecutive moves and wheels collapse into one entry.
type rec struct {
	log  []string
	x, y int
}

func (r *rec) add(s string) {
	if len(r.log) > 0 && r.log[len(r.log)-1] == s && (s == "move" || s == "wheel") {
		return
	}
	r.log = append(r.log, s)
}
func (r *rec) Move(dx, dy int)      { r.x += dx; r.y += dy; r.add("move") }
func (r *rec) Wheel(v, h int)       { r.add("wheel") }
func (r *rec) Haptic()              { r.add("~") }
func (r *rec) Key(k string, d bool) { r.add(k + sign(d)) }
func (r *rec) Button(b int, d bool) { r.add("LRM"[b:b+1] + sign(d)) }
func (r *rec) Nav(dir string) bool  { r.Key(dir, true); r.Key(dir, false); return true }
func sign(d bool) string {
	if d {
		return "+"
	}
	return "-"
}

// f builds a frame: n fingers at time t moving dx,dy (and pinch dp).
func f(n int, t, dx, dy float64, dp ...float64) Frame {
	fr := Frame{N: n, T: t, DX: dx, DY: dy}
	if len(dp) > 0 {
		fr.DP = dp[0]
	}
	return fr
}

// drag returns k frames of n fingers moving dx,dy every 16 ms starting at t.
func drag(n int, t, dx, dy float64, k int) []Frame {
	var fs []Frame
	for i := 1; i <= k; i++ {
		fs = append(fs, f(n, t+float64(i*16), dx, dy))
	}
	return fs
}

func seq(parts ...any) []Frame {
	var fs []Frame
	for _, p := range parts {
		switch v := p.(type) {
		case Frame:
			fs = append(fs, v)
		case []Frame:
			fs = append(fs, v...)
		}
	}
	return fs
}

func TestGestures(t *testing.T) {
	tests := []struct {
		name   string
		frames []Frame
		want   string
	}{
		{"move", seq(f(1, 0, 0, 0), drag(1, 0, 5, 0, 5), f(0, 100, 0, 0)), "move"},
		{"tap", seq(f(1, 0, 0, 0), f(0, 80, 0, 0)), "L+ L- ~"},
		{"slow press is not a tap", seq(f(1, 0, 0, 0), f(0, 400, 0, 0)), ""},
		{"double tap", seq(f(1, 0, 0, 0), f(0, 80, 0, 0), f(1, 150, 0, 0), f(0, 220, 0, 0)), "L+ L- ~ L+ L-"},
		{"tap then drag", seq(f(1, 0, 0, 0), f(0, 80, 0, 0), f(1, 150, 0, 0), drag(1, 150, 5, 5, 10), f(0, 400, 0, 0)), "L+ L- ~ L+ move L-"},
		{"touch long after tap moves", seq(f(1, 0, 0, 0), f(0, 80, 0, 0), f(1, 600, 0, 0), drag(1, 600, 5, 0, 3), f(0, 700, 0, 0)), "L+ L- ~ move"},
		{"two finger tap", seq(f(2, 0, 0, 0), f(0, 120, 0, 0)), "R+ R- ~"},
		{"staggered two finger tap", seq(f(1, 0, 0, 0), f(2, 20, 0, 0), f(1, 110, 0, 0), f(0, 140, 0, 0)), "R+ R- ~"},
		{"three finger tap", seq(f(3, 0, 0, 0), f(0, 150, 0, 0)), "M+ M- ~"},
		{"scroll", seq(f(2, 0, 0, 0), drag(2, 0, 0, -6, 10), f(0, 300, 0, 0)), "wheel"},
		{"pinch", seq(f(2, 0, 0, 0), f(2, 50, 0, 0, 20), f(2, 66, 0, 0, 40), f(2, 82, 0, 0, 40), f(2, 98, 0, 0, 40), f(0, 200, 0, 0)), "Ctrl+ wheel Ctrl-"},
		{"3 up task view", seq(f(3, 0, 0, 0), drag(3, 0, 0, -10, 8), f(0, 300, 0, 0)), "Win+ Tab+ Tab- Win- ~"},
		{"3 down desktop", seq(f(3, 0, 0, 0), drag(3, 0, 0, 10, 8), f(0, 300, 0, 0)), "Win+ D+ D- Win- ~"},
		{"3 right switcher", seq(f(3, 0, 0, 0), drag(3, 0, 10, 0, 12), f(0, 400, 0, 0)),
			"Alt+ Tab+ Tab- ~ Right+ Right- ~ Right+ Right- ~ Alt-"},
		{"3 left switcher", seq(f(3, 0, 0, 0), drag(3, 0, -10, 0, 5), f(0, 400, 0, 0)), "Alt+ Shift+ Tab+ Tab- Shift- ~ Alt-"},
		{"switcher follows the fingers in 2D", seq(f(3, 0, 0, 0), drag(3, 0, 10, 0, 3), drag(3, 48, 0, 10, 4), drag(3, 112, -8, 8, 4), f(0, 400, 0, 0)),
			"Alt+ Tab+ Tab- ~ Down+ Down- ~ Left+ Left- Down+ Down- ~ Alt-"},
		{"slanted horizontal swipe stays on its row", seq(f(3, 0, 0, 0), drag(3, 0, 10, 0, 3), drag(3, 48, 10, 4, 12), f(0, 400, 0, 0)),
			"Alt+ Tab+ Tab- ~ Right+ Right- ~ Right+ Right- ~ Right+ Right- ~ Alt-"},
		{"quick 3-finger flick is a quick Alt+Tab", seq(f(3, 0, 0, 0), f(3, 16, 15, 0), f(3, 32, 15, 0), f(0, 40, 0, 0)), "Alt+ Tab+ Tab- ~ Alt-"},
		{"quick 4-finger flick still changes desktop", seq(f(4, 0, 0, 0), f(4, 16, 15, 0), f(4, 32, 15, 0), f(0, 40, 0, 0)), "Ctrl+ Win+ Right+ Right- Win- Ctrl- ~"},
		{"travel while fingers land counts", seq(f(2, 0, 0, 0), f(2, 10, 8, 0), f(3, 20, 8, 0), f(4, 30, 8, 0), drag(4, 30, 8, 0, 3), f(0, 200, 0, 0)),
			"Ctrl+ Win+ Right+ Right- Win- Ctrl- ~"},
		{"a finger lost mid-swipe does not restart the wait", seq(f(4, 0, 0, 0), f(4, 16, 8, 0), f(3, 24, 0, 0), f(4, 30, 8, 0), f(4, 46, 8, 0), f(0, 300, 0, 0)),
			"Ctrl+ Win+ Right+ Right- Win- Ctrl- ~"},
		{"diagonal start opens the switcher", seq(f(3, 0, 0, 0), drag(3, 0, 8, -8, 4), f(0, 400, 0, 0)), "Alt+ Tab+ Tab- ~ Alt-"},
		{"4 fingers cross several desktops", seq(f(4, 0, 0, 0), drag(4, 0, 10, 0, 20), f(0, 400, 0, 0)),
			"Ctrl+ Win+ Right+ Right- Win- Ctrl- ~ Ctrl+ Win+ Right+ Right- Win- Ctrl- ~"},
		{"staggered 3 fingers never move the cursor", seq(f(1, 0, 0, 0), f(1, 8, 3, 0), f(2, 15, 0, 0), f(2, 25, 2, 0), f(3, 30, 0, 0), drag(3, 30, 0, -10, 8), f(0, 300, 0, 0)),
			"move Win+ Tab+ Tab- Win- ~"},
		{"4 left desktop", seq(f(4, 0, 0, 0), drag(4, 0, -10, 0, 8), f(0, 300, 0, 0)), "Ctrl+ Win+ Left+ Left- Win- Ctrl- ~"},
		{"5 fingers ignored", seq(f(5, 0, 0, 0), drag(5, 0, -10, 0, 8), f(0, 300, 0, 0)), ""},
	}
	for _, tc := range tests {
		r := &rec{}
		e := NewEngine(defaultConfig(), r)
		for _, fr := range tc.frames {
			e.Frame(fr)
		}
		if got := strings.Join(r.log, " "); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestPinchWithOneFingerMoving(t *testing.T) {
	// Thumb still, index moving away: centroid travel and spread grow together.
	r := &rec{}
	e := NewEngine(defaultConfig(), r)
	for _, fr := range seq(f(2, 0, 0, 0), f(2, 50, 5, 0, 8), f(2, 66, 5, 0, 8), f(2, 82, 5, 0, 8), f(0, 200, 0, 0)) {
		e.Frame(fr)
	}
	if got := strings.Join(r.log, " "); got != "Ctrl+ wheel Ctrl-" {
		t.Errorf("got %q, want a zoom", got)
	}
}

func TestGlide(t *testing.T) {
	flick := func(lift float64) (*Engine, *rec) {
		r := &rec{}
		e := NewEngine(defaultConfig(), r)
		for _, fr := range seq(f(2, 0, 0, 0), drag(2, 0, 0, 12, 8), f(0, lift, 0, 0)) {
			e.Frame(fr)
		}
		return e, r
	}
	e, r := flick(140) // lifted while moving fast
	n := len(r.log)
	steps := 0
	for e.Glide(8) {
		steps++
	}
	if steps < 20 || len(r.log) == n && r.log[n-1] != "wheel" {
		t.Errorf("flick should coast: %d steps", steps)
	}
	if e, _ = flick(400); e.Gliding() { // stopped, then lifted
		t.Error("fingers that stopped must not coast")
	}
	e, _ = flick(140)
	e.Frame(f(1, 300, 0, 0))
	if e.Gliding() {
		t.Error("touching the pad must stop the glide")
	}
}

// Rects measured on a real Windows 11 Alt+Tab with two rows.
func TestSwitcherWrapDetection(t *testing.T) {
	r1a, r1b, r2 := rect{463, 328}, rect{721, 328}, rect{711, 518}
	for _, c := range []struct {
		dir  string
		a, b rect
		want bool
	}{
		{"Right", r1a, r1b, true},
		{"Down", r1b, r2, true},
		{"Down", r2, r1b, false},  // bottom row wrapped to the top
		{"Up", r1b, r2, false},    // top row wrapped to the bottom
		{"Right", r1b, r2, false}, // end of a row jumps to the next one
		{"Left", r1a, r2, false},
	} {
		if got := went(c.dir, c.a, c.b); got != c.want {
			t.Errorf("%s %v -> %v: got %v", c.dir, c.a, c.b, got)
		}
	}
}

// The QR code must lead with an address the phone can reach: a VPN adapter that holds the
// default route (10.x) must not come before the real Wi-Fi or Ethernet address.
func TestRankAddrs(t *testing.T) {
	all := []addr{{"OpenVPN TAP-Windows", "10.8.0.2"}, {"vEthernet (WSL)", "172.20.0.1"}, {"Wi-Fi", "192.168.1.20"}, {"Ethernet", "10.104.121.5"}}
	for def, want := range map[string]string{"10.8.0.2": "Wi-Fi", "192.168.1.20": "Wi-Fi", "10.104.121.5": "Ethernet", "": "Wi-Fi"} {
		got := rankAddrs(all, def)
		realFirst := got[0].Name == want && (got[1].Name == "Wi-Fi" || got[1].Name == "Ethernet")
		virtLast := strings.Contains(got[2].Name, "TAP") || strings.Contains(got[2].Name, "WSL")
		if len(got) != 4 || !realFirst || !virtLast {
			t.Errorf("default route %q: %v, want %s first and the VPN/virtual adapters last", def, got, want)
		}
	}
}

func TestResetReleasesEverything(t *testing.T) {
	r := &rec{}
	e := NewEngine(defaultConfig(), r)
	for _, fr := range seq(f(3, 0, 0, 0), drag(3, 0, 10, 0, 5)) { // switcher open, Alt held
		e.Frame(fr)
	}
	e.Button(0, true)
	e.Reset()
	got := strings.Join(r.log, " ")
	if !strings.HasSuffix(got, "Alt- L-") && !strings.HasSuffix(got, "L- Alt-") {
		t.Errorf("Reset left something held: %q", got)
	}
	// After a reset (reconnection), the first touch must not jump or drag.
	r.log = nil
	e.Frame(f(1, 5, 0, 0))
	e.Frame(f(0, 50, 0, 0))
	if got := strings.Join(r.log, " "); got != "L+ L- ~" {
		t.Errorf("after reset: %q", got)
	}
}

func TestMoveGain(t *testing.T) {
	cfg := defaultConfig()
	cfg.Accel = 0
	r := &rec{}
	e := NewEngine(cfg, r)
	e.Sens = 1.5
	for _, fr := range seq(f(1, 0, 0, 0), drag(1, 0, 1, -1, 10), f(0, 300, 0, 0)) {
		e.Frame(fr)
	}
	if r.x != 15 || r.y != -15 {
		t.Errorf("sub-pixel moves lost: %d,%d want 15,-15", r.x, r.y)
	}
}

func TestInputLayout(t *testing.T) {
	if s := fmt.Sprint(unsafe.Sizeof(mouseInput{}), unsafe.Sizeof(keyInput{})); s != "40 40" {
		t.Errorf("INPUT sizes %s, SendInput needs 40", s)
	}
}
