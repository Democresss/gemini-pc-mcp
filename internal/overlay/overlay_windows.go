//go:build windows

package overlay

import (
	"math"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW           = user32.NewProc("RegisterClassExW")
	procCreateWindowExW            = user32.NewProc("CreateWindowExW")
	procDestroyWindow              = user32.NewProc("DestroyWindow")
	procDefWindowProcW             = user32.NewProc("DefWindowProcW")
	procShowWindow                 = user32.NewProc("ShowWindow")
	procGetMessageW                = user32.NewProc("GetMessageW")
	procTranslateMessage           = user32.NewProc("TranslateMessage")
	procDispatchMessageW           = user32.NewProc("DispatchMessageW")
	procPostMessageW               = user32.NewProc("PostMessageW")
	procPostQuitMessage            = user32.NewProc("PostQuitMessage")
	procGetSystemMetrics           = user32.NewProc("GetSystemMetrics")
	procGetDC                      = user32.NewProc("GetDC")
	procReleaseDC                  = user32.NewProc("ReleaseDC")
	procUpdateLayeredWindow        = user32.NewProc("UpdateLayeredWindow")
	procSetLayeredWindowAttributes = user32.NewProc("SetLayeredWindowAttributes")
	procSetWindowDisplayAffinity   = user32.NewProc("SetWindowDisplayAffinity")
	procSetWindowRgn               = user32.NewProc("SetWindowRgn")
	procInvalidateRect             = user32.NewProc("InvalidateRect")
	procBeginPaint                 = user32.NewProc("BeginPaint")
	procEndPaint                   = user32.NewProc("EndPaint")
	procFillRect                   = user32.NewProc("FillRect")
	procDrawTextW                  = user32.NewProc("DrawTextW")
	procSetTimer                   = user32.NewProc("SetTimer")
	procKillTimer                  = user32.NewProc("KillTimer")
	procSetWindowPos               = user32.NewProc("SetWindowPos")
	procGetCursorPos               = user32.NewProc("GetCursorPos")

	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procDeleteDC           = gdi32.NewProc("DeleteDC")
	procCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procDeleteObject       = gdi32.NewProc("DeleteObject")
	procCreateSolidBrush   = gdi32.NewProc("CreateSolidBrush")
	procCreatePen          = gdi32.NewProc("CreatePen")
	procRoundRect          = gdi32.NewProc("RoundRect")
	procEllipse            = gdi32.NewProc("Ellipse")
	procPolygon            = gdi32.NewProc("Polygon")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procBitBlt             = gdi32.NewProc("BitBlt")
	procCreateRoundRectRgn = gdi32.NewProc("CreateRoundRectRgn")
	procCreateFontW        = gdi32.NewProc("CreateFontW")
	procSetBkMode          = gdi32.NewProc("SetBkMode")
	procSetTextColor       = gdi32.NewProc("SetTextColor")

	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	procRtlMoveMemory    = kernel32.NewProc("RtlMoveMemory")
)

const (
	wsPopup = 0x80000000
	wmEraseBkgnd = 0x0014
	srccopy      = 0x00CC0020

	wsExTopmost     = 0x00000008
	wsExTransparent = 0x00000020
	wsExToolWindow  = 0x00000080
	wsExLayered     = 0x00080000
	wsExNoActivate  = 0x08000000

	swHide       = 0
	swShowNoAct  = 4
	ulwAlpha     = 0x00000002
	acSrcOver    = 0x00
	acSrcAlpha   = 0x01
	lwaAlpha     = 0x00000002
	wdaExclCap   = 0x00000011 // WDA_EXCLUDEFROMCAPTURE (Windows 10 2004+)
	smCXScreen   = 0
	smCYScreen   = 1
	biRGB        = 0
	dibRGBColors = 0

	wmDestroy = 0x0002
	wmPaint   = 0x000F
	wmTimer   = 0x0113
	wmAppShow = 0x8001
	wmAppHide = 0x8002
	wmAppQuit = 0x8003

	timerIdleID  = 1
	timerPulseID  = 2
	timerCursorID = 3

	pillWidth  = 296
	pillHeight = 46

	transparentMode = 1
	dtCenter        = 0x00000001
	dtVCenter       = 0x00000004
	dtSingleLine    = 0x00000020
	dtEndEllipsis   = 0x00008000
	fwSemiBold      = 600
	psSolid         = 0

	hwndTopmost    = ^uintptr(0) // (HWND)-1
	swpNoActivate  = 0x0010
	swpNoMove      = 0x0002
	swpNoSize      = 0x0001
	swpShowWindow  = 0x0040
)

type wndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type winPoint struct{ X, Y int32 }
type winSize struct{ CX, CY int32 }
type winRect struct{ Left, Top, Right, Bottom int32 }

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}

type paintStruct struct {
	HDC       uintptr
	Erase     int32
	Paint     winRect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type blendFunction struct {
	BlendOp             byte
	BlendFlags          byte
	SourceConstantAlpha byte
	AlphaFormat         byte
}

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [1]uint32
}

var (
	activeOverlayMu sync.RWMutex
	activeOverlay   *winOverlay
)

type winOverlay struct {
	opts      Options
	baseR     uint8
	baseG     uint8
	baseB     uint8
	accentR   uint8
	accentG   uint8
	accentB   uint8
	thickness int
	idleMs    uint32

	borderHwnd uintptr
	pillHwnd   uintptr
	screenW    int
	screenH    int

	mu      sync.RWMutex
	label   string
	visible bool
	phase   float64
	pixBuf   []byte
	pillBuf  []byte
	topGlow  []float64
	botGlow  []float64
	leftGlow []float64
	rightGlow []float64

	readyCh chan struct{}
	doneCh  chan struct{}
	once    sync.Once
}

// New starts the native Windows click-through glowing border and floating status pill overlay.
func New(opts Options) Overlay {
	if !opts.Enabled {
		return noopOverlay{}
	}
	thickness := opts.BorderThickness
	if thickness < 4 {
		thickness = 4
	}
	if thickness > 32 {
		thickness = 32
	}
	idle := opts.IdleHideAfter
	if idle <= 0 {
		idle = 7 * time.Second
	}

	r, g, b := parseHexColor(opts.BorderColorHex)
	ov := &winOverlay{
		opts:      opts,
		baseR:     r,
		baseG:     g,
		baseB:     b,
		accentR:   96,  // Soft sky blue (#60A5FA) for clean inset vignette gradient
		accentG:   165,
		accentB:   250,
		thickness: thickness,
		idleMs:    uint32(idle.Milliseconds()),
		label:     "Gemini is controlling your PC",
		readyCh:   make(chan struct{}),
		doneCh:    make(chan struct{}),
	}

	activeOverlayMu.Lock()
	activeOverlay = ov
	activeOverlayMu.Unlock()

	go ov.runLoop()
	<-ov.readyCh
	if ov.borderHwnd == 0 {
		return noopOverlay{}
	}
	return ov
}

func (o *winOverlay) Pulse(label string) {
	if o.borderHwnd == 0 {
		return
	}
	if strings.TrimSpace(label) == "" {
		label = "Gemini is controlling your PC"
	}
	o.mu.Lock()
	o.label = label
	o.mu.Unlock()
	procPostMessageW.Call(o.borderHwnd, wmAppShow, 0, 0)
}

func (o *winOverlay) Extend(label string) {
	if o.borderHwnd == 0 {
		return
	}
	o.mu.Lock()
	if !o.visible {
		o.mu.Unlock()
		return
	}
	if strings.TrimSpace(label) != "" {
		o.label = label
	}
	o.mu.Unlock()
	procPostMessageW.Call(o.borderHwnd, wmAppShow, 0, 0)
}

func (o *winOverlay) Hide() {
	if o.borderHwnd == 0 {
		return
	}
	procPostMessageW.Call(o.borderHwnd, wmAppHide, 0, 0)
}

func (o *winOverlay) Close() error {
	o.once.Do(func() {
		if o.borderHwnd != 0 {
			procPostMessageW.Call(o.borderHwnd, wmAppQuit, 0, 0)
		}
		<-o.doneCh
	})
	return nil
}

