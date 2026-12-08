// Gooseneck.exe: unpacks the bundled player + web UI, starts the player in the
// background (no window), opens the UI in the default browser, and stays in the
// tray so the music can be stopped. One instance at a time (named mutex).
package main

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

//go:embed payload.zip
var payload []byte

//go:embed winres/icon.png
var iconPNG []byte

var version = "dev" // set by -ldflags "-X main.version=..."

const (
	addr     = "127.0.0.1:7777"
	url      = "http://" + addr
	waitFor  = 45 * time.Second // first start downloads the music catalog
	maxLogSz = 5 << 20
)

// GOOSENECK_HEADLESS=1 (used by CI): no tray, no browser, no dialogs, exit
// code 1 on failure.
var headless = os.Getenv("GOOSENECK_HEADLESS") == "1"

var (
	base    = filepath.Join(os.Getenv("LOCALAPPDATA"), "Gooseneck")
	logPath = filepath.Join(base, "gooseneck.log")
	logf    *os.File
)

func main() {
	quit := len(os.Args) > 1 && os.Args[1] == "--quit"
	if err := run(quit); err != nil {
		log.Printf("error: %v", err)
		fail()
	}
}

func fail() {
	if !headless {
		messageBox("Gooseneck", "Gooseneck couldn't start. Try again, or send this file to Sam:\n\n"+logPath)
	}
	os.Exit(1)
}

func run(quit bool) error {
	if err := os.MkdirAll(base, 0o755); err != nil {
		return err
	}
	if fi, err := os.Stat(logPath); err == nil && fi.Size() > maxLogSz {
		os.Truncate(logPath, 0)
	}
	var err error
	if logf, err = os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err != nil {
		return err
	}
	log.SetOutput(logf)
	log.Printf("launcher %s starting (quit=%v)", version, quit)

	runningPath := filepath.Join(base, "running.txt")
	first, err := lockInstance()
	if err != nil {
		return err
	}
	if !first {
		running, _ := os.ReadFile(runningPath)
		if !quit && string(running) == version {
			log.Printf("already running, opening %s", url)
			return open()
		}
		log.Printf("asking running launcher %q to quit", running)
		if err := takeOver(); err != nil {
			return err
		}
	}
	// We hold the instance lock: any player still around (an older version,
	// or one whose launcher died) is a leftover.
	stopMusic()
	if quit {
		return nil
	}
	cleanOld()
	os.WriteFile(runningPath, []byte(version), 0o644)

	dir := filepath.Join(base, version)
	if err := extract(dir); err != nil {
		return fmt.Errorf("unpack: %w", err)
	}
	if err := startPlayer(dir); err != nil {
		return err
	}
	if err := open(); err != nil {
		return err
	}
	stay(func() error { // "Open Gooseneck" from the tray
		if !answers() {
			if err := startPlayer(dir); err != nil {
				return err
			}
		}
		return open()
	})
	return nil
}

func startPlayer(dir string) error {
	bin := filepath.Join(dir, "bin")
	cmd := exec.Command(filepath.Join(bin, "gooseneck-player.exe"),
		"serve", "--ui", filepath.Join(dir, "ui"), "--addr", addr)
	cmd.Dir = bin
	// exec dedups env case-insensitively on Windows, last entry wins over "Path=".
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = hiddenDetached()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start player: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	deadline := time.Now().Add(waitFor)
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			return fmt.Errorf("player exited early: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
		if answers() {
			log.Printf("player up (pid %d)", cmd.Process.Pid)
			return nil
		}
	}
	return fmt.Errorf("player did not answer on %s within %s", addr, waitFor)
}

// stopMusic asks the player to stop, then ends every process running from our
// folder (player, mpv, yt-dlp, any version).
func stopMusic() {
	c := http.Client{Timeout: 2 * time.Second}
	if resp, err := c.Post(url+"/api/control/stop", "application/json", nil); err == nil {
		resp.Body.Close()
	}
	killUnder(base)
}

// cleanOld removes other versions' folders and unfinished unpacks.
func cleanOld() {
	entries, _ := os.ReadDir(base)
	for _, e := range entries {
		if e.IsDir() && e.Name() != version {
			if err := os.RemoveAll(filepath.Join(base, e.Name())); err != nil {
				log.Printf("cleanup %s: %v", e.Name(), err)
			}
		}
	}
}

func answers() bool {
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(url + "/")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

func open() error {
	if headless {
		return nil
	}
	return openBrowser(url)
}

// extract unpacks the payload into dir unless it's already there. It unpacks to
// a temp sibling and renames, so a half-finished unpack is never reused.
func extract(dir string) error {
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".unpack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp) // no-op after a successful rename
	zr, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return err
	}
	for _, f := range zr.File {
		dst := filepath.Join(tmp, filepath.FromSlash(f.Name))
		if !strings.HasPrefix(dst, tmp+string(os.PathSeparator)) {
			return fmt.Errorf("bad path in payload: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := writeFile(f, dst); err != nil {
			return err
		}
	}
	return os.Rename(tmp, dir)
}

func writeFile(f *zip.File, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, src)
	return errors.Join(err, out.Close())
}

// ico wraps a PNG in a one-image .ico (PNG-in-ICO, Vista+), which the tray needs.
func ico(png []byte) []byte {
	n := uint32(len(png))
	h := []byte{0, 0, 1, 0, 1, 0, // reserved, type=icon, count=1
		0, 0, 0, 0, 1, 0, 32, 0, // 256x256, no palette, 1 plane, 32bpp
		byte(n), byte(n >> 8), byte(n >> 16), byte(n >> 24),
		22, 0, 0, 0} // image offset
	return append(h, png...)
}
