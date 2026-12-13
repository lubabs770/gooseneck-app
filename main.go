// Gooseneck.exe: unpacks the bundled player + web UI, starts the player in the
// background (no window), opens the UI in the default browser, and stays in the
// tray so the music can be stopped. One instance at a time (named mutex).
package main

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"encoding/json"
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
	"sync"
	"sync/atomic"
	"time"
)

//go:embed payload.zip
var payload []byte

//go:embed winres/icon.png
var iconPNG []byte

//go:embed starting.html
var startingHTML []byte

var version = "dev" // set by -ldflags "-X main.version=..."

const (
	addr     = "127.0.0.1:7777"
	url      = "http://" + addr
	pageAddr = "127.0.0.1:7778" // the launcher's own "starting…" page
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

// --tray (Start with Windows) starts the music player without opening the
// browser.
var trayOnly = len(os.Args) > 1 && os.Args[1] == "--tray"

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
	setStatus("failed", userMsg(err, "Gooseneck couldn't start."))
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
		// The same version, or a newer one (an old copy of the exe double-
		// clicked after an update): just open what's running.
		if !quit && (string(running) == version || newer(string(running), version)) && answers() {
			if trayOnly {
				return nil
			}
			log.Printf("%s already running, opening %s", running, url)
			return open()
		}
		log.Printf("asking running launcher %q to quit", running)
		who := version
		if quit {
			who = "quit"
		}
		// say who asks, so the running launcher can refuse an older one
		os.WriteFile(filepath.Join(base, "takeover.txt"), []byte(who), 0o644)
		err := takeOver()
		os.Remove(filepath.Join(base, "takeover.txt")) // an older launcher never reads it
		if err != nil {
			return err
		}
	}
	// We hold the instance lock: any player still around (an older version,
	// or one whose launcher died) is a leftover.
	stopMusic()
	if quit {
		return nil
	}
	updated := cleanUpdate()
	// Show something right away: the launcher's page says "starting" and
	// moves on to the player once it answers.
	page := servePage()
	if page && !headless && !trayOnly {
		openBrowser("http://" + pageAddr + "/")
	}
	cleanOld()
	os.WriteFile(runningPath, []byte(version), 0o644)

	dir := filepath.Join(base, version)
	if err := extract(dir); err != nil {
		return fmt.Errorf("unpack: %w", err)
	}
	updateYtDlp(filepath.Join(dir, "bin"))
	go ensureShortcuts()
	if err := startPlayer(dir); err != nil {
		return err
	}
	setStatus("ready", "")
	if !page && !trayOnly {
		if err := open(); err != nil {
			return err
		}
	}
	note := ""
	if updated {
		note = "Updated to " + version
		log.Printf("first start after updating to %s", version)
	}
	stay(note, func() error { // "Open Gooseneck" from the tray
		if !answers() {
			stopMusic() // a stuck player may still hold the port
			if err := startPlayer(dir); err != nil {
				return err
			}
			setStatus("ready", "")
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
			go watch(dir, playerGen.Add(1), exited)
			return nil
		}
	}
	stopMusic() // don't leave a half-started player (or its mpv) behind with no tray
	return offline(fmt.Errorf("player did not answer on %s within %s", addr, waitFor))
}

// allowTakeover decides a quit request: --quit and newer launchers say so
// in takeover.txt. Launchers before 0.2.2 write nothing; they're older than
// us, and taking over would put the old version back.
func allowTakeover() bool {
	p := filepath.Join(base, "takeover.txt")
	who, err := os.ReadFile(p)
	os.Remove(p)
	if err != nil {
		log.Printf("an older Gooseneck asked to take over; keeping %s", version)
		return false
	}
	ok := string(who) == "quit" || string(who) == version || newer(string(who), version)
	if !ok {
		log.Printf("Gooseneck %s asked to take over; keeping the newer %s", who, version)
	}
	return ok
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

// playerGen changes on every start and every deliberate stop, so a watcher
// knows whether the player it started died on its own.
var playerGen atomic.Int64

var crashes []time.Time // restarts, for giving up on a player that keeps dying

// watch restarts the player if it dies on its own. The web page reconnects by
// itself (EventSource retries).
func watch(dir string, gen int64, exited <-chan error) {
	err := <-exited
	if playerGen.Load() != gen {
		return // stopped on purpose
	}
	now := time.Now()
	crashes = append(crashes, now)
	for len(crashes) > 0 && now.Sub(crashes[0]) > 10*time.Minute {
		crashes = crashes[1:]
	}
	log.Printf("player stopped by itself (%v); restart %d", err, len(crashes))
	if len(crashes) > 5 {
		setStatus("failed", userMsg(err, "The music stopped and couldn't restart."))
		return
	}
	setStatus("starting", "")
	time.Sleep(time.Second)
	if playerGen.Load() != gen {
		return
	}
	if err := startPlayer(dir); err != nil {
		log.Printf("restart: %v", err)
		setStatus("failed", userMsg(err, "The music stopped and couldn't restart."))
		return
	}
	setStatus("ready", "")
}

// status is what the launcher's page shows.
var status = struct {
	sync.Mutex
	State string `json:"state"` // starting | ready | failed
	Msg   string `json:"msg"`
}{State: "starting"}

func setStatus(state, msg string) {
	status.Lock()
	status.State, status.Msg = state, msg
	status.Unlock()
}

// servePage serves the "starting…" page on pageAddr for the launcher's life.
// false if the port is taken.
func servePage() bool {
	ln, err := net.Listen("tcp", pageAddr)
	if err != nil {
		log.Printf("page: %v", err)
		return false
	}
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(startingHTML)
	})
	m.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		status.Lock()
		defer status.Unlock()
		json.NewEncoder(w).Encode(&status)
	})
	go http.Serve(ln, m)
	return true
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
	playerGen.Add(1) // its watcher must not restart it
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
