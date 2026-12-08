package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"fyne.io/systray"
	"golang.org/x/sys/windows"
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
// until Quit is chosen or another launcher signals the quit event.
func stay(openFn func() error) {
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
		windows.WaitForSingleObject(ev, windows.INFINITE)
		log.Printf("quit requested by another launcher")
		quit <- struct{}{}
	}()
	shutdown := func() {
		stopMusic()
		log.Printf("quit")
		os.Exit(0)
	}
	if headless {
		<-quit
		shutdown()
	}
	systray.Run(func() {
		systray.SetIcon(ico(iconPNG))
		systray.SetTooltip("Gooseneck")
		mOpen := systray.AddMenuItem("Open Gooseneck", "Open Gooseneck in your browser")
		mQuit := systray.AddMenuItem("Quit", "Stop the music and close Gooseneck")
		for {
			select {
			case <-mOpen.ClickedCh:
				if err := openFn(); err != nil {
					log.Printf("error: %v", err)
					messageBox("Gooseneck", userMsg(err, "Gooseneck couldn't open."))
				}
			case <-mQuit.ClickedCh:
				shutdown()
			case <-quit:
				shutdown()
			}
		}
	}, nil)
}

// killUnder ends every process whose executable lives under dir.
func killUnder(dir string) {
	prefix := strings.ToLower(dir) + `\`
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		log.Printf("process list: %v", err)
		return
	}
	defer windows.CloseHandle(snap)
	self := uint32(os.Getpid())
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if pe.ProcessID == self || pe.ProcessID == 0 {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pe.ProcessID)
		if err != nil {
			continue
		}
		buf := make([]uint16, windows.MAX_LONG_PATH)
		n := uint32(len(buf))
		if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
			path := windows.UTF16ToString(buf[:n])
			if strings.HasPrefix(strings.ToLower(path), prefix) {
				log.Printf("stopping %s (pid %d)", path, pe.ProcessID)
				windows.TerminateProcess(h, 0)
				windows.WaitForSingleObject(h, 5_000)
			}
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
