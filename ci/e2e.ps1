# End-to-end test of Gooseneck.exe on a real Windows machine (GitHub's
# windows-latest). Runs as a user whose profile path has a space and
# non-ASCII letters. YouTube bot-checks CI machines, so playback is proven
# with local tone files that gooseneck knows as downloads.
param(
  [Parameter(Mandatory)] [string] $Exe,
  [Parameter(Mandatory)] [string] $WinWatch,
  [Parameter(Mandatory)] [string] $Next # the same build stamped 99.0.0, served as an update
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$Exe = (Resolve-Path $Exe).Path
$WinWatch = (Resolve-Path $WinWatch).Path
$Next = (Resolve-Path $Next).Path
$work = $env:RUNNER_TEMP

# ---- helpers -----------------------------------------------------------------

$api = 'http://127.0.0.1:7777/api'
function Get-Api($path) { Invoke-RestMethod "$api/$path" -TimeoutSec 15 }
function Queue { @(Get-Api queue | ForEach-Object { $_ }) } # Invoke-RestMethod returns a JSON array as one object
function Post-Api($path, $body) {
  $json = if ($null -ne $body) { $body | ConvertTo-Json -Depth 6 -Compress } else { '' }
  Invoke-RestMethod -Method Post "$api/$path" -ContentType 'application/json; charset=utf-8' -Body ([Text.Encoding]::UTF8.GetBytes($json)) -TimeoutSec 20
}
function Check($ok, [string] $what) {
  if (-not $ok) { throw "FAILED: $what" }
  Write-Host "  ok: $what"
}
function Wait-Until([scriptblock] $cond, [int] $sec, [string] $what) {
  $end = (Get-Date).AddSeconds($sec)
  while ((Get-Date) -lt $end) {
    try { if (& $cond) { Write-Host "  ok: $what"; return } } catch {}
    Start-Sleep -Milliseconds 300
  }
  throw "FAILED (after ${sec}s): $what"
}
function Section($name) { Write-Host "`n=== $name  ($(Get-Date -Format HH:mm:ss))" }
function Up { try { (Invoke-WebRequest "$api/catalogs" -TimeoutSec 3).StatusCode -eq 200 } catch { $false } }
function Ours { Get-Process gooseneck-player, mpv, yt-dlp -ErrorAction SilentlyContinue }
function Launch([string[]] $argv) {
  $p = if ($argv) { Start-Process $script:exe -ArgumentList $argv -PassThru } else { Start-Process $script:exe -PassThru }
  $null = $p.Handle # keep the handle so ExitCode is readable after exit
  $p
}
function Quit-All {
  $q = Launch @('--quit')
  if (-not $q.WaitForExit(90000)) { throw '--quit did not exit' }
  Check ($q.ExitCode -eq 0) "--quit exit code 0 (got $($q.ExitCode))"
  Wait-Until { -not (Get-Process Gooseneck -ErrorAction SilentlyContinue) } 15 'no launcher left'
  Wait-Until { -not (Ours) } 10 'no gooseneck-player / mpv / yt-dlp left'
}
function Log-Has([string] $pattern) { Select-String -Path "$base\gooseneck.log" -Pattern $pattern -Quiet }
function Now { Get-Api now }

# ---- the test user ---------------------------------------------------------------

$prof = 'C:\Users\Test User Ünï'
$env:USERPROFILE = $prof
$env:HOMEDRIVE = 'C:'; $env:HOMEPATH = $prof.Substring(2)
$env:APPDATA = "$prof\AppData\Roaming"
$env:LOCALAPPDATA = "$prof\AppData\Local"
$env:TEMP = $env:TMP = "$prof\AppData\Local\Temp"
New-Item -ItemType Directory -Force $env:APPDATA, $env:LOCALAPPDATA, $env:TEMP, "$prof\Downloads" | Out-Null
$base = "$env:LOCALAPPDATA\Gooseneck"

# The exe lives in the user's Downloads, like a real download.
Copy-Item $Exe "$prof\Downloads\Gooseneck.exe"
$exe = "$prof\Downloads\Gooseneck.exe"

# Runners have no sound card: tell mpv (through gooseneck's own player_args,
# which come after gooseneck's flags) to play into a null output.
$cfgDir = "$prof\.config\gooseneck"
New-Item -ItemType Directory -Force $cfgDir | Out-Null
Set-Content "$cfgDir\config.toml" 'player_args = ["--no-video", "--ao=null"]' -Encoding utf8NoBOM

# ---- window watcher ----------------------------------------------------------------

Section 'window watcher'
$winlog = "$work\windows.tsv"
$watcher = Start-Process $WinWatch -ArgumentList 'watch', $winlog -PassThru -WindowStyle Hidden
Wait-Until { (Test-Path $winlog) -and (Get-Content $winlog) -match '# watching' } 10 'watcher running'
# Positive control: a console program started normally must be seen.
$ctl = Start-Process cmd.exe -ArgumentList '/c', 'ping -n 3 127.0.0.1 >nul' -PassThru
$ctl.WaitForExit()
Start-Sleep 1
$controlLines = @(Get-Content $winlog | Select-Object -Skip 1)
$windowsObservable = $controlLines.Count -gt 0
if ($windowsObservable) {
  Write-Host "  ok: watcher saw the control console window: $($controlLines -join ' | ')"
} else {
  Write-Host '::warning::No window became visible for a plain console program: this runner has no visible desktop, so the no-window and tray checks prove nothing here'
}
$watchFrom = (Get-Content $winlog).Count

# ---- first launch, with an impatient second double-click ---------------------------

Section 'first launch (fresh unpack) + second double-click while it starts'
$p1 = Launch
Start-Sleep -Milliseconds 300
$p2 = Launch
$launchers = @($p1, $p2)
# One of them waits for the other: it must not exit before the player answers.
$end = (Get-Date).AddSeconds(120)
while (-not ($p1.HasExited -or $p2.HasExited) -and (Get-Date) -lt $end) { Start-Sleep -Milliseconds 200 }
$upWhenExited = Up
$waiter = $launchers | Where-Object HasExited | Select-Object -First 1
Check ($null -ne $waiter) 'one of the two launchers exited'
Check ($waiter.ExitCode -eq 0) "the waiting launcher exited 0 (got $($waiter.ExitCode))"
Check $upWhenExited 'the player was answering when the second launcher gave up its turn'
$main = $launchers | Where-Object { -not $_.HasExited }
Check (@($main).Count -eq 1) 'exactly one launcher keeps running'
Check (@(Get-Process gooseneck-player -ErrorAction SilentlyContinue).Count -eq 1) 'exactly one player'
$ver = Get-Content "$base\running.txt" -Raw
$dir = "$base\$ver"
$bin = "$dir\bin"
Check (Test-Path "$bin\mpv.exe") "unpacked under the non-ASCII profile: $dir"
Check (-not (Test-Path "$base\.unpack-*")) 'no unpack temp dirs left'
$r = Invoke-WebRequest http://127.0.0.1:7777/ -TimeoutSec 10
Check ($r.Content -match '<title>(partiality|Gooseneck)</title>') '/ serves partiality'

# ---- fixtures: three tone tracks known to gooseneck as downloads -------------------

Section 'fixtures'
$fix = "$work\fixture"
New-Item -ItemType Directory -Force $fix | Out-Null
python -c @'
import math, struct, sys, wave
w = wave.open(sys.argv[1], "wb"); w.setnchannels(1); w.setsampwidth(2); w.setframerate(8000)
w.writeframes(b"".join(struct.pack("<h", int(8000 * math.sin(2 * math.pi * 440 * i / 8000))) for i in range(8000 * 90)))
'@ "$fix\tone.wav"
# wav: mpv's encode mode (--o) hangs on the runner, and mpv plays both alike.
$ext = 'wav'
$album = "$prof\Music\gooseneck\Test Ärtist\שלום Album"
New-Item -ItemType Directory -Force $album | Out-Null
$songs = @(
  @{ video_id = 'gnTestTone1'; title = 'שלום'; artist = 'Test Ärtist'; album = 'שלום Album'; file = "$album\01 - שלום [gnTestTone1].$ext" },
  @{ video_id = 'gnTestTone2'; title = 'Ünï tone'; artist = 'Test Ärtist'; album = 'שלום Album'; file = "$album\02 - Ünï tone [gnTestTone2].$ext" },
  @{ video_id = 'gnTestTone3'; title = 'Plain'; artist = 'Test Ärtist'; album = 'שלום Album'; file = "$album\03 - Plain [gnTestTone3].$ext" }
)
$songs | ForEach-Object { Copy-Item "$fix\tone.$ext" $_.file }
$db = "$cfgDir\cache.db"
Check (Test-Path $db) "gooseneck's database is at $db"
python -c @'
import sqlite3, sys, time
db = sqlite3.connect(sys.argv[1], timeout=10)
for vid, path in zip(sys.argv[2::2], sys.argv[3::2]):
    db.execute("INSERT OR REPLACE INTO downloads(video_id,path,size,at) VALUES(?,?,0,?)", (vid, path, int(time.time())))
db.commit()
'@ $db ($songs | ForEach-Object { $_.video_id; $_.file })
$dl = Get-Api downloads
Check (@($dl.tracks).Count -ge 3) "GET /api/downloads lists the seeded tracks"
$wire = $songs | ForEach-Object { @{ video_id = $_.video_id; title = $_.title; artist = $_.artist; album = $_.album } }

# ---- playback over the named pipe -----------------------------------------------

Section 'playback: gooseneck -> mpv over \\.\pipe\gooseneck-mpv'
$res = Post-Api play @{ songs = @($wire) }
Check ($res.queued -eq 3) 'POST /api/play queued 3'
Wait-Until { (Get-Process mpv -ErrorAction SilentlyContinue).Path -like "$bin\*" } 15 'mpv started from the unpacked folder'
Wait-Until { $n = Now; $n.running -and -not $n.idle -and $n.video_id -eq 'gnTestTone1' } 15 'now playing gnTestTone1'
$a = (Now).position; Start-Sleep 2; $b = (Now).position
Check ($b -gt $a + 1) "position advances while playing ($a -> $b)"
$n = Now
Check ($n.duration -gt 80) "duration read from the file ($($n.duration)s)"
Check ($n.track.title -eq 'שלום') "track metadata round-trips non-ASCII ($($n.track.title))"

Post-Api control/pause | Out-Null
Wait-Until { (Now).paused } 5 'pause -> paused=true'
$a = (Now).position; Start-Sleep 1.5; $b = (Now).position
Check ([math]::Abs($b - $a) -lt 0.2) "position holds while paused ($a -> $b)"

# SSE: the next "now" event carries the paused state
$hc = [Net.Http.HttpClient]::new(); $hc.Timeout = [TimeSpan]::FromSeconds(30)
$resp = $hc.GetAsync("$api/events", [Net.Http.HttpCompletionOption]::ResponseHeadersRead).Result
$rd = [IO.StreamReader]::new($resp.Content.ReadAsStreamAsync().Result)
$sse = $false; $end = (Get-Date).AddSeconds(10)
while (-not $sse -and (Get-Date) -lt $end) {
  $line = $rd.ReadLine()
  if ($line -match '^data: .*"paused":true.*gnTestTone1') { $sse = $true }
}
$hc.Dispose()
Check $sse 'GET /api/events streams the paused state'

Post-Api control/resume | Out-Null
Wait-Until { -not (Now).paused } 5 'resume -> paused=false'
Post-Api seek @{ sec = 60; absolute = $true } | Out-Null
Wait-Until { (Now).position -ge 59 } 5 'seek to 60s'
Post-Api seek @{ sec = -30; absolute = $false } | Out-Null
Wait-Until { $p = (Now).position; $p -ge 29 -and $p -lt 40 } 5 'seek back 30s'
$v = Post-Api volume @{ v = 42; absolute = $true }
Check ($v.volume -eq 42) 'volume -> 42 (reply)'
Wait-Until { (Now).volume -eq 42 } 5 'volume -> 42 (state)'
$q = Queue
Write-Host "  queue: $($q | ConvertTo-Json -Compress -Depth 4)"
Check ($q.Count -eq 3 -and $q[0].current) 'queue has 3, first is current'
Post-Api control/next | Out-Null
Wait-Until { $n = Now; $n.video_id -eq 'gnTestTone2' -and $n.index -eq 1 } 10 'next -> gnTestTone2'
Post-Api control/prev | Out-Null
Wait-Until { (Now).video_id -eq 'gnTestTone1' } 10 'prev -> gnTestTone1'
Post-Api play @{ songs = @($wire[2]); mode = 'append' } | Out-Null
Wait-Until { (Queue).Count -eq 4 } 5 'queue add (append) -> 4'
Post-Api queue/rm/3 | Out-Null
Wait-Until { (Queue).Count -eq 3 } 5 'queue remove -> 3'
Post-Api queue/jump/2 | Out-Null
Wait-Until { (Now).video_id -eq 'gnTestTone3' } 10 'queue jump -> gnTestTone3'
Post-Api repeat @{ mode = 'one' } | Out-Null
Wait-Until { (Now).repeat -eq 'one' } 5 'repeat one'
Post-Api repeat @{ mode = 'off' } | Out-Null

# ---- helpers started for YouTube (blocked on CI, but they must start windowless) ----

Section 'mpv -> yt-dlp (stream) and player -> yt-dlp (download)'
Post-Api play @{ songs = @(@{ video_id = 'jNQXAC9IVRw'; title = 'Me at the zoo' }) } | Out-Null
Wait-Until { (Get-Process yt-dlp -ErrorAction SilentlyContinue).Path -like "$bin\*" } 15 'mpv ran the bundled yt-dlp for a stream'
Start-Sleep 5
Post-Api control/stop | Out-Null
Get-Process yt-dlp -ErrorAction SilentlyContinue | Stop-Process -Force # the stream's, so the next check sees only the download's
Wait-Until { -not (Get-Process yt-dlp -ErrorAction SilentlyContinue) } 10 'stream yt-dlp gone'
Post-Api download @{ songs = @(@{ video_id = 'jNQXAC9IVRw'; title = 'Me at the zoo'; artist = 'jawed' }) } | Out-Null
Wait-Until { Get-Process yt-dlp -ErrorAction SilentlyContinue } 15 'the player ran yt-dlp for a download'
Start-Sleep 5

# ---- yt-dlp's printed path, as gooseneck reads it (UTF-8) -----------------------

Section 'download naming: yt-dlp output path with non-ASCII (generic extractor, local server)'
$http = Start-Process python -ArgumentList '-m', 'http.server', '8765', '--bind', '127.0.0.1', '--directory', $fix -PassThru -WindowStyle Hidden
Wait-Until { (Invoke-WebRequest "http://127.0.0.1:8765/tone.$ext" -Method Head -TimeoutSec 2).StatusCode -eq 200 } 15 'fixture server up'
function Fetch([string[]] $extra, [string] $name, [string] $folder = 'Ärtist שלום\Singles') {
  # same flags as gooseneck's library/download.go fetch()
  $dest = "$prof\Music\gooseneck\$folder\$name"
  $psi = [Diagnostics.ProcessStartInfo]::new("$bin\yt-dlp.exe")
  foreach ($x in @('-f', 'bestaudio[ext=m4a]/bestaudio/best', '--no-playlist', '--newline', '--progress',
      '--progress-template', 'download:GNPROG %(progress._percent_str)s', '--print', 'after_move:filepath',
      '-o', "$dest.%(ext)s") + $extra + @("http://127.0.0.1:8765/tone.$ext")) { $psi.ArgumentList.Add($x) }
  $psi.RedirectStandardOutput = $true; $psi.RedirectStandardError = $true; $psi.UseShellExecute = $false
  $psi.StandardOutputEncoding = [Text.UTF8Encoding]::new($false) # Go reads raw bytes as UTF-8
  $pr = [Diagnostics.Process]::Start($psi)
  $errTask = $pr.StandardError.ReadToEndAsync() # read both pipes at once, or a full one blocks yt-dlp
  $out = $pr.StandardOutput.ReadToEnd(); $err = $errTask.Result; $pr.WaitForExit()
  $printed = ($out -split "`r?`n" | Where-Object { $_ -and $_ -notmatch '^GNPROG' } | Select-Object -Last 1)
  $real = "$dest.$ext"
  Write-Host "  exit=$($pr.ExitCode) printed=[$printed] expected=[$real] exists=$(Test-Path -LiteralPath $real)"
  if ($pr.ExitCode -ne 0) { Write-Host $err }
  return ($pr.ExitCode -eq 0 -and $printed -eq $real -and (Test-Path -LiteralPath $real))
}
$plain = Fetch @() 'Tést שלום [gnTestTone8]'
if ($plain) { Write-Host '  yt-dlp prints UTF-8 without --encoding' }
else { Write-Host '::warning::yt-dlp without --encoding utf-8 prints a path gooseneck cannot read back (non-ASCII mangled)' }
Check (Fetch @('--encoding', 'utf-8') 'Tést שלום [gnTestTone9]') 'with --encoding utf-8 the printed path is the real file'
# gooseneck caps each path part at 120 characters; can yt-dlp write past MAX_PATH (260)?
$long = 'L' * 110
$lp = Fetch @('--encoding', 'utf-8') "01 - $long [gnTestToneL]" "$long\$long"
if (-not $lp) { Write-Host "::warning::yt-dlp cannot write a $(("$prof\Music\gooseneck\$long\$long\01 - $long [gnTestToneL].m4a").Length)-character path" }
Stop-Process $http -Force

# ---- quit while playing -------------------------------------------------------------

Section '--quit while mpv is playing'
Post-Api play @{ songs = @($wire) } | Out-Null
Wait-Until { $n = Now; -not $n.idle -and -not $n.paused -and $n.video_id -eq 'gnTestTone1' } 15 'playing again'
Check (Get-Process mpv -ErrorAction SilentlyContinue) 'mpv is running'
Quit-All

# ---- the launcher's own page, crash recovery, media keys, shortcuts -------------------

Section 'starting page shows within a second or two'
$t0 = Get-Date
$p = Launch
Wait-Until { (Invoke-WebRequest http://127.0.0.1:7778/status -TimeoutSec 1).StatusCode -eq 200 } 10 'launcher page answers'
$pageMs = [int]((Get-Date) - $t0).TotalMilliseconds
Write-Host "  starting page answered after $pageMs ms"
Check ($pageMs -lt 3000) "starting page within 3 s of double-click ($pageMs ms)"
Check ((Invoke-WebRequest http://127.0.0.1:7778/ -TimeoutSec 5).Content -match 'Getting your music ready') 'it says the music is getting ready'
$t1 = Get-Date
Wait-Until { Up } 60 'player up'
Write-Host "  player answered after $([int]((Get-Date) - $t0).TotalMilliseconds) ms (warm start)"
Wait-Until { (Invoke-RestMethod http://127.0.0.1:7778/status -TimeoutSec 5).state -eq 'ready' } 10 'page status flips to ready'

Section 'player crash: the launcher restarts it'
Stop-Process -Name gooseneck-player -Force
Wait-Until { (Log-Has 'stopped by itself') -and (Up) } 60 'player restarted after it was killed'
Check (@(Get-Process gooseneck-player -ErrorAction SilentlyContinue).Count -eq 1) 'exactly one player'
Wait-Until { (Invoke-RestMethod http://127.0.0.1:7778/status -TimeoutSec 5).state -eq 'ready' } 10 'page status ready again'

Section 'keyboard media keys'
Add-Type -Namespace Win -Name Kbd -MemberDefinition '[DllImport("user32.dll")] public static extern void keybd_event(byte vk, byte scan, uint flags, UIntPtr extra);'
function Key([byte] $vk) { [Win.Kbd]::keybd_event($vk, 0, 1, [UIntPtr]::Zero); [Win.Kbd]::keybd_event($vk, 0, 3, [UIntPtr]::Zero) } # extended key down, up
Post-Api play @{ songs = @($wire) } | Out-Null
Wait-Until { $n = Now; -not $n.idle -and -not $n.paused -and $n.video_id -eq 'gnTestTone1' } 15 'playing'
if (Log-Has 'media key') { Get-Content "$base\gooseneck.log" | Select-String 'media key' | Out-Host }
try {
  Key 0xB3; Wait-Until { (Now).paused } 5 'play/pause key pauses'
  Key 0xB3; Wait-Until { -not (Now).paused } 5 'play/pause key plays again'
  Key 0xB0; Wait-Until { (Now).video_id -eq 'gnTestTone2' } 10 'next-track key'
  Key 0xB1; Wait-Until { (Now).video_id -eq 'gnTestTone1' } 10 'previous-track key'
} catch {
  if ($windowsObservable) { throw }
  Write-Host "::warning::media keys not verifiable without a desktop: $_"
}

Section 'Desktop and Start menu shortcuts'
$wsh = New-Object -ComObject WScript.Shell
foreach ($f in [Environment]::GetFolderPath('Desktop', 'Create'), [Environment]::GetFolderPath('Programs', 'Create')) {
  $l = Join-Path $f 'Gooseneck.lnk'
  Wait-Until { Test-Path $l } 20 "shortcut $l"
  $t = $wsh.CreateShortcut($l).TargetPath
  Check ($t -eq $exe) "it opens $exe (got $t)"
}
Quit-All

# ---- windows -------------------------------------------------------------------------

Section 'no visible windows from Gooseneck, the player, mpv, yt-dlp or a console'
$shown = @(Get-Content $winlog | Select-Object -Skip $watchFrom | Where-Object { $_ -notmatch '^#' })
$shown | ForEach-Object { Write-Host "  shown: $_" }
$bad = $shown | Where-Object {
  $f = $_ -split "`t"
  $f[2] -in 'Gooseneck.exe', 'gooseneck-player.exe', 'mpv.exe', 'yt-dlp.exe', 'conhost.exe', 'OpenConsole.exe', 'WindowsTerminal.exe' -or $f[3] -eq 'ConsoleWindowClass'
}
Check (-not $bad) "no window from our processes ($(@($shown).Count) windows shown in total)"

# ---- damaged unpack (antivirus quarantined a file) ------------------------------------

Section 'damaged unpack is repaired'
Remove-Item "$bin\yt-dlp.exe"
$p = Launch
Wait-Until { Up } 60 'player up'
Check (Test-Path "$bin\yt-dlp.exe") 'yt-dlp.exe restored'
Check (Log-Has 'incomplete, unpacking again') 'log says it re-unpacked'
Quit-All

# ---- port 7777 taken by another program --------------------------------------------

Section 'port 7777 taken by something else'
$squat = Start-Process python -ArgumentList '-m', 'http.server', '7777', '--bind', '127.0.0.1' -PassThru -WindowStyle Hidden
Wait-Until { (Invoke-WebRequest http://127.0.0.1:7777/ -TimeoutSec 2).StatusCode -eq 200 } 15 'squatter answering on 7777'
$p = Launch
Check ($p.WaitForExit(60000)) 'launcher gives up instead of hanging'
Check ($p.ExitCode -eq 1) "exit code 1 (got $($p.ExitCode))"
Check (Log-Has 'taken by another program') 'log names the cause'
Check (-not (Ours)) 'nothing of ours left running'
Stop-Process $squat -Force

# ---- offline first launch -------------------------------------------------------------

Section 'offline first launch (no catalog yet)'
Remove-Item "$cfgDir\artists.json" -ErrorAction SilentlyContinue
$env:HTTPS_PROXY = $env:HTTP_PROXY = 'http://127.0.0.1:9' # nothing listens: every internet request fails
$p = Launch
$exited = $p.WaitForExit(120000)
$env:HTTPS_PROXY = $env:HTTP_PROXY = $null
Check $exited 'launcher gives up instead of hanging'
Check ($p.ExitCode -eq 1) "exit code 1 (got $($p.ExitCode))"
Check (Log-Has 'offline\?') 'launcher noticed it is offline (shows the "needs the internet" message)'
Check (-not (Ours)) 'nothing of ours left running'

# ---- upgrade from the released versions ------------------------------------------------

# His data: downloads, play history, listens, track metadata, settings and the
# catalog cache. Row counts of the tables that hold it, plus the files.
function His-Data {
  $t = python -c @'
import sqlite3, sys, json, os
out = {}
for f, tables in (("cache.db", ("plays", "downloads", "track_meta")), ("scrobbles.db", ("listens",))):
    p = os.path.join(sys.argv[1], f)
    if os.path.exists(p):
        db = sqlite3.connect(p, timeout=10)
        for t in tables:
            try: out[f + ":" + t] = db.execute(f'select count(*) from "{t}"').fetchone()[0]
            except sqlite3.Error: pass
print(json.dumps(out))
'@ $cfgDir | ConvertFrom-Json
  @{ tables = $t; config = (Get-Content "$cfgDir\config.toml" -Raw); catalog = (Test-Path "$cfgDir\artists.json")
     music = @(Get-ChildItem "$prof\Music\gooseneck" -Recurse -File | ForEach-Object FullName | Sort-Object) }
}
Add-Content "$cfgDir\config.toml" 'volume = 63' -Encoding utf8NoBOM # a setting of his

foreach ($old in 'v0.1.0', 'v0.2.0', 'v0.2.1') {
  Section "upgrade from ${old}: his data kept, old exe hands off afterwards"
  $od = "$work\old-$old"
  gh release download $old -R lubabs770/gooseneck-app -p Gooseneck.exe -D $od --clobber
  $po = Start-Process "$od\Gooseneck.exe" -PassThru
  Wait-Until { Up } 90 "$old player up"
  $oldVer = $old.TrimStart('v')
  Check (Test-Path "$base\$oldVer") "$old unpacked to $base\$oldVer"
  # the old version mid-song when he starts the new one (old builds may not play on Windows)
  $oldPlaying = $false
  try {
    Post-Api play @{ songs = @($wire) } | Out-Null
    Wait-Until { $n = Now; -not $n.idle -and -not $n.paused } 15 "$old is playing"
    $oldPlaying = $true
  } catch { Write-Host "  ($old does not play here: $_)" }
  $before = His-Data
  Write-Host "  his data: $($before.tables | ConvertTo-Json -Compress), $($before.music.Count) music files, catalog cached: $($before.catalog)"
  Check ($before.music.Count -ge 3 -and $before.tables.'cache.db:plays' -gt 0) 'there is data to keep (downloads, history)'

  $p = Launch
  Wait-Until { (Up) -and ((Get-Content "$base\running.txt" -Raw) -eq $ver) } 90 'new version running'
  Wait-Until { $po.HasExited } 30 "$old launcher gone"
  Wait-Until { -not (Test-Path "$base\$oldVer") } 10 "$old folder removed"
  $players = @(Get-Process gooseneck-player -ErrorAction SilentlyContinue)
  Check ($players.Count -eq 1 -and $players[0].Path -like "$bin\*") 'one player, the new one'
  Check (-not (Get-Process mpv -ErrorAction SilentlyContinue | Where-Object Path -like "$base\$oldVer\*")) "no mpv left from $old$(if ($oldPlaying) { ' (it was playing)' })"

  $after = His-Data
  foreach ($k in $before.tables.PSObject.Properties.Name) {
    Check ($after.tables.$k -ge $before.tables.$k) "$k kept ($($before.tables.$k) -> $($after.tables.$k))"
  }
  Check ($after.config -eq $before.config -and $after.config -match 'volume = 63') 'his settings file is untouched'
  Check ($after.catalog -eq $before.catalog) 'catalog cache kept'
  Check (-not (Compare-Object $before.music $after.music)) "his $($before.music.Count) music files are all still there"
  $dl = Get-Api downloads
  Check (@($dl.tracks | Where-Object { $_.video_id -in 'gnTestTone1', 'gnTestTone2', 'gnTestTone3' }).Count -eq 3) 'the Downloads page still lists his downloads'

  # he double-clicks the old exe still sitting in Downloads
  $again = Start-Process "$od\Gooseneck.exe" -PassThru
  Check ($again.WaitForExit(90000)) "the old $old exe, opened again, steps aside"
  Start-Sleep 2
  Check (-not $p.HasExited) 'the new launcher keeps running'
  Check ((Get-Content "$base\running.txt" -Raw) -eq $ver) 'still the new version'
  Check (Test-Path "$bin\gooseneck-player.exe") "the new version's folder is intact"
  Check (-not (Test-Path "$base\$oldVer")) "$old was not unpacked again"
  Wait-Until { Up } 30 'player answering'
  $players = @(Get-Process gooseneck-player -ErrorAction SilentlyContinue)
  Check ($players.Count -eq 1 -and $players[0].Path -like "$bin\*") 'still one player, the new one'
  Quit-All
}

# ---- self-update ----------------------------------------------------------------------

Section 'self-update: checksum checked, swapped in, taken over on the next start'
$srv = "$work\upd"
New-Item -ItemType Directory -Force $srv | Out-Null
Copy-Item $Next "$srv\Gooseneck.exe"
$nextHash = (Get-FileHash "$srv\Gooseneck.exe" -Algorithm SHA256).Hash.ToLower()
$oldHash = (Get-FileHash $exe -Algorithm SHA256).Hash.ToLower()
Set-Content "$srv\Gooseneck.exe.sha256" "$('0' * 64)  Gooseneck.exe" -NoNewline # wrong on purpose, first
@{ tag_name = 'v99.0.0'; assets = @(
    @{ name = 'Gooseneck.exe'; browser_download_url = 'http://127.0.0.1:8765/Gooseneck.exe' },
    @{ name = 'Gooseneck.exe.sha256'; browser_download_url = 'http://127.0.0.1:8765/Gooseneck.exe.sha256' }) } |
  ConvertTo-Json -Depth 4 | Set-Content "$srv\latest.json"
$web = Start-Process python -ArgumentList '-m', 'http.server', '8765', '--bind', '127.0.0.1', '--directory', $srv -PassThru -WindowStyle Hidden
Wait-Until { (Invoke-WebRequest http://127.0.0.1:8765/latest.json -TimeoutSec 2).StatusCode -eq 200 } 15 'release server up'
$env:GOOSENECK_UPDATE_URL = 'http://127.0.0.1:8765/latest.json'
$p = Launch
Wait-Until { Up } 60 'player up'
Wait-Until { Log-Has 'checksum mismatch' } 120 'an update with the wrong checksum is refused'
Check ((Get-FileHash $exe -Algorithm SHA256).Hash.ToLower() -eq $oldHash) 'the exe is unchanged'
Check (-not (Test-Path "$exe.new")) 'no partial download left'
Quit-All
Set-Content "$srv\Gooseneck.exe.sha256" "$nextHash  Gooseneck.exe"
$p = Launch
# (hashing the exe while it waits would hold it open and block the swap)
Wait-Until { Log-Has 'v99.0.0 is ready' } 120 'log: update ready'
Check ((Get-FileHash $exe -Algorithm SHA256).Hash.ToLower() -eq $nextHash) 'the new exe is swapped in while the old one runs'
Check (Test-Path "$exe.old") 'the running exe was moved aside'
$env:GOOSENECK_UPDATE_URL = $null
$p2 = Launch # his next double-click
Wait-Until { (Up) -and ((Get-Content "$base\running.txt" -Raw) -eq '99.0.0') } 120 'version 99.0.0 running'
Wait-Until { $p.HasExited } 30 'old launcher gone'
Wait-Until { -not (Test-Path "$exe.old") } 30 'the old exe is deleted'
Wait-Until { Log-Has 'first start after updating to 99.0.0' } 30 'log: first start after the update'
Quit-All
Stop-Process $web -Force

# ---- tray icon (normal, non-headless start) ---------------------------------------------

Section 'tray icon'
$env:GOOSENECK_HEADLESS = $null
$p = Launch
Wait-Until { Up } 60 'player up'
$trayOK = $false
foreach ($i in 1..20) {
  & $WinWatch tray $p.Id
  if ($LASTEXITCODE -eq 0) { $trayOK = $true; break }
  Start-Sleep -Milliseconds 500
}
$env:GOOSENECK_HEADLESS = '1'
if ($windowsObservable) { Check $trayOK 'notification-area icon registered (Shell_NotifyIconGetRect)' }
elseif (-not $trayOK) { Write-Host '::warning::tray icon not verifiable: no visible desktop on this runner' }
Quit-All
Get-Process msedge -ErrorAction SilentlyContinue | Stop-Process -Force

$late = @(Get-Content $winlog | Select-Object -Skip $watchFrom | Where-Object { $_ -notmatch '^#' } | Where-Object {
  ($_ -split "`t")[2] -in 'Gooseneck.exe', 'gooseneck-player.exe', 'mpv.exe', 'yt-dlp.exe' })
Check (-not $late) 'no window from our processes in the later phases either (incl. the non-headless start)'
Stop-Process $watcher -Force

# ---- Downloads folder and page agree (gooseneck: reconcile on start / page load) ------

Section 'Downloads page matches the disk: awkward names, a lost record, moved and deleted files'
$mus = "$prof\Music\gooseneck"
$awk = @( # as gooseneck names them: reserved names prefixed, trailing dots trimmed
  @{ id = 'gnAwkward01'; rel = '_Con\_Nul Album\01 - _Aux [gnAwkward01].wav' },
  @{ id = 'gnAwkward02'; rel = 'שלמה Ärtist\אלבום ‏מיוחד\02 - שיר [gnAwkward02].wav' },
  @{ id = 'gnAwkward03'; rel = 'Benny Friedman\Singles\Lev - לב [gnAwkward03].wav' }
)
foreach ($a in $awk) { $f = Join-Path $mus $a.rel; New-Item -ItemType Directory -Force (Split-Path $f) | Out-Null; Copy-Item "$fix\tone.wav" $f }
$part = "$mus\_Con\_Nul Album\04 - Cut [gnAwkward04].wav.part"
Copy-Item "$fix\tone.wav" $part; (Get-Item -LiteralPath $part).LastWriteTime = (Get-Date).AddHours(-2)
$p = Launch
Wait-Until { Up } 60 'player up'
function Listed { @((Get-Api downloads).tracks | ForEach-Object { "$($_.video_id)|$($_.path)" } | Sort-Object) }
function OnDisk { @(Get-ChildItem $mus -Recurse -File | Where-Object Name -match '\[([A-Za-z0-9_-]{11})\]\.\w+$' |
  ForEach-Object { $null = $_.Name -match '\[([A-Za-z0-9_-]{11})\]\.\w+$'; "$($Matches[1])|$($_.FullName)" } | Sort-Object) }
Wait-Until { -not (Compare-Object (Listed) (OnDisk)) } 15 'files with no record (a lost database) are listed again'
Check (-not (Test-Path -LiteralPath $part)) 'an interrupted download left over for hours is cleaned up'
$t = (Get-Api downloads).tracks | Where-Object video_id -eq 'gnAwkward02'
Check ($t.title -eq 'שיר' -and $t.artist -eq 'שלמה Ärtist') "metadata read back from the folders ($($t.title) / $($t.artist))"
# he tidies up: moves one file, deletes another
New-Item -ItemType Directory -Force "$mus\Moved by him" | Out-Null
Move-Item -LiteralPath (Join-Path $mus $awk[2].rel) "$mus\Moved by him\Lev - לב [gnAwkward03].wav"
Remove-Item -LiteralPath "$prof\Music\gooseneck\Test Ärtist\שלום Album\03 - Plain [gnTestTone3].wav"
Wait-Until { -not (Compare-Object (Listed) (OnDisk)) } 20 'the Downloads page and the disk agree after he moved and deleted files'
$l = Listed
Check (-not ($l -match 'gnTestTone3')) 'the deleted song is no longer listed'
Check ((Get-Api "downloads").tracks | Where-Object { $_.video_id -eq 'gnAwkward03' -and $_.path -like '*Moved by him*' }) 'the moved song is found where he put it'
Quit-All

Write-Host "`nALL CHECKS PASSED"
