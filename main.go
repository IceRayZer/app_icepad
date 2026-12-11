package main

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/gorilla/websocket"
	"github.com/skip2/go-qrcode"
)

//go:embed index.html
var page []byte

// ---- SendInput ----

var (
	user32          = syscall.NewLazyDLL("user32.dll")
	sendInput       = user32.NewProc("SendInput")
	getCursorPos    = user32.NewProc("GetCursorPos")
	getMetric       = user32.NewProc("GetSystemMetrics")
	setDpiAware     = user32.NewProc("SetProcessDpiAwarenessContext")
	setWinEventHook = user32.NewProc("SetWinEventHook")
	getMessage      = user32.NewProc("GetMessageW")
	accFromEvent    = syscall.NewLazyDLL("oleacc.dll").NewProc("AccessibleObjectFromEvent")
	coInit          = syscall.NewLazyDLL("ole32.dll").NewProc("CoInitializeEx")
)

type mouseInput struct {
	typ         uint32
	_           uint32
	dx, dy      int32
	data, flags uint32
	time        uint32
	extra       uintptr
}

type keyInput struct {
	typ         uint32
	_           uint32
	vk, scan    uint16
	flags, time uint32
	extra       uintptr
	_           [8]byte
}

var vks = map[string]uint16{
	"Ctrl": 0xA2, "Alt": 0xA4, "Shift": 0xA0, "Win": 0x5B, "Tab": 0x09, "Esc": 0x1B, "Enter": 0x0D,
	"Space": 0x20, "Backspace": 0x08, "Delete": 0x2E, "Home": 0x24, "End": 0x23,
	"PageUp": 0x21, "PageDown": 0x22, "Left": 0x25, "Up": 0x26, "Right": 0x27, "Down": 0x28,
}

// Keys that need KEYEVENTF_EXTENDEDKEY, otherwise arrows act like the numeric keypad.
var extended = map[uint16]bool{0x5B: true, 0x2E: true, 0x24: true, 0x23: true, 0x21: true, 0x22: true, 0x25: true, 0x26: true, 0x27: true, 0x28: true}

func init() {
	for c := 'A'; c <= 'Z'; c++ {
		vks[string(c)] = uint16(c)
	}
	for c := '0'; c <= '9'; c++ {
		vks[string(c)] = uint16(c)
	}
	for i := 1; i <= 12; i++ {
		vks["F"+strconv.Itoa(i)] = uint16(0x6F + i)
	}
}

type winOut struct {
	c       *websocket.Conn
	x, y    int64     // where we last put the cursor
	moved   time.Time // when
	sel     rect      // switcher selection, as last reported by Windows
	selOK   bool
	blocked map[string]rect // switcher edges found: direction -> item it was tried from
}

