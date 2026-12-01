<#
.SYNOPSIS
  Shows the board full screen on one or more screens of a video wall: no address bar, no title bar, no
  taskbar. With two or more screens the board continues from one screen to the next (page 1, page 2, ...).

.DESCRIPTION
  Run on the PC that drives the wall, as the user who is signed in there (not as Administrator).

  Windows can only make a window full screen on one monitor, so this opens one Microsoft Edge kiosk window per
  screen. The first screen shows the normal board (&page=1); the next one carries on where the first one ends
  (&page=2), and so on. Each screen starts on a whole row, so the bezel between two screens never cuts a row.

    1. See how Windows numbers the screens (a big number shows on each for 10 seconds):
         powershell -ExecutionPolicy Bypass -File .\Start-WallBoard.ps1 -List
       Screens are numbered by position: left to right along the top row, then the next row. On a wall of
       2 rows x 3 screens the left column is 1 (top) and 4 (bottom).
    2. Start the board, top screen first:
         powershell -ExecutionPolicy Bypass -File .\Start-WallBoard.ps1 -Url https://networkmonitor.example.local/ -Screens 1,4 -Sound
    3. Start it by itself when this user signs in:
         ... same as 2 ... -AddToStartup

  The script keeps running (no window) and checks every 15 s: a board window that was closed or crashed is
  opened again, and one that was moved (e.g. after a screen was switched off and on) is put back.
    -Stop           closes the board windows and stops the checking
    -RemoveFromStartup  stops it starting at sign-in
    -NoWatch        just open the windows and exit

  Each screen gets its own Edge profile under %LOCALAPPDATA%\NetworkMonitorWall, separate from the user's own
  Edge. Sound is allowed without a click (--autoplay-policy); only the first screen chimes (-Sound turns the
  chime on, otherwise the board's own setting applies). The site's certificate must be trusted on this PC:
  a kiosk window cannot click through a certificate warning.
#>
[CmdletBinding(DefaultParameterSetName = 'Run')]
param(
  [Parameter(ParameterSetName = 'Run', Mandatory = $true)][string]$Url,
  # text, split below: with "powershell -File" a 1,4 arrives as the string "1,4", which [int[]] would read as 14
  [Parameter(ParameterSetName = 'Run', Mandatory = $true)][string[]]$Screens,
  [Parameter(ParameterSetName = 'Run')][switch]$Sound,
  [Parameter(ParameterSetName = 'Run')][switch]$NoWatch,
  [Parameter(ParameterSetName = 'Run')][switch]$AddToStartup,
  [Parameter(ParameterSetName = 'List', Mandatory = $true)][switch]$List,
  [Parameter(ParameterSetName = 'Stop', Mandatory = $true)][switch]$Stop,
  [Parameter(ParameterSetName = 'Unstartup', Mandatory = $true)][switch]$RemoveFromStartup,
  [string]$Browser
)
$ErrorActionPreference = 'Stop'
$home_ = Join-Path $env:LOCALAPPDATA 'NetworkMonitorWall'
$pidFile = Join-Path $home_ 'watcher.pid'
$lnk = Join-Path ([Environment]::GetFolderPath('Startup')) 'Network Monitor wall.lnk'

Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class WallWin {
  [DllImport("user32.dll")] public static extern IntPtr SetProcessDpiAwarenessContext(IntPtr v);
  [DllImport("user32.dll")] public static extern bool SetWindowPos(IntPtr h, IntPtr after, int x, int y, int cx, int cy, uint flags);
  [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr h);
  [StructLayout(LayoutKind.Sequential)] public struct RECT { public int L, T, R, B; }
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
  [StructLayout(LayoutKind.Sequential)] public struct POINT { public int X, Y; }
  [DllImport("user32.dll")] public static extern IntPtr MonitorFromPoint(POINT p, uint flags);
  [DllImport("shcore.dll")] public static extern int GetDpiForMonitor(IntPtr mon, int type, out uint dx, out uint dy);
  public static double Scale(int x, int y) {
    POINT p; p.X = x; p.Y = y;
    uint dx, dy;
    try { if (GetDpiForMonitor(MonitorFromPoint(p, 2), 0, out dx, out dy) == 0) return dx / 96.0; } catch { }
    return 1.0;
  }
}
'@
# real pixels on every screen, whatever each screen's scaling (125 %, 150 % ...)
try { [WallWin]::SetProcessDpiAwarenessContext([IntPtr](-4)) | Out-Null } catch { }
Add-Type -AssemblyName System.Windows.Forms, System.Drawing

# screens numbered by position: top row left to right, then the next row (rows = same top edge, within 100 px)
function Get-WallScreens {
  $all = [System.Windows.Forms.Screen]::AllScreens | ForEach-Object { $_.Bounds }
  $sorted = $all | Sort-Object @{ e = { [math]::Round($_.Y / 100) } }, X
  $n = 0
  foreach ($b in $sorted) { $n++; [pscustomobject]@{ Number = $n; X = $b.X; Y = $b.Y; Width = $b.Width; Height = $b.Height } }
}

function Stop-Wall {
  if (Test-Path $pidFile) {
    $w = Get-Content $pidFile -ErrorAction SilentlyContinue
    $p = if ($w -and $w -ne "$PID") { Get-Process -Id $w -ErrorAction SilentlyContinue }
    if ($p -and $p.ProcessName -match '^(powershell|pwsh)$') { Stop-Process -Id $w -Force -ErrorAction SilentlyContinue }
    Remove-Item $pidFile -Force -ErrorAction SilentlyContinue
  }
  Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" | Where-Object { $_.CommandLine -like "*$home_*" } |
    ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
}

if ($List) {
  $scr = @(Get-WallScreens)
  $scr | Format-Table -AutoSize | Out-String | Write-Host
  $forms = foreach ($s in $scr) {
    $f = New-Object System.Windows.Forms.Form
    $f.FormBorderStyle = 'None'; $f.StartPosition = 'Manual'; $f.TopMost = $true; $f.ShowInTaskbar = $false
    $f.BackColor = [System.Drawing.Color]::FromArgb(11, 18, 32)
    $w = [int]($s.Width / 3); $h = [int]($s.Height / 3)
    $f.Bounds = New-Object System.Drawing.Rectangle ([int]($s.X + ($s.Width - $w) / 2)), ([int]($s.Y + ($s.Height - $h) / 2)), $w, $h
    $l = New-Object System.Windows.Forms.Label
    $l.Dock = 'Fill'; $l.TextAlign = 'MiddleCenter'; $l.ForeColor = [System.Drawing.Color]::White
    $l.Font = New-Object System.Drawing.Font 'Segoe UI', ([float]($h / 2.2)), ([System.Drawing.FontStyle]::Bold), ([System.Drawing.GraphicsUnit]::Pixel)
    $l.Text = "$($s.Number)"
    $f.Controls.Add($l); $f.Show(); $f
  }
  $until = (Get-Date).AddSeconds(10)
  while ((Get-Date) -lt $until) { [System.Windows.Forms.Application]::DoEvents(); Start-Sleep -Milliseconds 50 }
  $forms | ForEach-Object { $_.Close() }
  return
}
if ($Stop) { Stop-Wall; Write-Host 'Board windows closed.'; return }
if ($RemoveFromStartup) {
  if (Test-Path $lnk) { Remove-Item $lnk -Force; Write-Host "Removed $lnk" } else { Write-Host 'It was not in Startup.' }
  return
}

# ---------------------------------------------------------------- run
if (-not $Browser) {
  $Browser = @("${env:ProgramFiles(x86)}\Microsoft\Edge\Application\msedge.exe", "$env:ProgramFiles\Microsoft\Edge\Application\msedge.exe") |
    Where-Object { Test-Path $_ } | Select-Object -First 1
  if (-not $Browser) { throw 'Microsoft Edge (msedge.exe) was not found; pass -Browser with its full path.' }
}
$Screens = @($Screens -join ',' -split '[,;\s]+' | Where-Object { $_ })
foreach ($n in $Screens) { if ($n -notmatch '^\d+$') { throw "-Screens takes screen numbers, e.g. -Screens 1,4 (got '$n')." } }
$all = @(Get-WallScreens)
$targets = foreach ($n in ($Screens | ForEach-Object { [int]$_ })) {
  $s = $all | Where-Object Number -eq $n
  if (-not $s) { throw "There is no screen $n. This PC has $($all.Count) screen(s); run with -List to see their numbers." }
  $s
}

function Get-PageUrl([int]$page) {
  $frag = ''; $u = $Url
  $i = $u.IndexOf('#'); if ($i -ge 0) { $frag = $u.Substring($i); $u = $u.Substring(0, $i) }
  $q = @('tv=1', "page=$page")
  if ($Sound -and $page -eq 1) { $q += 'sound=1' }
  $u + $(if ($u.Contains('?')) { '&' } else { '?' }) + ($q -join '&') + $frag
}
function Get-BoardWindow([string]$profileDir) {
  Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" |
    Where-Object { $_.CommandLine -like "*$profileDir*" -and $_.CommandLine -notlike '*--type=*' } |
    ForEach-Object { (Get-Process -Id $_.ProcessId -ErrorAction SilentlyContinue).MainWindowHandle } |
    Where-Object { $_ -and $_ -ne [IntPtr]::Zero -and [WallWin]::IsWindowVisible($_) } | Select-Object -First 1
}
function Test-Placed($hwnd, $s) {
  $r = New-Object WallWin+RECT
  [WallWin]::GetWindowRect($hwnd, [ref]$r) | Out-Null
  $r.L -eq $s.X -and $r.T -eq $s.Y -and ($r.R - $r.L) -eq $s.Width -and ($r.B - $r.T) -eq $s.Height
}
function Set-Placed($hwnd, $s) {
  # SWP_NOZORDER | SWP_NOACTIVATE | SWP_SHOWWINDOW: the kiosk window keeps itself full screen on that monitor
  [WallWin]::SetWindowPos($hwnd, [IntPtr]::Zero, $s.X, $s.Y, $s.Width, $s.Height, 0x0004 -bor 0x0010 -bor 0x0040) | Out-Null
}
function Start-Screen([int]$page, $s) {
  $profileDir = Join-Path $home_ "screen$($s.Number)"
  New-Item -ItemType Directory -Force $profileDir | Out-Null
  # open it in the middle of its screen (Edge takes positions in scaled pixels); kiosk then fills that screen
  $k = [WallWin]::Scale($s.X + [int]($s.Width / 2), $s.Y + [int]($s.Height / 2))
  $cx = [int](($s.X + $s.Width / 2 - 400) / $k); $cy = [int](($s.Y + $s.Height / 2 - 300) / $k)
  $args_ = @(
    '--kiosk', ('"' + (Get-PageUrl $page) + '"'), '--edge-kiosk-type=fullscreen',
    ('--user-data-dir="' + $profileDir + '"'), "--window-position=$cx,$cy", '--window-size=800,600',
    '--no-first-run', '--no-default-browser-check', '--autoplay-policy=no-user-gesture-required',
    '--hide-crash-restore-bubble', '--disable-session-crashed-bubble'
  )
  Start-Process -FilePath $Browser -ArgumentList $args_ | Out-Null
  $hwnd = $null
  for ($i = 0; $i -lt 60 -and -not $hwnd; $i++) { Start-Sleep -Milliseconds 500; $hwnd = Get-BoardWindow $profileDir }
  if (-not $hwnd) { Write-Warning "Screen $($s.Number): the Edge window did not appear."; return }
  Start-Sleep -Seconds 2
  if (-not (Test-Placed $hwnd $s)) { Set-Placed $hwnd $s; Start-Sleep -Seconds 1 }
  if (Test-Placed $hwnd $s) { Write-Host "Screen $($s.Number): page $page" }
  else { Write-Warning "Screen $($s.Number): the window would not move onto that screen." }
}

if ($AddToStartup) {
  $sh = New-Object -ComObject WScript.Shell
  $l = $sh.CreateShortcut($lnk)
  $l.TargetPath = (Get-Command powershell.exe).Source
  $a = "-NoProfile -WindowStyle Hidden -ExecutionPolicy Bypass -File `"$PSCommandPath`" -Url `"$Url`" -Screens $($Screens -join ',')"
  if ($Sound) { $a += ' -Sound' }
  if ($Browser) { $a += " -Browser `"$Browser`"" }
  $l.Arguments = $a
  $l.WorkingDirectory = Split-Path $PSCommandPath
  $l.Description = 'Shows the Network Monitor board on the video wall'
  $l.Save()
  Write-Host "Added to Startup: $lnk"
}

Stop-Wall                                   # a fresh start: close an earlier board and its watcher
New-Item -ItemType Directory -Force $home_ | Out-Null
$page = 0
foreach ($s in $targets) { $page++; Start-Screen $page $s }
if ($NoWatch) { return }

# keep it up: reopen a closed or crashed window, put back a moved one
Set-Content -Path $pidFile -Value $PID
Write-Host 'Watching the board windows (stop with -Stop).'
while ($true) {
  Start-Sleep -Seconds 15
  if ((Get-Content $pidFile -ErrorAction SilentlyContinue) -ne "$PID") { break }   # another start took over
  $now = @([System.Windows.Forms.Screen]::AllScreens | ForEach-Object { $_.Bounds })
  $page = 0
  foreach ($s in $targets) {
    $page++
    # the screen as it was at the start (numbers shift while a screen is switched off; wait for it to come back)
    if (-not ($now | Where-Object { $_.X -eq $s.X -and $_.Y -eq $s.Y -and $_.Width -eq $s.Width -and $_.Height -eq $s.Height })) { continue }
    $hwnd = Get-BoardWindow (Join-Path $home_ "screen$($s.Number)")
    if (-not $hwnd) { Start-Screen $page $s }
    elseif (-not (Test-Placed $hwnd $s)) { Set-Placed $hwnd $s }
  }
}
