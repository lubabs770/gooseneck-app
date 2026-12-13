package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"fyne.io/systray"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	mutexName = windows.StringToUTF16Ptr(`Local\Gooseneck`)
	quitName  = windows.StringToUTF16Ptr(`Local\GooseneckQuit`)
	readyName = windows.StringToUTF16Ptr(`Local\GooseneckReady`)
	mutex     windows.Handle
)

// lockInstance takes the single-instance mutex. first=false means another
// launcher holds it; call takeOver to make it quit and inherit the lock.
func lockInstance() (first bool, err error) {
	mutex, err = windows.CreateMutex(nil, true, mutexName)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return false, nil
	}
	return err == nil, err
}

// takeOver signals the running launcher to quit and waits for its lock. The
// lock is never released explicitly: process exit abandons it, which still
// hands it to the next waiter.
func takeOver() error {
	ev, err := windows.CreateEvent(nil, 0, 0, quitName)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	defer windows.CloseHandle(ev)
	if err := windows.SetEvent(ev); err != nil {
		return err
	}
	switch ev, _ := windows.WaitForSingleObject(mutex, 30_000); ev {
	case windows.WAIT_OBJECT_0, windows.WAIT_ABANDONED:
		return nil
	}
	return fmt.Errorf("running launcher did not quit")
}

// started reports whether the running launcher has finished starting.
func started() bool {
	ev, err := windows.OpenEvent(windows.SYNCHRONIZE, false, readyName)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(ev)
	r, _ := windows.WaitForSingleObject(ev, 0)
	return r == windows.WAIT_OBJECT_0
}

// stay keeps the launcher alive (tray icon, or just waiting when headless)
// until Quit is chosen or another launcher signals the quit event. note is a
// line shown at the top of the tray menu ("Updated to …").
func stay(note string, openFn func() error) {
	ev, err := windows.CreateEvent(nil, 0, 0, quitName)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		log.Printf("quit event: %v", err)
	}
	// Tell waiting launchers we're up. The handle lives as long as we do.
	if ready, err := windows.CreateEvent(nil, 1, 1, readyName); err == nil || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.SetEvent(ready)
	}
	quit := make(chan struct{}, 1)
	go func() {
		for {
			windows.WaitForSingleObject(ev, windows.INFINITE)
			if allowTakeover() {
				log.Printf("quit requested by another launcher")
				quit <- struct{}{}
				return
			}
			// An older exe the user double-clicked: end it before it shows
			// an error, and show him the music that's already running.
			killOtherLaunchers()
			if !headless {
				open()
			}
		}
	}()
	shutdown := func() {
		stopMusic()
		log.Printf("quit")
		os.Exit(0)
	}
	go mediaKeys()
	notes := make(chan string, 1)
	go autoUpdate(func(s string) { notes <- s })
	if headless {
		<-quit
		shutdown()
	}
	systray.Run(func() {
		systray.SetIcon(ico(iconPNG))
		systray.SetTooltip("Gooseneck")
		systray.SetOnTapped(func() { // left click on the icon
			if err := openFn(); err != nil {
				log.Printf("error: %v", err)
			}
		})
		mNote := systray.AddMenuItem(note, "")
		mNote.Disable()
		if note == "" {
			mNote.Hide()
		}
		mNow := systray.AddMenuItem("Nothing playing", "")
		mNow.Disable()
		mPlay := systray.AddMenuItem("Pause", "Pause or play the music")
		mNext := systray.AddMenuItem("Next song", "Skip to the next song")
		systray.AddSeparator()
		mOpen := systray.AddMenuItem("Open Gooseneck", "Open Gooseneck in your browser")
		mAuto := systray.AddMenuItemCheckbox("Start with Windows", "Start Gooseneck (without opening the browser) when you sign in", autostart())
		mQuit := systray.AddMenuItem("Quit", "Stop the music and close Gooseneck")
		tick := time.NewTicker(3 * time.Second)
		show := func() {
			np := nowPlaying()
			title, tip := "Nothing playing", "Gooseneck"
			if np.Title != "" {
				title = np.Title
				if np.Artist != "" {
					title += " – " + np.Artist
				}
				tip = "Gooseneck – " + title
			}
			if len([]rune(tip)) > 120 { // the tray cuts tooltips at 127
				tip = string([]rune(tip)[:119]) + "…"
			}
			mNow.SetTitle(title)
			systray.SetTooltip(tip)
			if np.Paused || np.Title == "" {
				mPlay.SetTitle("Play")
			} else {
				mPlay.SetTitle("Pause")
			}
			if np.Title == "" {
				mPlay.Disable()
				mNext.Disable()
			} else {
				mPlay.Enable()
				mNext.Enable()
			}
		}
		show()
		for {
			select {
			case <-tick.C:
				show()
			case s := <-notes:
				mNote.SetTitle(s)
				mNote.Show()
			case <-mPlay.ClickedCh:
				control("toggle")
				show()
			case <-mNext.ClickedCh:
				control("next")
				show()
			case <-mOpen.ClickedCh:
				if err := openFn(); err != nil {
					log.Printf("error: %v", err)
					messageBox("Gooseneck", userMsg(err, "Gooseneck couldn't open."))
				}
			case <-mAuto.ClickedCh:
				if err := setAutostart(!mAuto.Checked()); err != nil {
					log.Printf("autostart: %v", err)
				}
				if autostart() {
					mAuto.Check()
				} else {
					mAuto.Uncheck()
				}
			case <-mQuit.ClickedCh:
				shutdown()
			case <-quit:
				shutdown()
			}
		}
	}, nil)
}