func mouse(dx, dy int32, data, flags uint32) {
	in := mouseInput{dx: dx, dy: dy, data: data, flags: flags}
	sendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func metric(i uintptr) int64 { r, _, _ := getMetric.Call(i); return int64(int32(r)) }

// Move places the cursor in absolute coordinates. Relative moves get Windows' own acceleration
// ("Enhance pointer precision") on top of ours: measured 23, 32 or 61 px for the same 40 px.
func (o *winOut) Move(dx, dy int) {
	if time.Since(o.moved) > 100*time.Millisecond { // after a pause, start from the real cursor (the mouse may have moved)
		var p [2]int32
		getCursorPos.Call(uintptr(unsafe.Pointer(&p[0])))
		o.x, o.y = int64(p[0]), int64(p[1])
	}
	o.moved = time.Now()
	vx, vy, vw, vh := metric(76), metric(77), metric(78), metric(79) // virtual screen: all monitors
	o.x = min(max(o.x+int64(dx), vx), vx+vw-1)
	o.y = min(max(o.y+int64(dy), vy), vy+vh-1)
	// 0..65535 spans the virtual screen; rounding up lands exactly on the pixel.
	mouse(int32(((o.x-vx)*65536+vw-1)/vw), int32(((o.y-vy)*65536+vh-1)/vh), 0, 0x0001|0x8000|0x4000) // MOVE|ABSOLUTE|VIRTUALDESK
}

func (winOut) Button(b int, down bool) {
	flag := [3]uint32{0x0002, 0x0008, 0x0020}[b] // LEFTDOWN, RIGHTDOWN, MIDDLEDOWN; UP is the next bit
	if !down {
		flag <<= 1
	}
	mouse(0, 0, 0, flag)
}

func (winOut) Wheel(v, h int) {
	if v != 0 {
		mouse(0, 0, uint32(int32(v)), 0x0800)
	}
	if h != 0 {
		mouse(0, 0, uint32(int32(h)), 0x1000)
	}
}

func (o *winOut) Key(name string, down bool) {
	if name == "Alt" { // Alt held = window switcher open: follow its selection
		focusOn.Store(down)
		o.selOK, o.blocked = false, map[string]rect{}
		o.latest(0)
	}
	vk := vks[name]
	in := keyInput{typ: 1, vk: vk}
	if !down {
		in.flags |= 0x0002
	}
	if extended[vk] {
		in.flags |= 0x0001
	}
	sendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func (o *winOut) Haptic() {
	if o.c != nil {
		o.c.WriteMessage(websocket.BinaryMessage, []byte{1})
	}
}

// ---- window switcher edges ----
// Alt+Tab wraps around: Down on the last row lands on the first. Windows reports the selected
// thumbnail through the accessibility events screen readers use; we read its position after each
// arrow and undo any arrow that wrapped, so the selection stops at the edges instead.

type rect struct{ l, t int32 }

var (
	focusOn atomic.Bool
	focusCh = make(chan rect, 8)
	undo    = map[string]string{"Left": "Right", "Right": "Left", "Up": "Down", "Down": "Up"}
)

func watchFocus() {
	runtime.LockOSThread()
	coInit.Call(0, 2)
	cb := syscall.NewCallback(func(hook, event, hwnd, obj, child, thread, t uintptr) uintptr {
		if !focusOn.Load() || int32(obj) <= 0 { // thumbnails have positive ids; the window itself does not
			return 0
		}
		var acc *struct{ vt *[23]uintptr } // IAccessible
		var v [3]uint64                    // VARIANT
		if r, _, _ := accFromEvent.Call(hwnd, obj, child, uintptr(unsafe.Pointer(&acc)), uintptr(unsafe.Pointer(&v))); r != 0 || acc == nil {
			return 0
		}
		var l, tp, w, h int32
		syscall.SyscallN(acc.vt[22], uintptr(unsafe.Pointer(acc)), uintptr(unsafe.Pointer(&l)), uintptr(unsafe.Pointer(&tp)), // accLocation
			uintptr(unsafe.Pointer(&w)), uintptr(unsafe.Pointer(&h)), uintptr(unsafe.Pointer(&v)))
		syscall.SyscallN(acc.vt[2], uintptr(unsafe.Pointer(acc))) // Release
		select {
		case focusCh <- rect{l, tp}:
		default:
		}
		return 0
	})
	setWinEventHook.Call(0x8005, 0x8005, 0, cb, 0, 0, 0) // EVENT_OBJECT_FOCUS, out of context
	var msg [48]byte
	for {
		if r, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0); int32(r) <= 0 {
			return
		}
	}
}

// latest keeps the newest reported selection, waiting up to wait for one if none is queued.
func (o *winOut) latest(wait time.Duration) bool {
	got := false
	for {
		select {
		case o.sel = <-focusCh:
			o.selOK, got = true, true
			continue
		default:
		}
		if got || wait == 0 {
			return got
		}
		select {
		case o.sel = <-focusCh:
			o.selOK, got = true, true
		case <-time.After(wait):
			return false
		}
	}
}

// next waits for a selection different from from.
func (o *winOut) next(from rect) bool {
	for deadline := time.After(60 * time.Millisecond); ; {
		select {
		case r := <-focusCh:
			o.sel = r
			if r != from {
				return true
			}
		case <-deadline:
			return false
		}
	}
}

func (o *winOut) tapKey(k string) { o.Key(k, true); o.Key(k, false) }

func (o *winOut) Nav(dir string) bool {
	if !o.latest(0) && !o.selOK {
		o.latest(200 * time.Millisecond) // switcher just opened: wait for its first report
	}
	if b, ok := o.blocked[dir]; ok && o.selOK && b == o.sel {
		return false
	}
	from, known := o.sel, o.selOK
	o.tapKey(dir)
	if !known { // no reports from this Windows: trust the key
		o.latest(60 * time.Millisecond)
		return true
	}
	if !o.next(from) {
		o.sel, o.blocked[dir] = from, from
		return false
	}
	if went(dir, from, o.sel) {
		return true
	}
	wrapped := o.sel
	o.tapKey(undo[dir])
	if !o.next(wrapped) {
		o.sel = from
	}
	o.blocked[dir] = o.sel
	return false
}

// went reports whether going dir from a to b was a real step, not a wrap to the other side.
func went(dir string, a, b rect) bool {
	sameRow := b.t-a.t < 20 && a.t-b.t < 20
	switch dir {
	case "Down":
		return b.t > a.t+20
	case "Up":
		return b.t < a.t-20
	case "Right":
		return sameRow && b.l > a.l
	default:
		return sameRow && b.l < a.l
	}
}

// ---- config ----

func loadConfig() Config {
	cfg := defaultConfig()
	exe, _ := os.Executable()
	p := filepath.Join(filepath.Dir(exe), "touchpad.json")
	b, err := os.ReadFile(p)
	if err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			log.Printf("touchpad.json illisible (%v) : réglages par défaut utilisés.", err)
			return withToken(cfg)
		}
	}
	cfg = withToken(cfg)
	b, _ = json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		log.Printf("Impossible d'écrire %s : %v", p, err)
	}
	for g, a := range cfg.Swipe {
		if a == "" || a == "switcher" {
			continue
		}
		for _, k := range strings.Split(a, "+") {
			if _, ok := vks[strings.TrimSpace(k)]; !ok {
				log.Printf("touchpad.json : touche inconnue %q dans le geste %s", k, g)
			}
		}
	}
	return cfg
}

