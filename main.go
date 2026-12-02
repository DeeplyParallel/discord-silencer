//go:build windows

// Discord Silencer — switch Discord's app volume between two profiles from the system tray.
//
//	Left-click tray icon  -> toggle Normal <-> Quiet
//	Right-click           -> pick profile, set levels, start with Windows, quit
//
// Settings: %APPDATA%\DiscordSilencer\config.json
// Build:    GOOS=windows GOARCH=amd64 go build -ldflags "-H windowsgui -s -w" -o DiscordSilencer.exe
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// ---------------------------------------------------------------- Win32 bindings

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")

	pRegisterClassExW        = user32.NewProc("RegisterClassExW")
	pCreateWindowExW         = user32.NewProc("CreateWindowExW")
	pDefWindowProcW          = user32.NewProc("DefWindowProcW")
	pDestroyWindow           = user32.NewProc("DestroyWindow")
	pGetMessageW             = user32.NewProc("GetMessageW")
	pTranslateMessage        = user32.NewProc("TranslateMessage")
	pDispatchMessageW        = user32.NewProc("DispatchMessageW")
	pPostQuitMessage         = user32.NewProc("PostQuitMessage")
	pPostMessageW            = user32.NewProc("PostMessageW")
	pSetTimer                = user32.NewProc("SetTimer")
	pCreatePopupMenu         = user32.NewProc("CreatePopupMenu")
	pAppendMenuW             = user32.NewProc("AppendMenuW")
	pTrackPopupMenu          = user32.NewProc("TrackPopupMenu")
	pDestroyMenu             = user32.NewProc("DestroyMenu")
	pGetCursorPos            = user32.NewProc("GetCursorPos")
	pSetForegroundWindow     = user32.NewProc("SetForegroundWindow")
	pCreateIconIndirect      = user32.NewProc("CreateIconIndirect")
	pDestroyIcon             = user32.NewProc("DestroyIcon")
	pRegisterWindowMessageW  = user32.NewProc("RegisterWindowMessageW")
	pShellNotifyIconW        = shell32.NewProc("Shell_NotifyIconW")
	pGetModuleHandleW        = kernel32.NewProc("GetModuleHandleW")
	pOpenProcess             = kernel32.NewProc("OpenProcess")
	pQueryFullProcessImageNm = kernel32.NewProc("QueryFullProcessImageNameW")
	pCloseHandle             = kernel32.NewProc("CloseHandle")
	pCreateMutexW            = kernel32.NewProc("CreateMutexW")
	pCreateDIBSection        = gdi32.NewProc("CreateDIBSection")
	pCreateBitmap            = gdi32.NewProc("CreateBitmap")
	pDeleteObject            = gdi32.NewProc("DeleteObject")
	pCoInitializeEx          = ole32.NewProc("CoInitializeEx")
	pCoCreateInstance        = ole32.NewProc("CoCreateInstance")
	pRegOpenKeyExW           = advapi32.NewProc("RegOpenKeyExW")
	pRegSetValueExW          = advapi32.NewProc("RegSetValueExW")
	pRegDeleteValueW         = advapi32.NewProc("RegDeleteValueW")
	pRegQueryValueExW        = advapi32.NewProc("RegQueryValueExW")
	pRegCloseKey             = advapi32.NewProc("RegCloseKey")
)

const (
	wmDestroy   = 0x0002
	wmTimer     = 0x0113
	wmNull      = 0x0000
	wmLButtonUp = 0x0202
	wmRButtonUp = 0x0205
	wmTray      = 0x8000 + 1 // WM_APP+1

	nimAdd    = 0
	nimModify = 1
	nimDelete = 2
	nifMsg    = 1
	nifIcon   = 2
	nifTip    = 4

	mfString    = 0x0000
	mfChecked   = 0x0008
	mfPopup     = 0x0010
	mfSeparator = 0x0800
	tpmFlags    = 0x0100 | 0x0002 | 0x0020 // RETURNCMD | RIGHTBUTTON | BOTTOMALIGN
)