// np is the part of the player's /api/now the tray shows.
type np struct {
	Paused bool
	Title  string
	Artist string
}

func nowPlaying() np {
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(url + "/api/now")
	if err != nil {
		return np{}
	}
	defer resp.Body.Close()
	var v struct {
		Idle   bool `json:"idle"`
		Paused bool `json:"paused"`
		Track  struct {
			Title  string `json:"title"`
			Artist string `json:"artist"`
		} `json:"track"`
	}
	if json.NewDecoder(resp.Body).Decode(&v) != nil || v.Idle {
		return np{}
	}
	return np{v.Paused, v.Track.Title, v.Track.Artist}
}

// control sends a play/pause/next/prev action to the player.
func control(action string) {
	c := http.Client{Timeout: 5 * time.Second}
	resp, err := c.Post(url+"/api/control/"+action, "application/json", nil)
	if err != nil {
		log.Printf("control %s: %v", action, err)
		return
	}
	resp.Body.Close()
}

// ---- media keys ------------------------------------------------------------------

var (
	user32          = windows.NewLazySystemDLL("user32.dll")
	procRegisterHot = user32.NewProc("RegisterHotKey")
	procGetMessage  = user32.NewProc("GetMessageW")
)

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
	private uint32
}

// mediaKeys makes the keyboard's play/pause, next and previous keys control
// the music. They're global hotkeys, so they reach Gooseneck whichever window
// is in front. Another program that took them first keeps them.
func mediaKeys() {
	runtime.LockOSThread() // hotkey messages go to the thread that registered them
	const modNoRepeat, wmHotkey = 0x4000, 0x0312
	keys := []struct {
		vk     uintptr
		action string
	}{{0xB3, "toggle"}, {0xB0, "next"}, {0xB1, "prev"}} // VK_MEDIA_PLAY_PAUSE, _NEXT_TRACK, _PREV_TRACK
	for i, k := range keys {
		if r, _, err := procRegisterHot.Call(0, uintptr(i+1), modNoRepeat, k.vk); r == 0 {
			log.Printf("media key %s: %v", k.action, err)
		}
	}
	var m winMsg
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		if m.message == wmHotkey && m.wParam >= 1 && int(m.wParam) <= len(keys) {
			go control(keys[m.wParam-1].action)
		}
	}
}

// ---- start with Windows ----------------------------------------------------------

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func selfPath() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return p
}

func autostart() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue("Gooseneck")
	return err == nil
}

func setAutostart(on bool) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		return k.DeleteValue("Gooseneck")
	}
	return k.SetStringValue("Gooseneck", `"`+selfPath()+`" --tray`)
}

// ---- shortcuts ---------------------------------------------------------------------