func withToken(cfg Config) Config {
	if cfg.Token == "" {
		b := make([]byte, 12)
		rand.Read(b)
		cfg.Token = hex.EncodeToString(b)
	}
	return cfg
}

type addr struct{ Name, IP string }

var virtualNames = []string{"vpn", "tap-", "tun", "virtual", "vmware", "vethernet", "hyper-v", "wsl", "tailscale", "zerotier", "docker", "npcap"}

// rankAddrs orders the PC's addresses by how likely the phone can reach them: real adapters first
// (the default-route one before the others), VPN and virtual adapters last. None is hidden, so the
// user can pick another one on the QR page when the first does not work.
func rankAddrs(all []addr, def string) []addr {
	var real, virt []addr
	for _, a := range all {
		v := false
		for _, n := range virtualNames {
			v = v || strings.Contains(strings.ToLower(a.Name), n)
		}
		if v {
			virt = append(virt, a)
		} else {
			real = append(real, a)
		}
	}
	sort.SliceStable(real, func(i, j int) bool { return real[i].IP == def && real[j].IP != def })
	return append(real, virt...)
}

func localAddrs() []addr {
	def := ""
	if c, err := net.Dial("udp", "8.8.8.8:80"); err == nil { // UDP dial sends nothing
		def = c.LocalAddr().(*net.UDPAddr).IP.String()
		c.Close()
	}
	var all []addr
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, _ := ifc.Addrs()
		for _, a := range as {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
				all = append(all, addr{ifc.Name, n.IP.String()})
			}
		}
	}
	if len(all) == 0 {
		return []addr{{"local", "127.0.0.1"}}
	}
	return rankAddrs(all, def)
}

func remoteIP(r *http.Request) net.IP {
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return net.ParseIP(h)
}

// fail is for a program with no console window: a message box is the only place the user can see it.
func fail(msg string) {
	t, _ := syscall.UTF16PtrFromString("Pavé tactile")
	m, _ := syscall.UTF16PtrFromString(msg)
	user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
	os.Exit(1)
}

const runKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

