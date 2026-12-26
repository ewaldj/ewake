package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/ewaldj/ewake/core"
	"golang.org/x/sys/windows"
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	findWindowEx     = user32.NewProc("FindWindowExW")
	createIcon       = user32.NewProc("CreateIconFromResourceEx")
	destroyIcon      = user32.NewProc("DestroyIcon")
	getSystemMetrics = user32.NewProc("GetSystemMetrics")
	coCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")

	clsidTaskbarList = windows.GUID{Data1: 0x56FDF344, Data2: 0xFD6D, Data3: 0x11D0, Data4: [8]byte{0x95, 0x8A, 0x00, 0x60, 0x97, 0xC9, 0xA0, 0x90}}
	iidTaskbarList3  = windows.GUID{Data1: 0xEA1AFB91, Data2: 0x9E28, Data3: 0x4B86, Data4: [8]byte{0x90, 0xE9, 0x9E, 0x9F, 0x8A, 0x5E, 0xEF, 0xAF}}
)

// Methods of ITaskbarList3 by position in the vtable
type taskbarList struct{ vt *[21]uintptr }

const (
	vtRelease        = 2
	vtHrInit         = 3
	vtSetOverlayIcon = 18
)

func (l *taskbarList) call(method int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(l.vt[method], append([]uintptr{uintptr(unsafe.Pointer(l))}, args...)...)
	return r
}

// mainWindow finds the Wails window of this process (0 = not there yet).
func mainWindow() uintptr {
	class, _ := windows.UTF16PtrFromString("wailsWindow")
	for h := uintptr(0); ; {
		h, _, _ = findWindowEx.Call(0, h, uintptr(unsafe.Pointer(class)), 0)
		if h == 0 {
			return 0
		}
		var pid uint32
		windows.GetWindowThreadProcessId(windows.HWND(h), &pid)
		if pid == windows.GetCurrentProcessId() {
			return h
		}
	}
}

func badgeIcon(n int) uintptr {
	const smCxSmIcon = 49
	w, _, _ := getSystemMetrics.Call(smCxSmIcon)
	size := max(16, int(w))
	img := core.BadgeImage(n, size)
	// Icon resource: BITMAPINFOHEADER, BGRA from bottom to top, empty AND mask
	var b bytes.Buffer
	mask := (size + 31) / 32 * 4 * size
	binary.Write(&b, binary.LittleEndian, []uint32{40, uint32(size), uint32(size * 2), 1 | 32<<16, 0, uint32(size*size*4 + mask), 0, 0, 0, 0})
	for y := size - 1; y >= 0; y-- {
		for x := range size {
			c := img.NRGBAAt(x, y)
			b.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	b.Write(make([]byte, mask))
	h, _, _ := createIcon.Call(uintptr(unsafe.Pointer(&b.Bytes()[0])), uintptr(b.Len()), 1, 0x00030000, uintptr(size), uintptr(size), 0)
	return h
}

func setBadge(n int) {
	hwnd := mainWindow()
	if hwnd == 0 {
		return
	}
	runtime.LockOSThread() // COM belongs to the thread
	defer runtime.UnlockOSThread()
	// S_FALSE (already initialized) also needs CoUninitialize
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(1) {
		return
	}
	defer windows.CoUninitialize()
	var l *taskbarList
	const inprocServer = 1
	hr, _, _ := coCreateInstance.Call(uintptr(unsafe.Pointer(&clsidTaskbarList)), 0, inprocServer,
		uintptr(unsafe.Pointer(&iidTaskbarList3)), uintptr(unsafe.Pointer(&l)))
	if int32(hr) < 0 || l == nil {
		return
	}
	defer l.call(vtRelease)
	if int32(l.call(vtHrInit)) < 0 {
		return
	}
	var icon uintptr // 0 removes the number
	if n > 0 {
		if icon = badgeIcon(n); icon == 0 {
			return
		}
		defer destroyIcon.Call(icon)
	}
	text, _ := windows.UTF16PtrFromString(fmt.Sprintf("%d online", n)) // for screen readers
	l.call(vtSetOverlayIcon, hwnd, icon, uintptr(unsafe.Pointer(text)))
	runtime.KeepAlive(text)
}
