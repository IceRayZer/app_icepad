package main

import (
	"math"
	"strconv"
	"strings"
)

// Out is what the engine drives: SendInput on Windows, a recorder in tests.
type Out interface {
	Move(dx, dy int)
	Button(b int, down bool) // 0 left, 1 right, 2 middle
	Wheel(v, h int)          // 120 = one notch; v>0 scrolls up, h>0 scrolls right
	Key(name string, down bool)
	Nav(dir string) bool // arrow in the window switcher; false when already at that edge
	Haptic()
}

// Config is touchpad.json. Distances are phone CSS pixels, times are milliseconds.
type Config struct {
	Port           int
	Token          string
	Accel          float64 // extra gain per px/ms of finger speed (the phone's slider overrides it)
	MaxGain        float64
	ScrollSpeed    float64 // wheel units per px (120 = one notch)
	NaturalScroll  bool
	GlideMs        float64 // two-finger scroll keeps going after a flick, slowing with this time constant; 0 = off
	ZoomStep       float64 // pinch: one zoom notch per this % change of the finger spread
	TapMs          float64
	TapMovePx      float64
	DragWindowMs   float64           // tap then touch again within this = drag / double click
	DecisionMs     float64           // wait after the last finger lands before choosing a 2/3/4-finger gesture
	SwipePx        float64           // 3/4-finger travel that starts a swipe
	SwitcherStepPx float64           // travel per window in the window switcher, any direction
	DesktopStepPx  float64           // travel per virtual desktop
	Tap            map[string]string // fingers -> left | right | middle | ""
	Swipe          map[string]string // "3up".."4right" -> key combo ("Win+Tab") | switcher | desktops | ""
}

func defaultConfig() Config {
	return Config{
		Port: 8765, Accel: 0.5, MaxGain: 3, ScrollSpeed: 4, NaturalScroll: true, GlideMs: 450, ZoomStep: 10,
		TapMs: 220, TapMovePx: 12, DragWindowMs: 220, DecisionMs: 40,
		SwipePx: 22, SwitcherStepPx: 32, DesktopStepPx: 110,
		Tap: map[string]string{"1": "left", "2": "right", "3": "middle"},
		Swipe: map[string]string{
			"3up": "Win+Tab", "3down": "Win+D", "3left": "switcher", "3right": "switcher",
			"4up": "Win+Tab", "4down": "Win+D", "4left": "desktops", "4right": "desktops",
		},
	}
}

// Frame is one message from the phone: finger count, centroid deltas (px) and spread change (100 × ln ratio).
type Frame struct {
	N          int
	T          float64 // phone clock, ms
	DX, DY, DP float64
}

const (
	idle    = iota
	pending // 2+ fingers, waiting for the count to settle and a movement to pick a gesture
	moving
	dragging
	scrolling
	pinching
	switching // Alt held, arrows follow the fingers in 2D
	desktops
	done // gesture fired or rejected, ignore until all fingers are up
)

var buttons = map[string]int{"left": 0, "right": 1, "middle": 2}

type Engine struct {
	cfg                     Config
	out                     Out
	Sens, ScrollSens, Accel float64 // set from the phone

	mode, n, maxN          int
	t0, tLast, tInc, tapUp float64
	sx, sy, path, pinch    float64
	rx, ry, rv, rh, rz     float64 // sub-unit remainders
	stepX, stepY           float64 // travel not yet turned into a switcher/desktop step
	vv, vh, fv, tScroll    float64 // scroll speed (wheel units/ms), finger speed (px/ms), last scroll time
	gliding                bool
	keys                   map[string]bool
	btns                   [3]bool
}

func NewEngine(cfg Config, out Out) *Engine {
	return &Engine{cfg: cfg, out: out, Sens: 2.5, ScrollSens: 1, Accel: cfg.Accel, keys: map[string]bool{}, tapUp: math.Inf(-1)}
}

