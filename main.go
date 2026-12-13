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
	"net"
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
	startMax = 2 * time.Minute  // a whole launcher start: unpack + waitFor, with room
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
		fail(err)
	}
}

// userError is a failure the user can fix; msg is what the dialog says.
type userError struct {
	msg string
	err error
}

func (e userError) Error() string { return e.err.Error() }

func fail(err error) {
	if !headless {
		messageBox("Gooseneck", userMsg(err, "Gooseneck couldn't start."))
	}
	os.Exit(1)
}

// userMsg is the dialog text for err: its own message if the user can fix
// it, else what failed plus the log to send.
func userMsg(err error, what string) string {
	var ue userError
	if errors.As(err, &ue) {
		return ue.msg
	}
	return what + " Try again, or send this file to Sam:\n\n" + logPath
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
		// It may still be starting (an impatient second double-click), so
		// let it finish before deciding: same version and answering means
		// just open the browser; anything else, replace it.
		waitStarted(startMax)
		running, _ := os.ReadFile(runningPath)
		if !quit && string(running) == version && answers() {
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
	updateYtDlp(filepath.Join(dir, "bin"))
	if err := startPlayer(dir); err != nil {
		return err
	}
	if err := open(); err != nil {
		return err
	}
	stay(func() error { // "Open Gooseneck" from the tray
		if !answers() {
			stopMusic() // a stuck player may still hold the port
			if err := startPlayer(dir); err != nil {
				return err
			}
		}
		return open()
	})
	return nil
}

func startPlayer(dir string) error {
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		c.Close() // callers stop our processes first, so this is someone else
		return userError{"Another program is using what Gooseneck needs (port 7777).\n\nRestart your computer, then open Gooseneck again.",
			fmt.Errorf("%s is taken by another program", addr)}
	}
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
			return offline(fmt.Errorf("player exited early: %v", err))
		case <-time.After(300 * time.Millisecond):
		}
		if answers() {
			log.Printf("player up (pid %d)", cmd.Process.Pid)
			return nil
		}
	}
	stopMusic() // don't leave a half-started player (or its mpv) behind with no tray
	return offline(fmt.Errorf("player did not answer on %s within %s", addr, waitFor))
}

// updateYtDlp updates the bundled yt-dlp in the background. YouTube changes
// often and an older Gooseneck.exe carries the yt-dlp of its build day.
// Playback goes on meanwhile with the old one. GOOSENECK_NO_YTDLP_UPDATE=1
// (CI) skips it.
func updateYtDlp(bin string) {
	if os.Getenv("GOOSENECK_NO_YTDLP_UPDATE") == "1" {
		return
	}
	cmd := exec.Command(filepath.Join(bin, "yt-dlp.exe"), "--update")
	cmd.Dir = bin
	cmd.SysProcAttr = hiddenDetached()
	go func() {
		out, err := cmd.CombinedOutput()
		log.Printf("yt-dlp update (err=%v): %s", err, bytes.TrimSpace(out))
	}()
}

// offline turns err into the "needs the internet" message when the hosts the
// player needs on first start (catalog, YouTube) can't be reached. The player
// doesn't say why it failed, so this is a guess made after the fact.
func offline(err error) error {
	c := http.Client{Timeout: 5 * time.Second}
	for _, u := range []string{"https://skmusic.shalomkarr.workers.dev/", "https://www.youtube.com/"} {
		resp, herr := c.Head(u)
		if herr != nil {
			log.Printf("offline? %v", herr)
			return userError{"Gooseneck can't reach the internet. Check your connection, then open Gooseneck again.", err}
		}
		resp.Body.Close()
	}
	return err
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

// answers reports whether gooseneck (not just anything) is serving on addr.
func answers() bool {
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(url + "/api/catalogs") // never waits on mpv
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK && strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json")
}

// waitStarted waits until the running launcher has finished starting (it set
// the ready event) or its player answers (launchers before v0.2.1 never set
// the event). A launcher that fails to start exits, which also ends the wait
// soon after, through answers() staying false until d.
func waitStarted(d time.Duration) {
	for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(300 * time.Millisecond) {
		if started() || answers() {
			return
		}
	}
}

func open() error {
	if headless {
		return nil
	}
	return openBrowser(url)
}

// extract unpacks the payload into dir unless it's already there, whole. It
// unpacks to a temp sibling and renames, so a half-finished unpack is never
// reused; a folder missing files (antivirus quarantined yt-dlp, say) is
// unpacked again.
func extract(dir string) error {
	zr, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); err == nil {
		if complete(dir, zr) {
			return nil
		}
		log.Printf("%s is incomplete, unpacking again", dir)
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".unpack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp) // no-op after a successful rename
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
	// Antivirus scans fresh .exe files and holds them open for a moment, which
	// makes renaming their folder fail with "access denied".
	for i := 0; ; i++ {
		err := os.Rename(tmp, dir)
		if err == nil || i == 40 {
			return err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// complete reports whether every payload file is in dir with the right size
// (yt-dlp.exe updates itself, so any size will do for it).
func complete(dir string, zr *zip.Reader) bool {
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f.Name)))
		if err != nil || fi.Size() != int64(f.UncompressedSize64) && f.Name != "bin/yt-dlp.exe" {
			return false
		}
	}
	return true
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