type point struct{ X, Y int32 }

type msgT struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	Private uint32
}

type wndClassEx struct {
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

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type notifyIconData struct {
	Size            uint32
	Wnd             uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GuidItem        guid
	BalloonIcon     uintptr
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

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

func u16(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }

// ---------------------------------------------------------------- config

type config struct {
	Normal  int    `json:"normal"`
	Quiet   int    `json:"quiet"`
	Active  string `json:"active"`
	Process string `json:"process"`
}

var (
	cfg     = config{Normal: 100, Quiet: 30, Active: "normal", Process: "discord.exe"}
	cfgPath = filepath.Join(os.Getenv("APPDATA"), "DiscordSilencer", "config.json")
)

func loadCfg() {
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		return
	}
	c := cfg
	if json.Unmarshal(b, &c) == nil {
		c.Normal = clamp(c.Normal)
		c.Quiet = clamp(c.Quiet)
		if c.Active != "quiet" {
			c.Active = "normal"
		}
		if strings.TrimSpace(c.Process) == "" {
			c.Process = "discord.exe"
		}
		cfg = c
	}
}

func saveCfg() {
	_ = os.MkdirAll(filepath.Dir(cfgPath), 0o755)
	b, _ := json.MarshalIndent(cfg, "", "  ")
	_ = os.WriteFile(cfgPath, b, 0o644)
}

func clamp(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func activePct() int {
	if cfg.Active == "quiet" {
		return cfg.Quiet
	}
	return cfg.Normal
}

// ---------------------------------------------------------------- Core Audio (COM)

func mustGUID(s string) guid {
	var g guid
	var d4 [8]uint32
	fmt.Sscanf(s, "%08x-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x",
		&g.Data1, &g.Data2, &g.Data3, &d4[0], &d4[1], &d4[2], &d4[3], &d4[4], &d4[5], &d4[6], &d4[7])
	for i := range d4 {
		g.Data4[i] = byte(d4[i])
	}
	return g
}

var (
	clsidMMDeviceEnumerator = mustGUID("bcde0395-e52f-467c-8e3d-c4579291692e")
	iidIMMDeviceEnumerator  = mustGUID("a95664d2-9614-4f35-a746-de8db63617e6")
	iidIAudioSessionMgr2    = mustGUID("77aa99a0-1bd6-484f-8bc7-2c654c9a9b6f")
	iidIAudioSessionCtl2    = mustGUID("bfb7ff88-7239-4fc9-8fa2-07c950be9c6d")
	iidISimpleAudioVolume   = mustGUID("87ce5498-68d6-44e5-9215-6da47ef883d8")
)

const clsctxAll = 0x17

func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(idx)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func release(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2)
	}
}

func processName(pid uint32) string {
	h, _, _ := pOpenProcess.Call(0x1000, 0, uintptr(pid)) // PROCESS_QUERY_LIMITED_INFORMATION
	if h == 0 {
		return ""
	}
	defer pCloseHandle.Call(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if r, _, _ := pQueryFullProcessImageNm.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return ""
	}
	return strings.ToLower(filepath.Base(syscall.UTF16ToString(buf[:n])))
}