func (e *Engine) Frame(f Frame) {
	dt := f.T - e.tLast
	e.tLast = f.T
	if f.N == 0 {
		if e.n > 0 {
			e.lift(f.T)
		}
		return
	}
	if e.n == 0 {
		e.gliding = false // touching the pad stops a glide, like a real touchpad
		e.mode, e.maxN, e.t0 = moving, 1, f.T
		e.sx, e.sy, e.path, e.pinch, e.rx, e.ry, e.rv, e.rh, e.rz = 0, 0, 0, 0, 0, 0, 0, 0, 0
		e.vv, e.vh, e.fv = 0, 0, 0
		if f.N == 1 && f.T-e.tapUp < e.cfg.DragWindowMs {
			e.btn(0, true) // press on touch: second half of a double click, or a drag
			e.mode = dragging
		}
	}
	if f.N > e.n && f.N > 1 {
		// Only a new maximum restarts the wait: a finger the screen loses and finds again mid-swipe costs nothing.
		if f.N > e.maxN {
			e.maxN, e.tInc = f.N, f.T
		}
		// Travel made while the other fingers land still counts toward the swipe.
		if e.mode == moving || e.mode == dragging {
			e.finish()
			e.mode, e.sx, e.sy, e.pinch = pending, 0, 0, 0
		}
	} else if f.N < e.n && (e.mode == scrolling || e.mode == pinching) {
		if e.mode == scrolling {
			e.startGlide(f.T) // fingers rarely leave together: the first one up ends the scroll
		}
		e.finish()
	}
	e.n = f.N

	e.sx += f.DX
	e.sy += f.DY
	e.pinch += f.DP
	e.path += math.Hypot(f.DX, f.DY)
	switch e.mode {
	case moving, dragging:
		e.move(f.DX, f.DY, dt)
	case pending:
		if f.T-e.tInc >= e.cfg.DecisionMs {
			e.decide()
		}
	case scrolling:
		e.scroll(f.DX, f.DY, dt)
	case pinching:
		e.zoom(f.DP)
	case switching:
		e.switchStep(f.DX, f.DY)
	case desktops:
		e.stepX += f.DX
		for ; e.stepX >= e.cfg.DesktopStepPx; e.stepX -= e.cfg.DesktopStepPx {
			e.Combo("Ctrl+Win+Right")
			e.out.Haptic()
		}
		for ; e.stepX <= -e.cfg.DesktopStepPx; e.stepX += e.cfg.DesktopStepPx {
			e.Combo("Ctrl+Win+Left")
			e.out.Haptic()
		}
	}
}

func (e *Engine) decide() {
	c := e.cfg
	d, p := math.Hypot(e.sx, e.sy), math.Abs(e.pinch)
	switch {
	// One finger often does all the pinching, which moves the centroid as much as the spread: compare against half.
	case e.maxN == 2 && p > c.TapMovePx/2 && p > d/2:
		e.mode = pinching
		e.key("Ctrl", true)
		e.zoom(e.pinch)
	case e.maxN == 2 && d > c.TapMovePx:
		e.mode = scrolling
		e.scroll(e.sx, e.sy, 16) // the travel spent deciding scrolls too: nothing lost
	case e.maxN <= 4 && e.maxN >= 3 && d > c.SwipePx:
		// Up/down only when clearly vertical: a diagonal start opens the switcher, where every direction works.
		dir := "right"
		switch {
		case math.Abs(e.sy) > 1.5*math.Abs(e.sx) && e.sy < 0:
			dir = "up"
		case math.Abs(e.sy) > 1.5*math.Abs(e.sx):
			dir = "down"
		case e.sx < 0:
			dir = "left"
		}
		e.mode, e.stepX, e.stepY = done, 0, 0
		a := c.Swipe[strconv.Itoa(e.maxN)+dir]
		switch a {
		case "switcher":
			e.mode = switching
			e.key("Alt", true)
			if dir == "left" {
				e.Combo("Shift+Tab")
			} else {
				e.Combo("Tab")
			}
		case "desktops":
			e.mode = desktops
			if dir == "left" {
				e.Combo("Ctrl+Win+Left")
			} else {
				e.Combo("Ctrl+Win+Right")
			}
		case "":
		default:
			e.Combo(a)
		}
		if a != "" {
			e.out.Haptic()
		}
	case e.maxN > 4:
		e.mode = done
	}
}