func reg(args ...string) error {
	c := exec.Command("reg", args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // no console flash
	return c.Run()
}

func openQR(port int) {
	exec.Command("rundll32", "url.dll,FileProtocolHandler", fmt.Sprintf("http://localhost:%d/qr", port)).Start()
}

// ---- server ----

var actions = map[string]string{
	"taskview": "Win+Tab", "desktop": "Win+D", "windows": "Ctrl+Alt+Tab",
	"vdleft": "Ctrl+Win+Left", "vdright": "Ctrl+Win+Right", "esc": "Esc", "enter": "Enter",
}

func main() {
	setDpiAware.Call(^uintptr(3)) // per-monitor v2: real pixels, so the cursor moves by exact amounts on scaled screens
	go watchFocus()
	cfg := loadConfig()
	urlFor := func(ip string) string { return fmt.Sprintf("http://%s:%d/#t=%s", ip, cfg.Port, cfg.Token) }

	var mu sync.Mutex // one phone at a time drives the engine
	out := &winOut{}
	eng := NewEngine(cfg, out)
	var cur *websocket.Conn
	gliding := false
	glide := func() { // a flicked scroll coasts on after the fingers are up, when the phone sends nothing
		tick := time.NewTicker(8 * time.Millisecond)
		defer tick.Stop()
		last := time.Now()
		for now := range tick.C {
			mu.Lock()
			alive := eng.Glide(float64(now.Sub(last).Microseconds()) / 1000)
			gliding = alive
			mu.Unlock()
			if !alive {
				return
			}
			last = now
		}
	}
	up := websocket.Upgrader{ReadBufferSize: 256, WriteBufferSize: 256} // default origin check: same host only

	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(page)
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("t")), []byte(cfg.Token)) != 1 {
			http.Error(w, "jeton invalide", http.StatusForbidden)
			return
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		mu.Lock()
		if cur != nil { // newest device wins; 4000 tells the old one not to reconnect by itself
			cur.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4000, ""), time.Now().Add(100*time.Millisecond))
			cur.Close()
		}
		eng.Reset()
		cur, out.c = c, c
		mu.Unlock()
		log.Printf("Téléphone connecté (%s)", r.RemoteAddr)
		defer func() {
			mu.Lock()
			if cur == c {
				eng.Reset() // never leave Alt, Ctrl or a button held
				cur, out.c = nil, nil
			}
			mu.Unlock()
			c.Close()
			log.Printf("Téléphone déconnecté")
		}()
		for {
			c.SetReadDeadline(time.Now().Add(3 * time.Second)) // the phone pings every second
			typ, b, err := c.ReadMessage()
			if err != nil {
				return
			}
			mu.Lock()
			if cur != c {
				mu.Unlock()
				return
			}
			handle(eng, c, typ, b)
			if eng.Gliding() && !gliding {
				gliding = true
				go glide()
			}
			mu.Unlock()
		}
	})
	// Control page: this PC only, and POSTs only from our own page (a website open in the browser can't trigger them).
	local := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if o := r.Header.Get("Origin"); !remoteIP(r).IsLoopback() || r.Method == "POST" && o != "http://"+r.Host {
				http.NotFound(w, r)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("/qr", local(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(qrPage))
	}))
	mux.HandleFunc("/qr.json", local(func(w http.ResponseWriter, r *http.Request) { // read again each time: the PC may have changed network
		type item struct{ Name, URL string }
		var out []item
		for _, a := range localAddrs() {
			out = append(out, item{a.Name, urlFor(a.IP)})
		}
		json.NewEncoder(w).Encode(out)
	}))
	mux.HandleFunc("/qr.png", local(func(w http.ResponseWriter, r *http.Request) {
		as := localAddrs()
		i, _ := strconv.Atoi(r.URL.Query().Get("i"))
		if i < 0 || i >= len(as) {
			i = 0
		}
		png, _ := qrcode.Encode(urlFor(as[i].IP), qrcode.Medium, 512)
		w.Header().Set("Content-Type", "image/png")
		w.Write(png)
	}))
	mux.HandleFunc("/autostart", local(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			if exe, _ := os.Executable(); r.URL.Query().Get("on") == "1" {
				reg("add", runKey, "/v", "TouchPad", "/t", "REG_SZ", "/d", `"`+exe+`" -silent`, "/f")
			} else {
				reg("delete", runKey, "/v", "TouchPad", "/f")
			}
		}
		fmt.Fprint(w, reg("query", runKey, "/v", "TouchPad") == nil)
	}))
	mux.HandleFunc("/quit", local(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("ok"))
		go func() {
			time.Sleep(100 * time.Millisecond)
			mu.Lock()
			eng.Reset() // release anything held before stopping
			os.Exit(0)
		}()
	}))

	// Local network only. Go sets TCP_NODELAY on every connection by default.
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ip := remoteIP(r); ip == nil || !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
			http.Error(w, "réseau local uniquement", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})}
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(cfg.Port))
	if err != nil { // already running: launching again just brings the QR page back
		openQR(cfg.Port)
		os.Exit(0)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM) // SIGTERM = console window closed
	go func() {
		<-sig
		mu.Lock()
		eng.Reset()
		os.Exit(0)
	}()

	if !(len(os.Args) > 1 && os.Args[1] == "-silent") { // -silent: started with Windows, nothing to show
		openQR(cfg.Port)
	}

	if err := srv.Serve(ln); err != nil {
		fail(err.Error())
	}
}

