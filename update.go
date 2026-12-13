package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Self-update: on start (after a short pause) and daily, the launcher looks
// at the latest GitHub release. If it's newer, it downloads Gooseneck.exe
// next to the running exe, checks it against the release's
// Gooseneck.exe.sha256, and swaps it in by renaming: Windows lets a running
// exe be renamed, not overwritten. The next double-click runs the new
// version, which takes over from this one like any upgrade and deletes the
// .old file.

const releaseURL = "https://api.github.com/repos/lubabs770/gooseneck-app/releases/latest"

// GOOSENECK_UPDATE_URL (tests) points at another release JSON, and lets a dev
// build update. Dev builds (<next>-dev.<sha>) otherwise never update, so a CI
// artifact under test isn't swapped for the latest release.
var updateURL = os.Getenv("GOOSENECK_UPDATE_URL")

type release struct {
	Tag    string `json:"tag_name"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// autoUpdate runs for the life of the launcher. notify gets a line for the
// tray when an update is ready.
func autoUpdate(notify func(string)) {
	url, wait := releaseURL, time.Minute // let the music start first
	if updateURL != "" {
		url, wait = updateURL, 0
	} else if strings.Contains(version, "-") || version == "dev" {
		return
	}
	time.Sleep(wait)
	for {
		tag, err := updateOnce(url)
		switch {
		case err != nil:
			log.Printf("update: %v", err)
		case tag != "":
			log.Printf("update: %s is ready, it starts next time", tag)
			notify("Gooseneck " + strings.TrimPrefix(tag, "v") + " is ready. It starts next time you open Gooseneck.")
			return
		}
		time.Sleep(24 * time.Hour)
	}
}

// updateOnce installs the latest release next to the running exe if it's
// newer, and returns its tag ("" if already current).
func updateOnce(url string) (string, error) {
	c := http.Client{Timeout: 10 * time.Minute}
	var rel release
	if err := getJSON(&c, url, &rel); err != nil {
		return "", err
	}
	if !newer(rel.Tag, version) {
		return "", nil
	}
	var exeURL, sumURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case "Gooseneck.exe":
			exeURL = a.URL
		case "Gooseneck.exe.sha256":
			sumURL = a.URL
		}
	}
	if exeURL == "" || sumURL == "" {
		return "", fmt.Errorf("%s has no Gooseneck.exe or checksum", rel.Tag)
	}
	want, err := fetchSum(&c, sumURL)
	if err != nil {
		return "", err
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return "", err
	}
	tmp := self + ".new"
	if err := download(&c, exeURL, tmp, want); err != nil {
		os.Remove(tmp)
		return "", err
	}
	old := self + ".old"
	os.Remove(old) // left by the previous update if its launcher has exited
	// antivirus (or anything reading the file) can hold it for a moment
	if err := renameRetry(self, old); err != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("move the running exe aside: %w", err)
	}
	if err := renameRetry(tmp, self); err != nil {
		os.Rename(old, self) // put it back
		os.Remove(tmp)
		return "", err
	}
	return rel.Tag, nil
}

func renameRetry(from, to string) (err error) {
	for i := 0; i < 20; i++ {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return err
}

func getJSON(c *http.Client, url string, v any) error {
	resp, err := c.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

// fetchSum reads a sha256sum-style file ("<hex>  Gooseneck.exe").
func fetchSum(c *http.Client, url string) (string, error) {
	resp, err := c.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", url, resp.Status)
	}
	line, _ := bufio.NewReader(io.LimitReader(resp.Body, 1024)).ReadString('\n')
	sum := strings.ToLower(strings.Fields(line + " ")[0])
	if len(sum) != 64 {
		return "", fmt.Errorf("bad checksum file %q", line)
	}
	return sum, nil
}

func download(c *http.Client, url, dst, wantSum string) error {
	resp, err := c.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), resp.Body)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantSum {
		return fmt.Errorf("checksum mismatch: got %s, want %s", got, wantSum)
	}
	return nil
}

// newer reports whether release tag "vX.Y.Z" is newer than version.
func newer(tag, version string) bool {
	a, b := semver(strings.TrimPrefix(tag, "v")), semver(version)
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func semver(s string) [3]int {
	s, _, _ = strings.Cut(s, "-")
	var v [3]int
	for i, p := range strings.SplitN(s, ".", 3) {
		v[i], _ = strconv.Atoi(p)
	}
	return v
}

// cleanUpdate deletes what the last update left and reports whether this
// start is the first of a freshly updated exe.
func cleanUpdate() bool {
	self, err := os.Executable()
	if err != nil {
		return false
	}
	old := self + ".old"
	if _, err := os.Stat(old); err != nil {
		return false
	}
	// the old launcher may still be exiting (we take over from it)
	for i := 0; i < 20 && os.Remove(old) != nil; i++ {
		time.Sleep(500 * time.Millisecond)
	}
	os.Remove(self + ".new")
	return true
}