// gain is the speed curve shared by pointer and scroll: 1 when slow (precise), up to MaxGain on a fast swipe.
func (e *Engine) gain(dx, dy, dt float64) float64 {
	return math.Min(1+e.Accel*math.Hypot(dx, dy)/math.Max(dt, 4), e.cfg.MaxGain)
}

func (e *Engine) move(dx, dy, dt float64) {
	g := e.Sens * e.gain(dx, dy, dt)
	e.rx += dx * g
	e.ry += dy * g
	ix, iy := math.Trunc(e.rx), math.Trunc(e.ry)
	if ix != 0 || iy != 0 {
		e.rx -= ix
		e.ry -= iy
		e.out.Move(int(ix), int(iy))
	}
}

func (e *Engine) scroll(dx, dy, dt float64) {
	k := e.cfg.ScrollSpeed * e.ScrollSens * e.gain(dx, dy, dt)
	if !e.cfg.NaturalScroll {
		k = -k
	}
	t := math.Max(dt, 4)
	e.vv = (e.vv + dy*k/t) / 2 // smoothed over the last frames, for the glide
	e.vh = (e.vh - dx*k/t) / 2
	e.fv = (e.fv + math.Hypot(dx, dy)/t) / 2
	e.tScroll = e.tLast
	e.rv += dy * k
	e.rh -= dx * k
	e.wheel()
}

func (e *Engine) wheel() {
	v, h := math.Trunc(e.rv), math.Trunc(e.rh)
	if v != 0 || h != 0 {
		e.rv -= v
		e.rh -= h
		e.out.Wheel(int(v), int(h))
	}
}

// startGlide keeps a flicked scroll going. Fingers that stopped before lifting stop the view, as on a touchpad.
func (e *Engine) startGlide(t float64) {
	e.gliding = e.cfg.GlideMs > 0 && t-e.tScroll < 50 && e.fv > 0.3
}

func (e *Engine) Gliding() bool { return e.gliding }

// Glide advances a glide by dt ms (driven by a timer, the phone sends nothing once the fingers are up).
// It returns false when the glide is over.
func (e *Engine) Glide(dt float64) bool {
	if !e.gliding {
		return false
	}
	keep := math.Exp(-dt / e.cfg.GlideMs)
	travel := e.cfg.GlideMs * (1 - keep) // exact integral of the decaying speed over dt
	e.rv += e.vv * travel
	e.rh += e.vh * travel
	e.vv *= keep
	e.vh *= keep
	e.wheel()
	e.gliding = math.Hypot(e.vv, e.vh) > 0.05
	return e.gliding
}

// zoom sends whole notches only: browsers zoom one step per Ctrl+wheel event whatever its size.
// The spread is on a log scale, so the same pinch gives the same zoom however far apart the fingers are.
func (e *Engine) zoom(dp float64) {
	e.rz += dp
	for ; e.rz >= e.cfg.ZoomStep; e.rz -= e.cfg.ZoomStep {
		e.out.Wheel(120, 0)
	}
	for ; e.rz <= -e.cfg.ZoomStep; e.rz += e.cfg.ZoomStep {
		e.out.Wheel(-120, 0)
	}
}

