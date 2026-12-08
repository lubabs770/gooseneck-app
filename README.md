# Gooseneck

Music player for Windows. It opens in your web browser.

## How to use it

1. Go to [Releases](https://github.com/lubabs770/gooseneck-app/releases/latest) and download **Gooseneck.exe**.
2. Double-click it.
3. If Windows says "Windows protected your PC", click **More info**, then **Run anyway**.
4. Your music opens in your browser.

To come back later, double-click Gooseneck.exe again.

If something goes wrong, a message will tell you which file to send to Sam.

---

## For Sam

`Gooseneck.exe` is a small Go launcher (`main.go`, `sys_windows.go`) built with
`-H windowsgui`. It embeds `payload.zip` (gooseneck-player.exe, mpv.exe,
yt-dlp.exe, partiality), unpacks it to `%LOCALAPPDATA%\Gooseneck\<version>\`
(temp dir + rename), starts `gooseneck-player.exe serve --ui … --addr
127.0.0.1:7777` hidden and detached, waits for the port, and opens the browser.
If the port already answers it only opens the browser. Errors go to a
MessageBox; the log is `%LOCALAPPDATA%\Gooseneck\gooseneck.log`.

`GOOSENECK_HEADLESS=1` skips the browser and dialogs (used by CI).

Built entirely in `.github/workflows/build.yml`: gooseneck from source at the
`gooseneck_ref` input (default `windows-mpv-ipc`), mpv from
shinchiro/mpv-winbuild-cmake, yt-dlp from its releases, partiality `main`, icon
and version info via go-winres. A Windows job smoke-tests `/` and
`/api/catalogs`. Tags `v*` publish a release with `Gooseneck.exe`.
