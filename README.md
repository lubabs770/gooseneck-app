# Gooseneck

**Download and instructions: <https://gooseneck-music.doofus.workers.dev/>**

Music player for Windows. It opens in your web browser.

## How to use it

1. Go to [Releases](https://github.com/lubabs770/gooseneck-app/releases/latest) and download **Gooseneck.exe**.
2. Double-click it.
3. If Windows says "Windows protected your PC", click **More info**, then **Run anyway**.
4. Your music opens in your browser.

To come back later, double-click Gooseneck.exe again.

To stop the music, click the music-note icon near the clock and choose Quit.

If something goes wrong, a message will tell you which file to send to Sam.

---

## For Sam

`Gooseneck.exe` is a small Go launcher (`main.go`, `sys_windows.go`) built with
`-H windowsgui`. It embeds `payload.zip` (gooseneck-player.exe, mpv.exe,
yt-dlp.exe, partiality), unpacks it to `%LOCALAPPDATA%\Gooseneck\<version>\`
(temp dir + rename), starts `gooseneck-player.exe serve --ui … --addr
127.0.0.1:7777` hidden and detached, waits for the port, opens the browser, and
stays in the tray (Open Gooseneck / Quit). A named mutex keeps one launcher: a
second launch of the same version only opens the browser; a different version
makes the running one quit and takes over. On start it ends leftover processes
under `%LOCALAPPDATA%\Gooseneck\` and deletes other versions' folders. Quit
(or `Gooseneck.exe --quit`) stops the player, mpv and yt-dlp. Errors go to a
MessageBox; the log is `%LOCALAPPDATA%\Gooseneck\gooseneck.log`.

`GOOSENECK_HEADLESS=1` skips the tray, browser and dialogs (used by CI).

Built entirely in `.github/workflows/build.yml`: gooseneck from source at the
`gooseneck_ref` input (default `main`), mpv from
shinchiro/mpv-winbuild-cmake, yt-dlp from its releases, partiality `main`, icon
and version info via go-winres. A Windows job smoke-tests `/`,
`/api/catalogs`, a real track download, and that quitting leaves nothing running. `e2e.yml` (`ci/e2e.ps1`) plays local tracks through mpv's named pipe and drives the API, and also checks for windows, the tray, upgrades, odd profile paths, offline and port clashes; see `REVIEW.md`. Tags `v*` publish a release with `Gooseneck.exe` once both pass.