// switchStep moves the switcher selection one step per SwitcherStepPx of travel in 8 directions.
// Within 30° of an axis the step is straight, and the sideways drift is dropped at each step,
// so a slightly slanted horizontal swipe never jumps a row. At an edge the selection stays put.
func (e *Engine) switchStep(dx, dy float64) {
	e.stepX += dx
	e.stepY += dy
	size := e.cfg.SwitcherStepPx
	for math.Hypot(e.stepX, e.stepY) >= size {
		ux, uy := math.Copysign(1, e.stepX), math.Copysign(1, e.stepY)
		if math.Abs(e.stepY) < 0.58*math.Abs(e.stepX) { // tan 30°
			uy = 0
		} else if math.Abs(e.stepX) < 0.58*math.Abs(e.stepY) {
			ux = 0
		}
		moved := false
		if ux != 0 {
			moved = e.out.Nav(map[float64]string{-1: "Left", 1: "Right"}[ux])
		}
		if uy != 0 {
			moved = e.out.Nav(map[float64]string{-1: "Up", 1: "Down"}[uy]) || moved
		}
		if moved {
			e.out.Haptic() // no tick against an edge: you feel the wall
		}
		n := math.Hypot(ux, uy)
		along := (e.stepX*ux+e.stepY*uy)/n - size
		e.stepX, e.stepY = ux/n*along, uy/n*along
	}
}

func (e *Engine) lift(t float64) {
	tap := t-e.t0 < e.cfg.TapMs && e.path < e.cfg.TapMovePx
	switch e.mode {
	case pending:
		if !tap {
			e.decide() // a quick swipe lifted before the decision still counts (quick Alt+Tab, one desktop)
			if e.mode == scrolling {
				e.startGlide(t)
			}
			break
		}
		fallthrough
	case moving:
		if tap {
			if b, ok := buttons[e.cfg.Tap[strconv.Itoa(e.maxN)]]; ok {
				e.btn(b, true)
				e.btn(b, false)
				e.out.Haptic()
			}
			if e.maxN == 1 {
				e.tapUp = t
			}
		}
	case dragging:
		if tap {
			e.tapUp = t // allows triple click
		}
	case scrolling:
		e.startGlide(t)
	}
	e.finish()
	e.mode, e.n = idle, 0
}

// finish releases whatever the current gesture holds.
func (e *Engine) finish() {
	switch e.mode {
	case dragging:
		e.btn(0, false)
	case pinching:
		e.key("Ctrl", false)
	case switching:
		e.key("Alt", false)
	}
	e.mode = done
}

func (e *Engine) btn(b int, down bool) {
	if e.btns[b] != down {
		e.btns[b] = down
		e.out.Button(b, down)
	}
}

func (e *Engine) key(k string, down bool) {
	if e.keys[k] != down {
		e.keys[k] = down
		e.out.Key(k, down)
	}
}

// Button is the on-screen button: held as long as the finger stays on it.
func (e *Engine) Button(b int, down bool) {
	if b >= 0 && b < 3 {
		e.btn(b, down)
	}
}

// Combo taps a key combo like "Ctrl+Win+Left", leaving keys already held (Alt in the switcher) alone.
func (e *Engine) Combo(s string) {
	var pressed []string
	for _, k := range strings.Split(s, "+") {
		if k = strings.TrimSpace(k); !e.keys[k] {
			e.key(k, true)
			pressed = append(pressed, k)
		}
	}
	for i := len(pressed) - 1; i >= 0; i-- {
		e.key(pressed[i], false)
	}
}

func (e *Engine) Zoom(notches int) {
	held := e.keys["Ctrl"]
	e.key("Ctrl", true)
	e.out.Wheel(120*notches, 0)
	if !held {
		e.key("Ctrl", false)
	}
}

// Strip is the scroll strip at the edge of the phone screen.
func (e *Engine) Strip(dy float64) { e.scroll(0, dy, 16) }

// Reset releases every key and button: end of connection, program exit.
func (e *Engine) Reset() {
	for k, held := range e.keys {
		if held {
			e.key(k, false)
		}
	}
	for b := range e.btns {
		e.btn(b, false)
	}
	e.mode, e.n, e.tapUp, e.gliding = idle, 0, math.Inf(-1), false
}
