# Gooseneck for Windows: review and test record

Scope: this repo (launcher `main.go`, `sys_windows.go`, workflows) and the
Windows-relevant parts of [gooseneck](https://github.com/lubabs770/gooseneck)
(`player/internal/mpv`, `library/download.go`, `library/ytdlp.go`, `config`,
`web`). The only Windows we have is GitHub's `windows-latest`. "Test added"
means `ci/e2e.ps1` checks it there. That script runs in
`.github/workflows/e2e.yml`, which `build.yml` calls on every push and tag;
the release job waits for it.

Status: **fixed** · **test added** · **accepted risk** · **waits on
gooseneck#13–16**. The app builds gooseneck `main`, so fixes in that PR reach
Gooseneck.exe only after Sam merges it and the app is tagged again.

## Findings, most severe first

| # | Severity | Finding | Status |
|---|---|---|---|
| 1 | High | **Non-ASCII download paths are recorded wrong.** On Windows yt-dlp writes pipe output in the ANSI code page. gooseneck stores the path yt-dlp prints as the downloaded file, so a Hebrew/accented title, or a user name like `Ünï`, records a path that doesn't exist: the track never counts as downloaded and replays from YouTube. CI showed `Test User Ünï\…\Ärtist שלום` coming back as `Test User ?n?\…\?rtist `. | **waits on gooseneck#13** (`--encoding utf-8`) · **test added** (e2e runs the bundled yt-dlp with gooseneck's flags under a non-ASCII profile and checks the printed path against the real file) |
| 2 | High | **Any program on port 7777 looked like Gooseneck.** The launcher took any HTTP reply on 7777 as "player up", so it opened the browser on the other program and left its own player exiting silently. | **fixed** (identifies the player by `/api/catalogs` JSON; if the port is held by something else, the dialog says so and suggests a restart) · **test added** (a Python server squats 7777) |
| 3 | High | **Impatient second double-click.** While the first launch was still unpacking, a second launch opened the browser on a dead page. It could also read `running.txt` before the first launch wrote it, then try to "upgrade" the first launch mid-start. | **fixed** (the running launcher sets a `Local\GooseneckReady` event once up; a second launch waits for that event, or for the player to answer for launchers before 0.2.1, up to 2 min) · **test added** (two launches 300 ms apart on a fresh unpack: the waiting one exits only once the player answers, and there's exactly one launcher and one player) |
| 4 | Medium | **Offline first launch** (no catalog cached yet): the player exits, and the user got "couldn't start, send this file to Sam". | **fixed** (if the catalog host or YouTube can't be reached, the dialog says to check the connection) · **test added** (proxy pointed at a dead port, catalog cache deleted: exit 1, offline noticed, nothing left running) |
| 5 | Medium | **Damaged unpack never repaired.** A version folder that existed was trusted, so if antivirus quarantined `yt-dlp.exe` (a frequent false positive), the app stayed broken until a new version came out. | **fixed** (every payload file is checked by size on start, and a short folder is unpacked again) · **test added** (deletes `yt-dlp.exe`; the next start restores it) |
| 6 | Medium | **Antivirus holding fresh .exe files** makes renaming the unpack folder fail with "access denied". | **fixed** (rename retried for 10 s). Not provable on the runner, which has no real-time scanning that grabs the files. |
| 7 | Medium | **Start timeout left an orphan.** If the player didn't answer within 45 s, the launcher showed an error and exited, leaving the player (and any mpv/yt-dlp) running hidden with no tray. | **fixed** (stops everything under its folder before giving up) |
| 8 | Medium | **Windows device names.** An artist or album called `Con`, `Aux`, `Nul`, `COM1`… can't be a folder on Windows, so its download failed. | **waits on gooseneck#13** · **test added** there (the Windows CI leg creates every cleaned name as a real folder and file) |
| 9 | Low | **Video id used unsanitized in the download path** (`../` could leave the music folder). The API's Origin/Sec-Fetch-Site guard already blocks web pages, so only local processes could send one. | **waits on gooseneck#13** |
| 11 | High | **YouTube's bot wall shown raw.** A user at home got yt-dlp's "Sign in to confirm you're not a bot … --cookies-from-browser" text in the UI for a download; failed streams were skipped silently. | **waits on gooseneck#14 + partiality#1** (plain sentences, raw text to the log; streams report `failed` in `/api/now`) · **test added** (smoke: download and stream through the API must work or show a plain sentence with yt-dlp's text in the log) |
| 12 | Medium | **Stale yt-dlp, no JS runtime.** The exe carried the yt-dlp of its build day, and without a JavaScript runtime yt-dlp drops YouTube's `web`/`tv_samsung` clients. | **fixed** (launcher runs `yt-dlp --update` hidden in the background on start; QuickJS-NG `qjs.exe` + portable `yt-dlp.conf`) · **test added** (smoke: bundled yt-dlp reports `JS runtimes: quickjs`; update logs success) |
| 13 | High | **Old exe downgraded a newer install.** v0.2.0/0.2.1 double-clicked after an upgrade (he still has it in Downloads) took over the running newer version and `cleanOld` deleted the newer folder. | **fixed** (the asking launcher writes `takeover.txt` with its version; the running one refuses an older or unnamed one, ends that exe, and opens the music; a launcher that finds a newer version running just opens it) · **test added** (upgrade from v0.1.0, v0.2.0, v0.2.1 with his data seeded, the old version playing, then the old exe opened again) |
| 14 | High | **Downloads page and disk disagreed.** The page listed DB rows without looking at the disk (deleted/moved files still shown), wrongly recorded paths were never repaired, one album split over artist folders by per-track credits, and `.part` leftovers stayed forever. | **waits on gooseneck#15** (catalog artist name for the folder; Reconcile on start and on the page) · **test added** (awkward names, a lost record, a moved and a deleted file, an old `.part`: page == disk) |
| 15 | Medium | **No way to update.** He'd need to find the site and download again. | **fixed** (checks GitHub releases on start and daily, verifies `Gooseneck.exe.sha256`, swaps by renaming the running exe; tray says "Updated to vX") · **test added** (local release server: a bad checksum is refused and nothing changes; a good one swaps, the next start runs it and removes the old exe) |
| 16 | Medium | **Player crash left a dead page; nothing on screen for seconds at start.** | **fixed** (launcher restarts the player, at most 5 times in 10 min; a "Getting your music ready" page on 127.0.0.1:7778 shows in ~0.5 s and moves on by itself) · **test added** |
| 17 | Medium | **A momentary YouTube refusal skipped the song.** | **waits on gooseneck#16** (one retry after 3 s, then a plain note and the next song) |
| 10 | Low | Tray "Open Gooseneck" error dialog ignored the specific messages, and its port check could blame our own stuck player. | **fixed** (shared `userMsg`; stuck player stopped before restart) |

## Checked and fine

- **Console windows.** Every child is windowless. The launcher starts the
  player with `CREATE_NO_WINDOW`. gooseneck starts mpv and the scrobble daemon
  with `CREATE_NO_WINDOW` (`mpv.Detach`). yt-dlp for downloads inherits the
  player's hidden console. mpv (a GUI binary) runs yt-dlp for streams without
  a window. **Test added**: `ci/winwatch` hooks `EVENT_OBJECT_SHOW`, so it
  also catches windows that flash for milliseconds. A plain `cmd.exe` is seen
  every run (the runner has a real desktop, and its default terminal is
  Windows Terminal), and the whole run then shows zero windows from
  Gooseneck, the player, mpv, yt-dlp or any console host. That covers the
  headless runs and a normal start with the tray.
- **Windows IPC.** Real playback over `\\.\pipe\gooseneck-mpv`, driven through
  the HTTP API: play, position advancing, pause (position holds), SSE
  `/api/events` carrying the paused state, resume, absolute and relative seek,
  volume, queue list/next/prev/append/remove/jump, repeat. **Test added.**
  mpv uses `--ao=null`, set through gooseneck's own `player_args`, which come
  after its built-in flags, so the shipped flags don't override it.
- **Quit while playing.** `Gooseneck.exe --quit` while mpv plays leaves no
  launcher, gooseneck-player, mpv or yt-dlp. **Test added.**
- **Tray icon.** `Shell_NotifyIconGetRect` on the launcher's `SystrayClass`
  window (icon id 100) returns a real rect in the notification area.
  **Test added.**
- **Upgrades.** v0.1.0 (no tray, no mutex) and v0.2.0 (mutex + quit event) →
  new build: the old launcher is gone, the old folder deleted, one player
  running from the new folder. **Test added.**
- **Space + non-ASCII profile.** The whole e2e runs with
  `USERPROFILE`/`LOCALAPPDATA`/`APPDATA`/`TEMP` under
  `C:\Users\Test User Ünï\`, the exe in its `Downloads`, and the tracks under
  Hebrew folder names. **Test added.**
- **Paths over 260 characters.** yt-dlp writes them fine, so nothing to fix.
- **Cross-site requests to the API.** gooseneck's `guard` rejects foreign
  `Host` (DNS rebinding) and cross-site `Origin`/`Sec-Fetch-Site` on writes.

## Accepted risks

- **OneDrive-redirected Music folder.** Downloads go to
  `%USERPROFILE%\Music\gooseneck`, not the redirected Music library. That's
  deliberate: putting gigabytes of audio in OneDrive would sync it and use
  up the free quota. Gooseneck itself finds the files either way.
- **Sleep/resume.** The launcher and player don't care. A YouTube stream URL
  can expire during a long sleep, and mpv then skips to the next track. A
  hosted runner can't be suspended, so this is untested.
- **Offline detection is a guess.** The player doesn't report why it exited,
  so the launcher probes the catalog host and YouTube afterwards. On a network
  that blocks YouTube, the user is told they're offline, which is close
  enough: the app can't work there anyway.
- **Port 7777 is fixed.** A second Windows user signed in at the same time,
  or another program on 7777, gets a clear dialog rather than a different
  port. Picking a different port would lose partiality's per-origin browser
  storage.
- **Log growth.** `gooseneck.log` is truncated past 5 MB on each launch. The
  player logs little while running. `daemon.log` sits in `%TEMP%`.
- **YouTube's bot wall can't be beaten from GitHub's IPs.** Probed on
  `windows-latest` (Dec 13, 42 attempts, two videos): bare yt-dlp
  2026.12.12, +deno 2.9.9, +bgutil PO tokens (Rust 0.8.1, CLI and HTTP
  server, real BotGuard tokens minted, `fetch_pot=always`), clients
  default/mweb/web/web_safari/web_music/tv/tv_simply/tv_samsung/
  tv_downgraded/android/android_vr/ios/visionos/web_embedded, a
  music.youtube.com URL, and nightly: every one got "Sign in to confirm
  you're not a bot". So deno (~100 MB) and the PO token server (~46 MB) are
  not bundled: no evidence they help, and they'd nearly double the exe.
  From a home connection the same yt-dlp + QuickJS gets format 140 in ~3 s.
  What's left is the user's IP: if YouTube walls it, he's told in a
  sentence to try again later.
- **No browser cookies.** `--cookies-from-browser` can't read Chrome or Edge
  on Windows (app-bound encryption, yt-dlp#10927, still open), and using a
  real Google account with yt-dlp risks that account being banned (yt-dlp
  wiki). Firefox cookies would work, but only with Sam's say-so.
- **mpv's own stream titles.** mpv's ytdl hook reads yt-dlp's JSON through the
  same ANSI pipe, so non-ASCII stream titles inside mpv can be mangled.
  gooseneck shows its own metadata, so nothing visible changes.
- **8.3 short paths.** `killUnder` compares process paths with
  `%LOCALAPPDATA%` as given. A profile reached through a short (`TESTUS~1`)
  path would not match, and leftover players would survive until reboot.
  Windows sets long paths by default.
- **Downloads can't be proven on CI.** YouTube bot-checks GitHub's IPs (see
  above). The smoke job proves the refusal reaches the user as a sentence
  and warns on the bot check alone. The e2e checks that
  the player starts yt-dlp, windowless. It checks file naming by running the
  bundled yt-dlp with gooseneck's flags against a local server through the
  generic extractor, because gooseneck's API only downloads YouTube ids.

## Not run on CI

- Real speakers: the runner has no audio device, so tracks play into
  `--ao=null`. Decoding, timing, seeking and queueing are real; sound output
  isn't.
- Clicking the tray menu: the icon is proven registered, but clicking Quit
  isn't automated. `--quit` runs the same `shutdown()`.
- SmartScreen "Windows protected your PC": artifacts downloaded inside CI
  don't carry Mark-of-the-Web.
- Antivirus behaviour (#5 is simulated by deleting the file, #6 untested).