// setAppVolume sets the volume of every audio session owned by the target process,
// on every active output device. Returns how many sessions were found.
func setAppVolume(exe string, pct int) int {
	exe = strings.ToLower(exe)
	level := float32(pct) / 100
	found := 0
	names := map[uint32]string{}

	var enum uintptr
	if hr, _, _ := pCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&enum))); hr != 0 {
		return 0
	}
	defer release(enum)

	var coll uintptr
	if comCall(enum, 3, 0 /*eRender*/, 1 /*DEVICE_STATE_ACTIVE*/, uintptr(unsafe.Pointer(&coll))) != 0 {
		return 0
	}
	defer release(coll)
	var devCount uint32
	comCall(coll, 3, uintptr(unsafe.Pointer(&devCount)))

	for d := uint32(0); d < devCount; d++ {
		var dev, mgr, senum uintptr
		if comCall(coll, 4, uintptr(d), uintptr(unsafe.Pointer(&dev))) != 0 {
			continue
		}
		if comCall(dev, 3, uintptr(unsafe.Pointer(&iidIAudioSessionMgr2)), clsctxAll, 0, uintptr(unsafe.Pointer(&mgr))) == 0 &&
			comCall(mgr, 5, uintptr(unsafe.Pointer(&senum))) == 0 {
			var n int32
			comCall(senum, 3, uintptr(unsafe.Pointer(&n)))
			for i := int32(0); i < n; i++ {
				var ctl, ctl2, vol uintptr
				if comCall(senum, 4, uintptr(i), uintptr(unsafe.Pointer(&ctl))) != 0 {
					continue
				}
				if comCall(ctl, 0, uintptr(unsafe.Pointer(&iidIAudioSessionCtl2)), uintptr(unsafe.Pointer(&ctl2))) == 0 {
					var pid uint32
					comCall(ctl2, 14, uintptr(unsafe.Pointer(&pid))) // GetProcessId
					name, ok := names[pid]
					if !ok {
						name = processName(pid)
						names[pid] = name
					}
					if pid != 0 && name == exe &&
						comCall(ctl, 0, uintptr(unsafe.Pointer(&iidISimpleAudioVolume)), uintptr(unsafe.Pointer(&vol))) == 0 {
						found++
						var cur float32
						comCall(vol, 4, uintptr(unsafe.Pointer(&cur))) // GetMasterVolume
						if math.Abs(float64(cur-level)) > 0.005 {
							comCall(vol, 3, uintptr(math.Float32bits(level)), 0) // SetMasterVolume
						}
						release(vol)
					}
					release(ctl2)
				}
				release(ctl)
			}
		}
		release(senum)
		release(mgr)
		release(dev)
	}
	return found
}

// ---------------------------------------------------------------- icons

func makeIcon(r, g, b byte, waves int) uintptr {
	const sz = 32
	bih := bitmapInfoHeader{Size: 40, Width: sz, Height: -sz, Planes: 1, BitCount: 32}
	var bits uintptr
	hColor, _, _ := pCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&bih)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hColor == 0 {
		return 0
	}
	px := unsafe.Slice((*[4]byte)(unsafe.Pointer(bits)), sz*sz)
	inSpeaker := func(x, y float64) bool {
		if x >= 7 && x <= 11 && y >= 13 && y <= 19 { // box
			return true
		}
		if x >= 11 && x <= 17 { // cone
			h := 3 + (x-11)*5/6
			return math.Abs(y-16) <= h
		}
		return false
	}
	inWave := func(x, y float64) bool {
		dx, dy := x-15, y-16
		if dx <= 0 || math.Abs(math.Atan2(dy, dx)) > 0.9 {
			return false
		}
		d := math.Hypot(dx, dy)
		radii := []float64{6.5, 10.5}[:waves]
		for _, rad := range radii {
			if math.Abs(d-rad) <= 1.1 {
				return true
			}
		}
		return false
	}
	for y := 0; y < sz; y++ {
		for x := 0; x < sz; x++ {
			fx, fy := float64(x)+0.5, float64(y)+0.5
			d := math.Hypot(fx-16, fy-16)
			a := math.Max(0, math.Min(1, 15.5-d)) // anti-aliased edge
			p := &px[y*sz+x]
			if a == 0 {
				*p = [4]byte{0, 0, 0, 0}
				continue
			}
			cr, cg, cb := r, g, b
			if inSpeaker(fx, fy) || inWave(fx, fy) {
				cr, cg, cb = 255, 255, 255
			}
			*p = [4]byte{cb, cg, cr, byte(a * 255)} // BGRA
		}
	}
	mask := make([]byte, sz*sz/8)
	hMask, _, _ := pCreateBitmap.Call(sz, sz, 1, 1, uintptr(unsafe.Pointer(&mask[0])))
	ii := iconInfo{FIcon: 1, HbmMask: hMask, HbmColor: hColor}
	h, _, _ := pCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	pDeleteObject.Call(hColor)
	pDeleteObject.Call(hMask)
	return h
}