func (o *winOverlay) runLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(o.doneCh)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	sw, _, _ := procGetSystemMetrics.Call(smCXScreen)
	sh, _, _ := procGetSystemMetrics.Call(smCYScreen)
	o.screenW, o.screenH = int(sw), int(sh)
	if o.screenW <= 0 || o.screenH <= 0 {
		close(o.readyCh)
		return
	}

	borderClass, _ := windows.UTF16PtrFromString("GeminiPCMCPBorderOverlay")
	pillClass, _ := windows.UTF16PtrFromString("GeminiPCMCPStatusPill")

	borderProc := syscall.NewCallback(borderWndProc)
	pillProc := syscall.NewCallback(pillWndProc)

	wcBorder := wndClassExW{
		Size:      uint32(unsafe.Sizeof(wndClassExW{})),
		WndProc:   borderProc,
		Instance:  hInst,
		ClassName: borderClass,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wcBorder)))

	wcPill := wndClassExW{
		Size:      uint32(unsafe.Sizeof(wndClassExW{})),
		WndProc:   pillProc,
		Instance:  hInst,
		ClassName: pillClass,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wcPill)))

	exStyle := uintptr(wsExLayered | wsExTransparent | wsExTopmost | wsExToolWindow | wsExNoActivate)
	titleBorder, _ := windows.UTF16PtrFromString("Gemini PC Control Border")
	o.borderHwnd, _, _ = procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(borderClass)),
		uintptr(unsafe.Pointer(titleBorder)),
		wsPopup,
		0, 0, uintptr(o.screenW), uintptr(o.screenH),
		0, 0, hInst, 0,
	)

	pillW, pillH := pillWidth, pillHeight
	initPt := o.cursorPillPos(pillW, pillH)
	pillX, pillY := int(initPt.X), int(initPt.Y)
	titlePill, _ := windows.UTF16PtrFromString("Gemini PC Control Status")
	o.pillHwnd, _, _ = procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(pillClass)),
		uintptr(unsafe.Pointer(titlePill)),
		wsPopup,
		uintptr(pillX), uintptr(pillY), uintptr(pillW), uintptr(pillH),
		0, 0, hInst, 0,
	)

	if o.borderHwnd == 0 {
		close(o.readyCh)
		return
	}

	if o.opts.HideInCapture {
		procSetWindowDisplayAffinity.Call(o.borderHwnd, wdaExclCap)
		if o.pillHwnd != 0 {
			procSetWindowDisplayAffinity.Call(o.pillHwnd, wdaExclCap)
		}
	}
	// Pill uses per-pixel alpha via UpdateLayeredWindow (true anti-aliased SDF glass + outer glow).
	if o.pillHwnd != 0 {
		o.renderPill()
	}

	// Pre-render the initial soft inset vignette.
	o.renderBorder(215)
	close(o.readyCh)

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func borderWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	activeOverlayMu.RLock()
	ov := activeOverlay
	activeOverlayMu.RUnlock()

	switch msg {
	case wmAppShow:
		if ov != nil {
			ov.mu.Lock()
			wasVisible := ov.visible
			ov.visible = true
			ov.mu.Unlock()
			if !wasVisible {
				ov.renderBorder(215)
				procShowWindow.Call(ov.borderHwnd, swShowNoAct)
				procSetWindowPos.Call(ov.borderHwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpShowWindow)
				if ov.pillHwnd != 0 {
					ov.movePillToCursor()
					procShowWindow.Call(ov.pillHwnd, swShowNoAct)
					procSetWindowPos.Call(ov.pillHwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpShowWindow)
				}
				procSetTimer.Call(hwnd, timerPulseID, 75, 0)
				procSetTimer.Call(hwnd, timerCursorID, 20, 0)
			}
			if ov.pillHwnd != 0 {
				ov.renderPill()
			}
			// Reset idle auto-hide timer on every tool call.
			procSetTimer.Call(hwnd, timerIdleID, uintptr(ov.idleMs), 0)
		}
		return 0

	case wmAppHide:
		if ov != nil {
			ov.hideNow()
		}
		return 0

	case wmTimer:
		if ov != nil {
			switch wParam {
			case timerIdleID:
				ov.hideNow()
			case timerCursorID:
				ov.movePillToCursor()
			case timerPulseID:
				ov.mu.Lock()
				vis := ov.visible
				ov.phase += 0.14
				ph := ov.phase
				ov.mu.Unlock()
				if vis {
					// Smooth breathing inset vignette opacity between 155 and 235.
					alpha := byte(195 + 40*math.Sin(ph))
					ov.renderBorder(alpha)
					if ov.pillHwnd != 0 {
						ov.renderPill()
					}
				}
			}
		}
		return 0

	case wmAppQuit:
		if ov != nil {
			procKillTimer.Call(hwnd, timerIdleID)
			procKillTimer.Call(hwnd, timerPulseID)
			procKillTimer.Call(hwnd, timerCursorID)
			if ov.pillHwnd != 0 {
				procDestroyWindow.Call(ov.pillHwnd)
			}
			procDestroyWindow.Call(hwnd)
		}
		procPostQuitMessage.Call(0)
		return 0

	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}

	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func pillWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	if msg == wmEraseBkgnd {
		return 1
	}
	if msg == wmPaint {
		activeOverlayMu.RLock()
		ov := activeOverlay
		activeOverlayMu.RUnlock()

		var ps paintStruct
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if hdc != 0 && ov != nil {
			ov.paintPill(hdc)
		}
		procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func (o *winOverlay) hideNow() {
	o.mu.Lock()
	o.visible = false
	o.mu.Unlock()
	procKillTimer.Call(o.borderHwnd, timerIdleID)
	procKillTimer.Call(o.borderHwnd, timerPulseID)
	procKillTimer.Call(o.borderHwnd, timerCursorID)
	procShowWindow.Call(o.borderHwnd, swHide)
	if o.pillHwnd != 0 {
		procShowWindow.Call(o.pillHwnd, swHide)
	}
}

// renderBorder builds a 32-bit premultiplied BGRA DIB with flowing, organic Google Gemini
// aurora waves (non-linear peaks/valleys + orbiting neon blue/cyan/white light trails)
// around all 4 screen edges and commits it with UpdateLayeredWindow.
func (o *winOverlay) renderBorder(constAlpha byte) {
	w, h := o.screenW, o.screenH
	if w <= 0 || h <= 0 {
		return
	}
	const maxGlow = 42

	o.mu.RLock()
	ph := o.phase
	o.mu.RUnlock()

	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return
	}
	defer procDeleteDC.Call(memDC)

	var bi bitmapInfo
	bi.Header.Size = uint32(unsafe.Sizeof(bi.Header))
	bi.Header.Width = int32(w)
	bi.Header.Height = -int32(h) // top-down
	bi.Header.Planes = 1
	bi.Header.BitCount = 32
	bi.Header.Compression = biRGB

	var bitsPtr uintptr
	hBmp, _, _ := procCreateDIBSection.Call(
		memDC,
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColors,
		uintptr(unsafe.Pointer(&bitsPtr)),
		0, 0,
	)
	if hBmp == 0 || bitsPtr == 0 {
		return
	}
	defer procDeleteObject.Call(hBmp)

	oldObj, _, _ := procSelectObject.Call(memDC, hBmp)
	defer procSelectObject.Call(memDC, oldObj)

	if len(o.pixBuf) != w*h*4 {
		o.pixBuf = make([]byte, w*h*4)
	}
	pix := o.pixBuf

	// Precompute organic traveling wave depths along X (top/bottom) and Y (left/right)
	// so the inner contour forms living peaks & valleys instead of a straight rectangle.
	if len(o.topGlow) != w {
		o.topGlow = make([]float64, w)
		o.botGlow = make([]float64, w)
	}
	if len(o.leftGlow) != h {
		o.leftGlow = make([]float64, h)
		o.rightGlow = make([]float64, h)
	}
	topGlow, botGlow := o.topGlow, o.botGlow
	for x := 0; x < w; x++ {
		xf := float64(x)
		wt := 0.5 + 0.30*math.Sin(xf*0.0058-ph*1.35) + 0.20*math.Sin(xf*0.0135+ph*0.85)
		wb := 0.5 + 0.30*math.Sin(xf*0.0062+ph*1.25) + 0.20*math.Sin(xf*0.0128-ph*0.95)
		topGlow[x] = 10.0 + 30.0*wt
		botGlow[x] = 10.0 + 30.0*wb
	}
	leftGlow, rightGlow := o.leftGlow, o.rightGlow
	for y := 0; y < h; y++ {
		yf := float64(y)
		wl := 0.5 + 0.30*math.Sin(yf*0.0078+ph*1.20) + 0.20*math.Sin(yf*0.0165-ph*0.90)
		wr := 0.5 + 0.30*math.Sin(yf*0.0082-ph*1.30) + 0.20*math.Sin(yf*0.0155+ph*0.80)
		leftGlow[y] = 10.0 + 30.0*wl
		rightGlow[y] = 10.0 + 30.0*wr
	}

	halfW := float64(w) * 0.5
	halfH := float64(h) * 0.5

	paintPixel := func(x, y int) {
		idx := (y*w + x) * 4

		// Distance to each edge scaled by its local organic wave depth.
		var fy, fx float64
		if y < maxGlow {
			g := topGlow[x]
			if float64(y) < g {
				t := 1.0 - float64(y)/g
				fy = t * t * (0.45 + 0.55*t)
			}
		} else if y >= h-maxGlow {
			dy := float64(h - 1 - y)
			g := botGlow[x]
			if dy < g {
				t := 1.0 - dy/g
				fy = t * t * (0.45 + 0.55*t)
			}
		}
		if x < maxGlow {
			g := leftGlow[y]
			if float64(x) < g {
				t := 1.0 - float64(x)/g
				fx = t * t * (0.45 + 0.55*t)
			}
		} else if x >= w-maxGlow {
			dx := float64(w - 1 - x)
			g := rightGlow[y]
			if dx < g {
				t := 1.0 - dx/g
				fx = t * t * (0.45 + 0.55*t)
			}
		}

		falloff := math.Min(1.0, fx+fy-fx*fy*0.35)
		if falloff <= 0.005 {
			pix[idx+0] = 0
			pix[idx+1] = 0
			pix[idx+2] = 0
			pix[idx+3] = 0
			return
		}

		// Seamless perimeter angle for orbiting Gemini neon trails & blue-cyan-indigo gradient.
		ang := math.Atan2(float64(y)-halfH, float64(x)-halfW)

		// Two fast neon comet trails orbiting in opposite directions.
		c1 := 0.5 + 0.5*math.Cos(ang-ph*0.95)
		c1 = c1 * c1 * c1 * c1 * c1 * c1 // c1^6
		c2 := 0.5 + 0.5*math.Cos(ang+2.7+ph*0.70)
		c2 = c2 * c2 * c2 * c2 * c2 * c2 * c2 * c2 // c2^8
		neon := c1*0.90 + c2*0.75

		// Gemini palette: Deep Google Blue (#1A73E8) <-> Electric Cyan (#38BDF8) <-> Soft Indigo (#6366F1)
		m1 := 0.5 + 0.5*math.Sin(ang*2.0-ph*0.80)
		m2 := 0.5 + 0.5*math.Cos(ang*3.0+ph*0.55)
		r := 26.0*(1-m1) + 56.0*m1 + 45.0*m2*(1-m1)
		g := 115.0*(1-m1) + 195.0*m1 + 20.0*m2
		b := 238.0 + 17.0*m1

		// Crisp white-cyan neon core along the traveling light trails & bright outer crest.
		whiteMix := neon*0.58 + falloff*falloff*falloff*0.42
		if whiteMix > 0.85 {
			whiteMix = 0.85
		}
		r = r*(1-whiteMix) + 242.0*whiteMix
		g = g*(1-whiteMix) + 249.0*whiteMix
		b = b*(1-whiteMix) + 255.0*whiteMix

		alpha := falloff * (0.58 + 0.42*neon)
		if alpha > 0.96 {
			alpha = 0.96
		}

		aByte := uint8(alpha * 255.0)
		pix[idx+0] = uint8(b * alpha)
		pix[idx+1] = uint8(g * alpha)
		pix[idx+2] = uint8(r * alpha)
		pix[idx+3] = aByte
	}

	// Only iterate over the 4 outer wave bands (skips ~90% transparent interior).
	for y := 0; y < maxGlow && y < h; y++ {
		for x := 0; x < w; x++ {
			paintPixel(x, y)
		}
	}
	for y := max(maxGlow, h-maxGlow); y < h; y++ {
		for x := 0; x < w; x++ {
			paintPixel(x, y)
		}
	}
	for y := maxGlow; y < h-maxGlow; y++ {
		for x := 0; x < maxGlow && x < w; x++ {
			paintPixel(x, y)
		}
		for x := max(maxGlow, w-maxGlow); x < w; x++ {
			paintPixel(x, y)
		}
	}

	procRtlMoveMemory.Call(bitsPtr, uintptr(unsafe.Pointer(&pix[0])), uintptr(len(pix)))

	ptDst := winPoint{X: 0, Y: 0}
	sz := winSize{CX: int32(w), CY: int32(h)}
	ptSrc := winPoint{X: 0, Y: 0}
	blend := blendFunction{
		BlendOp:             acSrcOver,
		SourceConstantAlpha: constAlpha,
		AlphaFormat:         acSrcAlpha,
	}
	procUpdateLayeredWindow.Call(
		o.borderHwnd,
		screenDC,
		uintptr(unsafe.Pointer(&ptDst)),
		uintptr(unsafe.Pointer(&sz)),
		memDC,
		uintptr(unsafe.Pointer(&ptSrc)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
}
func (o *winOverlay) updateBorderAlpha(alpha byte) {
	blend := blendFunction{
		BlendOp:             acSrcOver,
		SourceConstantAlpha: alpha,
		AlphaFormat:         acSrcAlpha,
	}
	procUpdateLayeredWindow.Call(
		o.borderHwnd,
		0, 0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
}

func (o *winOverlay) paintPill(hdc uintptr) {
	// Rendered via UpdateLayeredWindow in renderPill().
}

// sdRoundedBox returns the signed distance from point (px, py) to a centered rounded box
// with half-extents (bx, by) and corner radius r. Negative = inside, positive = outside.
func sdRoundedBox(px, py, bx, by, r float64) float64 {
	qx := math.Abs(px) - bx + r
	qy := math.Abs(py) - by + r
	mx := math.Max(qx, 0)
	my := math.Max(qy, 0)
	return math.Sqrt(mx*mx+my*my) + math.Min(math.Max(qx, qy), 0) - r
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// renderPill renders a true anti-aliased Google Gemini floating glass pill with:
// - Soft outer blue aura shadow (per-pixel alpha, zero jagged edges)
// - Orbiting Gemini blue-cyan-indigo neon border
// - Exact official 4-point Gemini astroid sparkle logo (subpixel anti-aliased)
// - Gliding bottom shimmer bar + crisp Segoe UI typography
func (o *winOverlay) renderPill() {
	if o.pillHwnd == 0 {
		return
	}
	const w, h = pillWidth, pillHeight
	const pad = 6.0
	const halfW, halfH = float64(w) * 0.5, float64(h) * 0.5
	const boxHalfW, boxHalfH = (float64(w)-pad*2)*0.5, (float64(h)-pad*2)*0.5
	const radius = 17.0

	o.mu.RLock()
	txt := o.label
	ph := o.phase
	o.mu.RUnlock()

	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return
	}
	defer procDeleteDC.Call(memDC)

	var bi bitmapInfo
	bi.Header.Size = uint32(unsafe.Sizeof(bi.Header))
	bi.Header.Width = int32(w)
	bi.Header.Height = -int32(h) // top-down
	bi.Header.Planes = 1
	bi.Header.BitCount = 32
	bi.Header.Compression = biRGB

	var bitsPtr unsafe.Pointer
	hBmp, _, _ := procCreateDIBSection.Call(
		memDC,
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColors,
		uintptr(unsafe.Pointer(&bitsPtr)),
		0, 0,
	)
	if hBmp == 0 || bitsPtr == nil {
		return
	}
	defer procDeleteObject.Call(hBmp)

	oldObj, _, _ := procSelectObject.Call(memDC, hBmp)
	defer procSelectObject.Call(memDC, oldObj)

	if len(o.pillBuf) != w*h*4 {
		o.pillBuf = make([]byte, w*h*4)
	}
	pix := o.pillBuf

	wave := 0.5 + 0.5*math.Sin(ph*1.1)
	// Exact Gemini 4-point astroid star center inside the left side of the pill
	starCX := pad + 22.0
	starCY := halfH
	starR := 9.2 + 1.1*wave
	sweepX := pad + 24.0 + math.Mod(ph*34.0, float64(w)-pad*2-48.0)

	for y := 0; y < h; y++ {
		py := float64(y) + 0.5 - halfH
		for x := 0; x < w; x++ {
			px := float64(x) + 0.5 - halfW
			idx := (y*w + x) * 4

			d := sdRoundedBox(px, py, boxHalfW, boxHalfH, radius)

			// 1. Outside pill: soft blue-dark outer aura glow & shadow
			if d > 0.75 {
				glowT := clamp01(1.0 - d/pad)
				glowA := glowT * glowT * 0.42
				ang := math.Atan2(py, px)
				orb := math.Pow(0.5+0.5*math.Cos(ang-ph*1.35), 4.0)
				r := 32.0 + 55.0*orb
				g := 118.0 + 95.0*orb
				b := 248.0
				a := glowA * (0.55 + 0.45*orb)
				pix[idx+0] = uint8(b * a)
				pix[idx+1] = uint8(g * a)
				pix[idx+2] = uint8(r * a)
				pix[idx+3] = uint8(a * 255.0)
				continue
			}

			// Anti-aliased outer edge coverage (0..1)
			cov := clamp01(0.5 - d)

			// Base frosted dark Google glass (#0B101D -> #121A2E subtle vertical sheen)
			vy := clamp01((py + boxHalfH) / (2.0 * boxHalfH))
			r := 13.0 + 7.0*(1.0-vy)
			g := 18.0 + 10.0*(1.0-vy)
			b := 31.0 + 16.0*(1.0-vy)
			alpha := 0.93 * cov

			// Subtle top glass specular highlight
			if vy < 0.35 && d < -1.5 {
				sheen := (1.0 - vy/0.35) * 0.08
				r += 140.0 * sheen
				g += 185.0 * sheen
				b += 255.0 * sheen
			}

			// 2. Animated orbiting Gemini neon border (1.6px smooth anti-aliased ring)
			borderDist := math.Abs(d + 0.9)
			if borderDist < 1.8 {
				bCov := clamp01(1.0 - borderDist/1.5)
				ang := math.Atan2(py, px)
				comet := math.Pow(0.5+0.5*math.Cos(ang-ph*1.35), 5.0)
				m := 0.5 + 0.5*math.Sin(ang*2.0-ph*0.9)
				br := 42.0*(1-m) + 65.0*m + 175.0*comet
				bg := 135.0*(1-m) + 205.0*m + 50.0*comet
				bb := 248.0 + 7.0*comet
				if br > 255 {
					br = 255
				}
				if bg > 255 {
					bg = 255
				}
				if bb > 255 {
					bb = 255
				}
				mixB := bCov * (0.65 + 0.35*comet)
				r = r*(1-mixB) + br*mixB
				g = g*(1-mixB) + bg*mixB
				b = b*(1-mixB) + bb*mixB
				if alpha < mixB*cov {
					alpha = mixB * cov
				}
			}

			// 3. Soft gliding bottom shimmer energy ribbon
			distBottom := (boxHalfH - py)
			if distBottom >= 0.5 && distBottom <= 4.0 && d < -1.0 {
				dxS := math.Abs(float64(x) - sweepX)
				if dxS < 68.0 {
					sx := 1.0 - dxS/68.0
					sy := 1.0 - math.Abs(distBottom-2.0)/2.0
					sh := sx * sx * clamp01(sy) * 0.85
					r = r*(1-sh) + 120.0*sh
					g = g*(1-sh) + 218.0*sh
					b = b*(1-sh) + 255.0*sh
				}
			}

			// 4. Official 4-point Gemini Astroid Sparkle Logo (curved concave star, subpixel AA)
			sx := float64(x) + 0.5 - starCX
			sy := float64(y) + 0.5 - starCY
			sDist := math.Sqrt(sx*sx + sy*sy)
			if sDist < 18.0 {
				// Radial blue-cyan halo behind the star
				halo := clamp01(1.0 - sDist/16.0)
				halo = halo * halo * (0.38 + 0.16*wave)
				r = r*(1-halo) + 56.0*halo
				g = g*(1-halo) + 165.0*halo
				b = b*(1-halo) + 255.0*halo

				// Exact astroid implicit curve: (|x|/R)^0.62 + (|y|/R)^0.62 <= 1.0
				ax := math.Abs(sx) / starR
				ay := math.Abs(sy) / starR
				ast := math.Pow(ax, 0.62) + math.Pow(ay, 0.62)
				if ast < 1.18 {
					starCov := clamp01((1.06 - ast) / 0.16)
					// Diagonal Gemini gradient across the sparkle (Blue -> Cyan -> Soft Violet + White core)
					gm := clamp01((sx + sy)/(2.0*starR) + 0.5)
					core := clamp01(1.0 - sDist/(starR*0.55))
					sr := 66.0*(1-gm) + 142.0*gm
					sg := 165.0*(1-gm) + 120.0*gm + 65.0*(1-math.Abs(gm-0.5)*2.0)
					sb := 255.0
					sr = sr*(1-core*0.75) + 245.0*(core*0.75)
					sg = sg*(1-core*0.75) + 251.0*(core*0.75)
					sb = sb*(1-core*0.75) + 255.0*(core*0.75)

					r = r*(1-starCov) + sr*starCov
					g = g*(1-starCov) + sg*starCov
					b = b*(1-starCov) + sb*starCov
				}
			}

			aByte := uint8(clamp01(alpha) * 255.0)
			pix[idx+0] = uint8(clamp01(b/255.0) * float64(aByte))
			pix[idx+1] = uint8(clamp01(g/255.0) * float64(aByte))
			pix[idx+2] = uint8(clamp01(r/255.0) * float64(aByte))
			pix[idx+3] = aByte
		}
	}

	procRtlMoveMemory.Call(uintptr(bitsPtr), uintptr(unsafe.Pointer(&pix[0])), uintptr(len(pix)))

	// Draw crisp Segoe UI Semibold text directly onto the premultiplied DIB,
	// then restore alpha=245 on touched text pixels so GDI's zero-alpha write doesn't punch holes.
	fontFace, _ := windows.UTF16PtrFromString("Segoe UI")
	hFont, _, _ := procCreateFontW.Call(
		uintptr(^uint32(14)+1), // -15px crisp height
		0, 0, 0, fwSemiBold, 0, 0, 0, 0, 0, 0, 4, 0, // 4 = ANTIALIASED_QUALITY (clean on transparent DIB)
		uintptr(unsafe.Pointer(fontFace)),
	)
	if hFont != 0 {
		defer procDeleteObject.Call(hFont)
		oldFont, _, _ := procSelectObject.Call(memDC, hFont)
		defer procSelectObject.Call(memDC, oldFont)
	}

	procSetBkMode.Call(memDC, transparentMode)
	procSetTextColor.Call(memDC, rgb(242, 247, 255))

	txtPtr, _ := windows.UTF16PtrFromString(txt)
	rc := winRect{Left: int32(pad) + 42, Top: int32(pad), Right: w - int32(pad) - 16, Bottom: h - int32(pad) - 1}
	procDrawTextW.Call(memDC, uintptr(unsafe.Pointer(txtPtr)), ^uintptr(0), uintptr(unsafe.Pointer(&rc)), dtVCenter|dtSingleLine|dtEndEllipsis)

	// Fixup alpha channel on the text region (GDI DrawText sets alpha byte to 0 on pixels it paints).
	dibSlice := unsafe.Slice((*byte)(bitsPtr), w*h*4)
	for y := int(rc.Top); y < int(rc.Bottom); y++ {
		for x := int(rc.Left); x < int(rc.Right); x++ {
			idx := (y*w + x) * 4
			if dibSlice[idx+3] == 0 && (dibSlice[idx+0] > 0 || dibSlice[idx+1] > 0 || dibSlice[idx+2] > 0) {
				dibSlice[idx+3] = 248
			}
		}
	}

	ptDst := o.cursorPillPos(w, h)
	sz := winSize{CX: w, CY: h}
	ptSrc := winPoint{X: 0, Y: 0}
	blend := blendFunction{
		BlendOp:             acSrcOver,
		SourceConstantAlpha: 255,
		AlphaFormat:         acSrcAlpha,
	}
	procUpdateLayeredWindow.Call(
		o.pillHwnd,
		screenDC,
		uintptr(unsafe.Pointer(&ptDst)),
		uintptr(unsafe.Pointer(&sz)),
		memDC,
		uintptr(unsafe.Pointer(&ptSrc)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
}
func rgb(r, g, b uint8) uintptr {
	return uintptr(uint32(r) | uint32(g)<<8 | uint32(b)<<16)
}

func parseHexColor(hexStr string) (uint8, uint8, uint8) {
	s := strings.TrimPrefix(strings.TrimSpace(hexStr), "#")
	if len(s) != 6 {
		return 66, 133, 244 // #4285F4 Gemini blue
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 66, 133, 244
	}
	return uint8((v >> 16) & 0xFF), uint8((v >> 8) & 0xFF), uint8(v & 0xFF)
}


func (o *winOverlay) cursorPillPos(w, h int) winPoint {
	var cur winPoint
	if r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&cur))); r == 0 {
		return winPoint{X: int32((o.screenW - w) / 2), Y: 8}
	}
	x := int(cur.X) + 20
	y := int(cur.Y) + 24
	if x+w > o.screenW-8 {
		x = int(cur.X) - w - 16
	}
	if y+h > o.screenH-8 {
		y = int(cur.Y) - h - 16
	}
	if x < 8 {
		x = 8
	}
	if y < 8 {
		y = 8
	}
	if x+w > o.screenW-8 {
		x = o.screenW - w - 8
	}
	if y+h > o.screenH-8 {
		y = o.screenH - h - 8
	}
	return winPoint{X: int32(x), Y: int32(y)}
}

func (o *winOverlay) movePillToCursor() {
	if o.pillHwnd == 0 {
		return
	}
	o.mu.RLock()
	vis := o.visible
	o.mu.RUnlock()
	if !vis {
		return
	}
	pt := o.cursorPillPos(pillWidth, pillHeight)
	procSetWindowPos.Call(
		o.pillHwnd,
		hwndTopmost,
		uintptr(int32(pt.X)),
		uintptr(int32(pt.Y)),
		0, 0,
		swpNoSize|swpNoActivate,
	)
}