// ensureShortcuts puts "Gooseneck" on the Desktop and in the Start menu on
// the first run, and points the existing ones at this exe if it moved. Ones
// the user deleted stay deleted.
func ensureShortcuts() {
	self := selfPath()
	mark := filepath.Join(base, "shortcuts.txt")
	prev, err := os.ReadFile(mark)
	first := err != nil
	if !first && string(prev) == self {
		return
	}
	if autostart() {
		setAutostart(true) // follow the exe too
	}
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Desktop, windows.FOLDERID_Programs} {
		dir, err := windows.KnownFolderPath(id, windows.KF_FLAG_CREATE)
		if err != nil {
			log.Printf("shortcut folder: %v", err)
			continue
		}
		lnk := filepath.Join(dir, "Gooseneck.lnk")
		if _, err := os.Stat(lnk); !first && err != nil {
			continue
		}
		if err := makeShortcut(lnk, self); err != nil {
			log.Printf("shortcut %s: %v", lnk, err)
			return // try again next start
		}
		log.Printf("shortcut %s", lnk)
	}
	os.WriteFile(mark, []byte(self), 0o644)
}

// makeShortcut writes a .lnk through the shell's own COM object, by way of a
// hidden PowerShell. The paths go in the environment, never in the script.
func makeShortcut(lnk, target string) error {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command",
		`$s = (New-Object -ComObject WScript.Shell).CreateShortcut($env:GN_LNK); $s.TargetPath = $env:GN_EXE; `+
			`$s.WorkingDirectory = Split-Path $env:GN_EXE; $s.IconLocation = "$env:GN_EXE,0"; $s.Description = 'Play your music'; $s.Save()`)
	cmd.Env = append(os.Environ(), "GN_LNK="+lnk, "GN_EXE="+target)
	cmd.SysProcAttr = hiddenDetached()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, out)
	}
	return nil
}

// killOtherLaunchers ends every other Gooseneck*.exe launcher (not the
// player, which lives under base).
func killOtherLaunchers() {
	self := uint32(os.Getpid())
	inBase := strings.ToLower(base) + `\`
	eachProcess(func(pid uint32, path string, h windows.Handle) {
		name := strings.ToLower(filepath.Base(path))
		if pid != self && strings.HasPrefix(name, "gooseneck") && strings.HasSuffix(name, ".exe") &&
			!strings.HasPrefix(strings.ToLower(path), inBase) {
			log.Printf("stopping older launcher %s (pid %d)", path, pid)
			windows.TerminateProcess(h, 0)
			windows.WaitForSingleObject(h, 5_000)
		}
	})
}

// killUnder ends every process whose executable lives under dir.
func killUnder(dir string) {
	prefix := strings.ToLower(dir) + `\`
	self := uint32(os.Getpid())
	eachProcess(func(pid uint32, path string, h windows.Handle) {
		if pid != self && strings.HasPrefix(strings.ToLower(path), prefix) {
			log.Printf("stopping %s (pid %d)", path, pid)
			windows.TerminateProcess(h, 0)
			windows.WaitForSingleObject(h, 5_000)
		}
	})
}

// eachProcess calls fn with every process it may query and end.
func eachProcess(fn func(pid uint32, path string, h windows.Handle)) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		log.Printf("process list: %v", err)
		return
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if pe.ProcessID == 0 {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pe.ProcessID)
		if err != nil {
			continue
		}
		buf := make([]uint16, windows.MAX_LONG_PATH)
		n := uint32(len(buf))
		if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
			fn(pe.ProcessID, windows.UTF16ToString(buf[:n]), h)
		}
		windows.CloseHandle(h)
	}
}

// hiddenDetached runs the player with a hidden console (inherited by the
// helpers it starts) in its own process group, so it outlives the launcher.
func hiddenDetached() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP,
	}
}

func openBrowser(u string) error {
	return windows.ShellExecute(0, windows.StringToUTF16Ptr("open"), windows.StringToUTF16Ptr(u), nil, nil, windows.SW_SHOWNORMAL)
}

func messageBox(title, text string) {
	windows.MessageBox(0, windows.StringToUTF16Ptr(text), windows.StringToUTF16Ptr(title), windows.MB_OK|windows.MB_ICONERROR)
}