// ---------------------------------------------------------------- start with Windows

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runName = "DiscordSilencer"

func openRunKey() uintptr {
	var hk uintptr
	if r, _, _ := pRegOpenKeyExW.Call(0x80000001 /*HKCU*/, uintptr(unsafe.Pointer(u16(runKey))), 0, 0x0003, uintptr(unsafe.Pointer(&hk))); r != 0 {
		return 0
	}
	return hk
}

func startupEnabled() bool {
	hk := openRunKey()
	if hk == 0 {
		return false
	}
	defer pRegCloseKey.Call(hk)
	r, _, _ := pRegQueryValueExW.Call(hk, uintptr(unsafe.Pointer(u16(runName))), 0, 0, 0, 0)
	return r == 0
}

func setStartup(on bool) {
	hk := openRunKey()
	if hk == 0 {
		return
	}
	defer pRegCloseKey.Call(hk)
	if !on {
		pRegDeleteValueW.Call(hk, uintptr(unsafe.Pointer(u16(runName))))
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	val, _ := syscall.UTF16FromString(`"` + exe + `"`)
	pRegSetValueExW.Call(hk, uintptr(unsafe.Pointer(u16(runName))), 0, 1 /*REG_SZ*/,
		uintptr(unsafe.Pointer(&val[0])), uintptr(len(val)*2))
}

// ---------------------------------------------------------------- tray app

var (
	hwnd           uintptr
	nid            notifyIconData
	iconNormal     uintptr
	iconQuiet      uintptr
	lastFound      = -1
	taskbarCreated uintptr
)

const (
	idNormal  = 1
	idQuiet   = 2
	idStartup = 3
	idEdit    = 4
	idQuit    = 5
	idNormLvl = 100 // +pct
	idQuietLv = 300 // +pct
)

func apply() {
	lastFound = setAppVolume(cfg.Process, activePct())
	updateTray(nimModify)
}

func updateTray(op uintptr) {
	nid.Flags = nifMsg | nifIcon | nifTip
	if cfg.Active == "quiet" {
		nid.Icon = iconQuiet
	} else {
		nid.Icon = iconNormal
	}
	label := "Normal"
	if cfg.Active == "quiet" {
		label = "Quiet"
	}
	tip := fmt.Sprintf("Discord Silencer: %s (%d%%)", label, activePct())
	if lastFound == 0 {
		tip += "\nDiscord not playing audio yet"
	}
	tipU, _ := syscall.UTF16FromString(tip)
	nid.Tip = [128]uint16{}
	copy(nid.Tip[:127], tipU)
	pShellNotifyIconW.Call(op, uintptr(unsafe.Pointer(&nid)))
}

func appendItem(menu uintptr, flags uintptr, id uintptr, text string) {
	pAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(u16(text))))
}

func levelMenu(base int, current int) uintptr {
	m, _, _ := pCreatePopupMenu.Call()
	for p := 5; p <= 100; p += 5 {
		f := uintptr(mfString)
		if p == current {
			f |= mfChecked
		}
		appendItem(m, f, uintptr(base+p), fmt.Sprintf("%d%%", p))
	}
	return m
}

