//go:build windows

// winwatch is a CI helper (never shipped).
//
//	winwatch watch <log>   log every top-level window that becomes visible, until killed
//	winwatch tray <pid>    exit 0 if <pid> has an icon in the notification area
//
// watch uses a WinEvent hook, so it sees windows that flash for a few
// milliseconds, not just the ones still up when you look.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32         = windows.NewLazySystemDLL("user32.dll")
	shell32        = windows.NewLazySystemDLL("shell32.dll")
	setWinEvent    = user32.NewProc("SetWinEventHook")
	getMessage     = user32.NewProc("GetMessageW")
	getAncestor    = user32.NewProc("GetAncestor")
	getWindowText  = user32.NewProc("GetWindowTextW")
	notifyIconRect = shell32.NewProc("Shell_NotifyIconGetRect")
)

const (
	eventObjectShow = 0x8002
	outOfContext    = 0
	gaRoot          = 2
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: winwatch watch <log> | tray <pid>")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "watch":
		watch(os.Args[2])
	case "tray":
		pid, err := strconv.Atoi(os.Args[2])
		if err != nil {
			fmt.Fprintln(os.Stderr, "tray: bad pid", os.Args[2])
			os.Exit(2)
		}
		os.Exit(tray(uint32(pid)))
	default:
		fmt.Fprintln(os.Stderr, "unknown command", os.Args[1])
		os.Exit(2)
	}
}

func watch(path string) {
	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	runtime.LockOSThread() // the hook is delivered to this thread's message loop
	cb := windows.NewCallback(func(hook windows.Handle, event uint32, hwnd windows.HWND, obj, child int32, thread, at uint32) uintptr {
		if obj != 0 || child != 0 { // OBJID_WINDOW, CHILDID_SELF
			return 0
		}
		if root, _, _ := getAncestor.Call(uintptr(hwnd), gaRoot); windows.HWND(root) != hwnd {
			return 0
		}
		if !windows.IsWindowVisible(hwnd) {
			return 0
		}
		pid, exe, class, title := describe(hwnd)
		// tab-separated: time pid exe class title
		fmt.Fprintf(f, "%s\t%d\t%s\t%s\t%s\n", time.Now().Format("15:04:05.000"), pid, exe, class, title)
		f.Sync()
		return 0
	})
	if h, _, err := setWinEvent.Call(eventObjectShow, eventObjectShow, 0, cb, 0, 0, outOfContext); h == 0 {
		panic(err)
	}
	fmt.Fprintf(f, "# watching\n")
	f.Sync()
	var msg [64]byte
	for {
		if r, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0); int32(r) <= 0 {
			return
		}
	}
}

func describe(hwnd windows.HWND) (pid uint32, exe, class, title string) {
	windows.GetWindowThreadProcessId(hwnd, &pid)
	buf := make([]uint16, 512)
	if n, err := windows.GetClassName(hwnd, &buf[0], int32(len(buf))); err == nil {
		class = windows.UTF16ToString(buf[:n])
	}
	n, _, _ := getWindowText.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	title = windows.UTF16ToString(buf[:n])
	if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); err == nil {
		p := make([]uint16, windows.MAX_LONG_PATH)
		sz := uint32(len(p))
		if windows.QueryFullProcessImageName(h, 0, &p[0], &sz) == nil {
			exe = filepath.Base(windows.UTF16ToString(p[:sz]))
		}
		windows.CloseHandle(h)
	}
	return
}

// tray finds pid's fyne.io/systray window (class SystrayClass, icon id 100)
// and asks the shell where its notification-area icon is.
func tray(pid uint32) int {
	var found windows.HWND
	cb := windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		var p uint32
		windows.GetWindowThreadProcessId(hwnd, &p)
		buf := make([]uint16, 64)
		n, _ := windows.GetClassName(hwnd, &buf[0], int32(len(buf)))
		if p == pid && windows.UTF16ToString(buf[:n]) == "SystrayClass" {
			found = hwnd
			return 0
		}
		return 1
	})
	windows.EnumWindows(cb, nil)
	if found == 0 {
		fmt.Printf("no SystrayClass window for pid %d\n", pid)
		return 1
	}
	id := struct {
		Size uint32
		Wnd  windows.HWND
		ID   uint32
		Guid windows.GUID
	}{Wnd: found, ID: 100}
	id.Size = uint32(unsafe.Sizeof(id))
	var rect windows.Rect
	hr, _, _ := notifyIconRect.Call(uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&rect)))
	fmt.Printf("SystrayClass window %#x, Shell_NotifyIconGetRect hr=%#x rect=%+v\n", found, uint32(hr), rect)
	if hr != 0 {
		return 1
	}
	return 0
}