func handle(eng *Engine, c *websocket.Conn, typ int, b []byte) {
	if typ == websocket.TextMessage {
		s := string(b)
		switch {
		case strings.HasPrefix(s, "sens "), strings.HasPrefix(s, "scroll "), strings.HasPrefix(s, "accel "):
			name, val, _ := strings.Cut(s, " ")
			if v, err := strconv.ParseFloat(val, 64); err == nil && v >= 0 && v <= 10 {
				switch name {
				case "sens":
					eng.Sens = max(v, 0.2)
				case "scroll":
					eng.ScrollSens = max(v, 0.2)
				default:
					eng.Accel = v
				}
			}
		case s == "zoomin":
			eng.Zoom(1)
		case s == "zoomout":
			eng.Zoom(-1)
		case actions[s] != "":
			eng.Combo(actions[s])
		}
		return
	}
	le := binary.LittleEndian
	i16 := func(o int) float64 { return float64(int16(le.Uint16(b[o:]))) / 8 }
	switch {
	case len(b) >= 12 && b[0] == 0:
		eng.Frame(Frame{N: int(b[1]), T: float64(le.Uint32(b[2:])), DX: i16(6), DY: i16(8), DP: i16(10)})
	case len(b) >= 3 && b[0] == 1:
		eng.Button(int(b[1]), b[2] == 1)
	case len(b) >= 3 && b[0] == 3:
		eng.Strip(i16(1))
	case len(b) >= 1 && b[0] == 9:
		c.WriteMessage(websocket.BinaryMessage, b) // latency probe: echo
	}
}

const qrPage = `<!doctype html><html lang="fr"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Pavé tactile</title>
<style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#111316;color:#eef0f2;font:18px/1.5 system-ui,sans-serif;text-align:center}
img{width:min(70vmin,420px);image-rendering:pixelated;background:#fff;padding:16px;border-radius:12px}
code{display:block;margin-top:12px;color:#9fe3c4;word-break:break-all;font-size:15px}p{max-width:34em;margin:16px auto;color:#b8bcc2}</style>
<main><h1 style="font-weight:600;font-size:26px">Scannez avec votre téléphone</h1>
<img id="qr" src="/qr.png" alt="QR code de connexion au pavé tactile"><code id="url"></code>
<div id="nets" style="display:flex;flex-wrap:wrap;gap:8px;justify-content:center;margin-top:12px"></div>
<p>Le téléphone doit être sur le même Wi-Fi que ce PC. Astuce : « Ajouter à l'écran d'accueil » pour vous reconnecter sans scanner.</p>
<details style="max-width:34em;margin:16px auto;color:#b8bcc2"><summary style="min-height:48px;cursor:pointer;color:#eef0f2">Le téléphone affiche « adresse inaccessible » ?</summary>
<p>Le téléphone n'atteint pas ce PC par cette adresse. Essayez dans l'ordre :</p>
<p>1. Si plusieurs réseaux sont proposés au-dessus, touchez-en un autre et scannez de nouveau.</p>
<p>2. Vérifiez que le téléphone est sur le même Wi-Fi que ce PC, sans VPN ni données mobiles.</p>
<p>3. Les Wi-Fi d'école, d'entreprise ou d'invité isolent souvent les appareils les uns des autres. Activez alors le partage de connexion du téléphone et connectez-y le PC, ou activez le « Point d'accès sans fil mobile » de Windows (Paramètres &gt; Réseau et Internet) et connectez-y le téléphone. Puis rechargez cette page.</p></details>
<p>Si Windows demande l'autorisation du pare-feu : cochez « Réseaux privés », puis Autoriser.</p>
<p><label style="display:inline-flex;gap:10px;align-items:center;min-height:48px"><input id="auto" type="checkbox" style="width:24px;height:24px"> Démarrer avec Windows</label></p>
<p><button id="quit" style="font:inherit;min-height:48px;padding:0 24px;border-radius:24px;border:0;background:#2c3540;color:inherit;cursor:pointer">Quitter le pavé tactile</button></p>
<p id="msg" role="status"></p></main>
<script>
const nets = document.getElementById('nets');
fetch('/qr.json').then(r => r.json()).then(list => {
  const pick = i => {
    document.getElementById('qr').src = '/qr.png?i=' + i;
    document.getElementById('url').textContent = list[i].URL;
    [...nets.children].forEach((b, k) => b.setAttribute('aria-pressed', k === i));
  };
  if (list.length > 1) list.forEach((n, i) => {
    const b = document.createElement('button');
    b.textContent = n.Name;
    b.style.cssText = 'font:inherit;min-height:48px;padding:0 18px;border-radius:24px;border:0;background:#2c3540;color:inherit;cursor:pointer';
    b.onclick = () => pick(i);
    nets.appendChild(b);
  });
  pick(0);
});
const auto = document.getElementById('auto'), msg = document.getElementById('msg');
const call = (path, method) => fetch(path, { method }).then(r => r.text());
call('/autostart', 'GET').then(t => { auto.checked = t === 'true'; });
auto.onchange = () => call('/autostart?on=' + (auto.checked ? 1 : 0), 'POST').then(t => { auto.checked = t === 'true'; });
document.getElementById('quit').onclick = () => call('/quit', 'POST').then(() => { msg.textContent = 'Pavé tactile arrêté. Double-cliquez sur TouchPad.exe pour le relancer.'; });
</script></html>`