func showMenu() {
	loadCfg()
	m, _, _ := pCreatePopupMenu.Call()
	chk := func(b bool) uintptr {
		if b {
			return mfString | mfChecked
		}
		return mfString
	}
	appendItem(m, chk(cfg.Active == "normal"), idNormal, fmt.Sprintf("Normal (%d%%)", cfg.Normal))
	appendItem(m, chk(cfg.Active == "quiet"), idQuiet, fmt.Sprintf("Quiet (%d%%)", cfg.Quiet))
	appendItem(m, mfSeparator, 0, "")
	appendItem(m, mfPopup, levelMenu(idNormLvl, cfg.Normal), "Set Normal level")
	appendItem(m, mfPopup, levelMenu(idQuietLv, cfg.Quiet), "Set Quiet level")
	appendItem(m, mfSeparator, 0, "")
	appendItem(m, chk(startupEnabled()), idStartup, "Start with Windows")
	appendItem(m, mfString, idEdit, "Edit settings file (any %, other app)...")
	appendItem(m, mfSeparator, 0, "")
	appendItem(m, mfString, idQuit, "Quit")

	var pt point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pSetForegroundWindow.Call(hwnd)
	cmd, _, _ := pTrackPopupMenu.Call(m, tpmFlags, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)
	pPostMessageW.Call(hwnd, wmNull, 0, 0)
	pDestroyMenu.Call(m) // also destroys submenus

	switch id := int(cmd); {
	case id == idNormal:
		cfg.Active = "normal"
	case id == idQuiet:
		cfg.Active = "quiet"
	case id == idStartup:
		setStartup(!startupEnabled())
		return
	case id == idEdit:
		saveCfg()
		exec.Command("notepad.exe", cfgPath).Start()
		return
	case id == idQuit:
		pShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
		pDestroyWindow.Call(hwnd)
		return
	case id > idNormLvl && id <= idNormLvl+100:
		cfg.Normal = id - idNormLvl
	case id > idQuietLv && id <= idQuietLv+100:
		cfg.Quiet = id - idQuietLv
	default:
		return
	}
	saveCfg()
	apply()
}

func wndProc(h, msg, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmTray:
		switch lParam & 0xFFFF {
		case wmLButtonUp:
			loadCfg()
			if cfg.Active == "normal" {
				cfg.Active = "quiet"
			} else {
				cfg.Active = "normal"
			}
			saveCfg()
			apply()
		case wmRButtonUp:
			showMenu()
		}
		return 0
	case wmTimer:
		loadCfg() // picks up manual edits to the settings file
		apply()   // re-applies when Discord restarts or opens a new audio session
		return 0
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	if taskbarCreated != 0 && msg == taskbarCreated { // Explorer restarted: re-add icon
		updateTray(nimAdd)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(h, msg, wParam, lParam)
	return r
}

func main() {
	runtime.LockOSThread()

	// single instance
	if _, _, err := pCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(u16("Local\\DiscordSilencer")))); err == syscall.Errno(183) {
		return
	}

	pCoInitializeEx.Call(0, 2) // COINIT_APARTMENTTHREADED
	loadCfg()
	saveCfg()

	iconNormal = makeIcon(67, 181, 129, 2) // green, two waves
	iconQuiet = makeIcon(240, 165, 40, 1)  // amber, one wave

	inst, _, _ := pGetModuleHandleW.Call(0)
	cls := u16("DiscordSilencerWnd")
	wc := wndClassEx{WndProc: syscall.NewCallback(wndProc), Instance: inst, ClassName: cls}
	wc.Size = uint32(unsafe.Sizeof(wc))
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	hwnd, _, _ = pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(u16("Discord Silencer"))),
		0, 0, 0, 0, 0, 0, 0, inst, 0)
	taskbarCreated, _, _ = pRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(u16("TaskbarCreated"))))

	nid.Size = uint32(unsafe.Sizeof(nid))
	nid.Wnd = hwnd
	nid.ID = 1
	nid.CallbackMessage = wmTray
	updateTray(nimAdd)
	apply()

	pSetTimer.Call(hwnd, 1, 3000, 0)

	var m msgT
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	pDestroyIcon.Call(iconNormal)
	pDestroyIcon.Call(iconQuiet)
}
