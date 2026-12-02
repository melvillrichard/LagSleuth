LagSleuth 1.8 - multi-host ping monitor
=======================================

Runs on any Windows 10 / 11 or Windows Server 2016+ machine.
No install, no Python, no admin rights needed (except to install it as a service).

QUICK START
  1. Copy this folder anywhere (desktop, USB stick, a server share copied locally).
  2. Double-click LagSleuth.exe.
     It opens the board in your browser at https://localhost:5055.
     The first time, the browser warns about the certificate: see HTTPS below.
  3. Edit targets > add the hosts / IPs to watch, with a label and a group.
  Keep the black console window open while monitoring. Closing it stops LagSleuth.
  To keep it running on a server without anyone logged on, see SERVER INSTALL.

THE BOARD (https://<server>:5055/)
  One row per target: status, label, IP and group, the latest reply, its
  learned normal, the average / max / packet loss over the window, and a
  latency graph. Green = fine, red = needs attention, at every level: the bar
  across the top of the page, the "All OK" / "needs attention" badge, each
  group's dot, each row's edge and its graph line.
  - Window: 5m, 10m, 30m (default), 1h, 3h, 6h or 24h. Remembered per browser;
    #span=3600 in the address picks it for a bookmark or wall screen.
  - Dark / Light / Auto (follow Windows) with the button in the header,
    remembered per browser; ?theme=dark in the address forces it. Dark is the
    default.
  - LEARNED NORMAL: every target learns its own normal from its last 24 hours
    (normal_learn_hours), so 30 ms can be fine for one target and a problem
    for another. The Normal column shows the usual reply time and the level
    it counts as out of normal ("alert > 25"):
      out of normal above  p95 x 1.5  or  median + 10 ms, whichever is higher
    (normal_spread, deviation_min_delta_ms). A LAN host at 0.5 ms is out of
    normal above ~11 ms; an internet host at 15 ms above ~25 ms. Short stalls
    don't teach it that stalls are normal; a lasting change (new route) becomes
    the new normal over some hours. It is re-learned every 10 minutes and
    needs 30 minutes of history first ("learning" until then). Alert ms in
    Edit targets sets a fixed limit instead, when it is lower.
  - Raising a target's alert level (admin): for a link that is a little slower
    in office hours and shouldn't alert for it. Signed in, click the target's
    Normal figure: a slider (or the ms box next to it) adds 0-300 ms to its
    learned alert level, e.g. learned 11 ms + 40 ms = alerts above 51 ms.
    While you drag, that row's graph is redrawn at the new level (red turns
    green where it no longer goes over) and the panel shows how much of the
    window was red, and how many spikes went over the line, before and at the
    new level. Save keeps it for that target (headroom_ms in config.json);
    "Back to learned" sets 0. The last 10 minutes are re-judged at once, so an
    alert that only the old level caused clears straight away. Rows with a
    raised level show "+40ms" next to "alert >". Lost pings still count
    whatever the level.
  - A target jumps to NEEDS ATTENTION (and turns red, and chimes) only for a
    problem that lasts or keeps coming back - short blips are ignored:
      Down       no reply at all for 30 seconds (alert_after_s)
      Alert      out of normal continuously for 30 seconds (alert_after_s).
                 "Out of normal" = at least 3 of the last 10 pings slow or lost
                 (alert_pings / alert_of_last), so one good ping in the middle of
                 a bad spell doesn't restart the 30 seconds.
                 Or FLAPPING: more than 5 separate breaches (flap_breaches) in
                 10 minutes (flap_window_s). A breach is a burst of at least 2
                 slow or lost pings (breach_min_pings); one stray slow ping never
                 counts. The row says which: "out of normal for 45 s",
                 "no reply for 2 min" or "flapping: 6 spikes in 10 min".
      Recovered  was Down or Alert within the last 5 minutes (board_sticky_s)
    Before 30 seconds the graph already shows the slow pings in red; only the
    row's status waits. Optional extra trigger: board_loss_pct (off = 0) turns
    a target red when that % of pings in the last 5 minutes were lost.
    Everything else is listed by group, in the order set in Edit targets.
  - Graph: green line = average reply time, turning red wherever it goes above
    the dotted amber alert level. Nothing on the board is red unless something
    actually went over: earlier problems in the window show as amber numbers
    (Avg / Max / Loss), "Recovered" targets are amber.
    Pale green band = its usual range, grey band = fastest..slowest reply in
    each moment, red dot = a slow burst hidden in the average, red column =
    lost pings (solid when nothing came back), hatched "no data" = LagSleuth
    recorded nothing then (stopped, restarting). Hover for the exact values.
    "Per row" scales each graph to its own target; "Shared" uses one ms scale.
  - Click a row for the detailed dashboard (/investigate): distribution, time
    pattern, incidents across hosts, event logs, report.

TV / VIDEO WALL
  Open the board full screen on the wall PC with TV mode:
    https://<server>:5055/?tv=1#span=1800
  (or press the TV mode button; Esc leaves it). TV mode:
  - hides the controls and shows a large clock, "updated Ns ago", and the window
  - one row per target in a single column, with text sized to the screen
    (about 18 px on a 1080p TV, larger on 4K) - no need to zoom the browser.
    Problems are at the top in Needs attention; healthy targets further down
    may run off the bottom of the screen, which is fine.
    &cols=2 or &cols=3 in the address splits the groups into columns instead
    (Needs attention stays full width).
  - hides the mouse pointer after 3 seconds, keeps the screen awake, and
    reloads itself when LagSleuth is upgraded on the server
  - goes red across the top and shows "Not updating" if it loses the server
  Add &theme=dark or &theme=light to fix the theme for that screen. Use the
  browser's own full-screen / kiosk mode (e.g. Edge or Chrome with --kiosk).

  One board over two or more screens (e.g. two screens of a video wall, one
  above the other): Windows makes a window full screen on one monitor only, so
  use one window per screen. &page=1 is the normal board, &page=2 carries on
  where page 1 ends, and so on; each screen starts on a whole row, so the bezel
  never cuts through a row. Only page 1 chimes. Start-WallBoard.ps1 (in deploy\)
  does all of it on the wall PC - Edge kiosk windows, no address bar or taskbar,
  reopened if closed, started at sign-in. Run it as the signed-in user:
    powershell -ExecutionPolicy Bypass -File .\Start-WallBoard.ps1 -List
      (shows each screen's number: top row left to right, then the next row)
    powershell -ExecutionPolicy Bypass -File .\Start-WallBoard.ps1 -Url https://<server>/ -Screens 1,4 -Sound -AddToStartup
      (screen 1 shows page 1, screen 4 page 2; -AddToStartup starts it at sign-in)
    powershell -ExecutionPolicy Bypass -File .\Start-WallBoard.ps1 -Stop
      (closes the board windows)
  The site's certificate must be trusted on the wall PC: a kiosk window cannot
  click through a certificate warning.

ALERT SOUND
  A short, quiet two-note chime (about a third of a second) when a target newly
  goes red (Alert or Down). It doesn't sound when the page loads, for
  "Recovered", or again while a target stays red, and at most once every 10
  seconds however many go red together.
  - Turn it on with the 🔔 Sound button in the header; each browser remembers
    it. &sound=1 / &sound=0 in the address sets it for that screen.
  - Browsers only allow sound once the page has been clicked. If sound is on but
    not allowed yet, a "Click once to allow sound" chip shows in the header.
    It disappears as soon as sound works. After the first time on a screen it
    only comes back (as a small muted-speaker icon) if the browser blocks sound
    again, e.g. after a restart.
  - For an unattended wall PC, start the browser so it may play sound without a
    click (one line):
      "C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe" --kiosk
        "https://<server>/?tv=1&sound=1" --edge-kiosk-type=fullscreen
        --autoplay-policy=no-user-gesture-required
    (close every other Edge window first: the options only apply to a fresh
    start. Chrome takes the same --kiosk and --autoplay-policy options.)
  - Anyone who can open the page can view it. Changes need the admin sign-in.

ADMIN PASSWORD
  Set it on the server (as Administrator if LagSleuth is in a protected folder):
    LagSleuth.exe -set-admin-password            (user name "admin")
    LagSleuth.exe -set-admin-password -admin-user netops
  Only a salted PBKDF2 hash goes into config.json. Run it again to change the
  password; a running LagSleuth picks the new one up straight away and signs
  everyone out. Until a password is set, targets can be edited only in a
  browser on the server itself. 10 wrong passwords from one PC lock it out
  for 5 minutes. Every change is logged in data\audit.log.

COMPANY LOGO AND TITLE
  Put your logo next to config.json as logo.png (or logo.svg), e.g.
  D:\LagSleuth\logo.png. A logo made for dark backgrounds (white text) suits the
  board. It shows top left on the board and in TV mode; no restart needed, just
  reload the page.
  Title: sign in on the board > Edit targets > Board title > Save title. The
  title replaces the name LagSleuth everywhere people see it: board, TV mode,
  dashboard, report, browser tab titles, tooltips and downloaded file names
  (network_monitor_samples.csv). New self-signed certificates and a new
  -install (services.msc display name) use it too.
  It is stored in config.json as "board_title"; editing that by hand also works
  and is picked up on the next page load, no restart needed.
  The exe itself keeps its file name; you may rename it (e.g. NetworkMonitor.exe)
  before running -install, and the hints on the board follow the new name.
  If config.json is edited by hand and has a mistake (a missing comma or
  quote), it is NOT loaded and NOT overwritten: the board shows a red banner
  with the line number, and changes are refused until it is fixed and the
  service restarted.

EDIT TARGETS (signed in as admin)
  Add hosts with a label (e.g. "Head office firewall") and a group
  (e.g. "Offices"). Edit labels / groups inline, drag rows to reorder, Remove to
  stop monitoring (history is kept until it ages out).
  Alert ms (optional): any reply at or above it counts as a problem, whatever
  the target's normal is. Blank = judged against its own normal.
  Server (tick box): only for Windows servers you also want CPU, disk, busiest
  processes and event logs from (Investigate page). Leave it off for
  switches, firewalls, routers, DNS and anything outside: each ticked server
  keeps a remote performance-counter connection open, which is what used to
  make LagSleuth large with many targets. Pinging works the same either way.
  Bulk import, one per line (comma or tab separated):
    host, label, group, alert ms
    203.0.113.1, Core router, Datacentre
    198.51.100.7, Branch office router, Offices, 50

HTTPS
  New installs serve HTTPS. On first start LagSleuth makes a self-signed
  certificate for this machine's names and IPs (tls-cert.pem / tls-key.pem in the
  data folder), so browsers warn once. Either click through, import
  tls-cert.pem into "Trusted Root Certification Authorities" on the PCs that use
  the board (or push it by group policy), or use a certificate from your own CA:
    "cert_file": "D:\\LagSleuth\\board.pem", "key_file": "D:\\LagSleuth\\board.key"
  (PEM files; restart the service after changing them). Delete the two
  tls-*.pem files to make a new self-signed one.
  "http_redirect_port": 80 also answers on http:// and redirects to https://.
  Configs from before 1.7 stay on plain HTTP until you set "tls": true.

SERVER INSTALL (Windows service)
  1. Copy LagSleuth.exe to its own folder, e.g. D:\LagSleuth. Any drive or
     folder works: config.json, data\, the HTTPS certificate, logo and log are
     all kept next to the exe, and the service is registered with that path.
     Install it where it will stay; to move it later, -uninstall, move the
     whole folder, then -install again from the new place.
  2. Close LagSleuth if it is running in a console window (Ctrl+C): the
     service and a console copy must not run at the same time.
  3. In an Administrator command prompt:
       D:\LagSleuth\LagSleuth.exe -install
     or, if something else on the server already uses port 5055, and with the
     board title set at the same time:
       D:\LagSleuth\LagSleuth.exe -install -port 8095 -title "Network Monitor"
     It refuses a port that is already in use. -port and -title are saved in
     config.json ("port", "board_title"), so the service keeps using them, and
     services.msc lists the service under the title.
     This asks for the admin password if none is set, registers the
     "LagSleuth" service (Local System, automatic delayed start, restarts if it
     stops unexpectedly), opens the port in Windows Firewall and starts it.
  4. Browse to https://<server>:<port> and add the targets.
  To change the port later: sc stop LagSleuth, edit "port" in config.json, then
  run -uninstall and -install again so the firewall rule follows it.
  Service log: D:\LagSleuth\lagsleuth.log.
  Stop / start: services.msc, or  sc stop LagSleuth  /  sc start LagSleuth
  Remove:        D:\LagSleuth\LagSleuth.exe -uninstall   (keeps config + data)
  To upgrade: sc stop LagSleuth, replace the exe, sc start LagSleuth.
  Credentials for event logs (below) can't be entered while it runs as a
  service unless you open the board on the server itself at https://localhost:5055.

OFFICE NETWORK: https://networkmonitor.<domain>
  To give it its own address like other IIS sites on the server (no port
  number), with IIS on the same server:
  1. IIS needs two free Microsoft add-ons: URL Rewrite 2.1 and Application
     Request Routing 3.0. Add -InstallAddOns in step 2 to have the script
     download them from download.microsoft.com, check they are signed by
     Microsoft and install them; or install them yourself from iis.net first.
  2. In an Administrator PowerShell on the server:
       powershell -ExecutionPolicy Bypass -File D:\LagSleuth\Add-IISSite.ps1 -InstallAddOns
     (Add-IISSite.ps1 is in the release zip next to the exe; deploy\ in source.)
     It asks for the address (default networkmonitor.<domain>), then:
     - turns on LagSleuth's proxy port: plain HTTP on 127.0.0.1:8096 only,
       which nothing else on the network can reach (-ProxyPort to change)
     - makes the IIS site and app pool (named after the board title) with a
       rule that sends http to https and forwards everything to LagSleuth
     - makes a certificate for the address, binds it, and saves it as
       D:\LagSleuth\networkmonitor.cer
     - opens 80/443 for the Domain and Private networks, and checks the site
  3. Add a DNS record: networkmonitor.<domain> -> the server.
  4. Make the PCs that use it trust networkmonitor.cer, so browsers show it as
     secure: push it with Intune / group policy as a Trusted Root certificate,
     or for a few PCs add it by hand, in an Administrator PowerShell on each:
       Import-Certificate -FilePath .\networkmonitor.cer -CertStoreLocation Cert:\LocalMachine\Root
     then close and reopen the browser. Check the thumbprint matches the one
     on the server first (Get-PfxCertificate .\networkmonitor.cer).
  Everyone through IIS counts as an office PC: they can view, and changes
  still need the admin sign-in. The old https://<server>:8095 address keeps
  working. To undo: Add-IISSite.ps1 -Remove.

WHICH EXE?
  LagSleuth.exe                      normal 64-bit Windows (almost every PC/server)
  other-builds\LagSleuth-32bit.exe   old 32-bit Windows 10
  other-builds\LagSleuth-ARM64.exe   ARM laptops (Surface Pro X / Snapdragon)

FIRST RUN PROMPTS
  - "Windows protected your PC" (SmartScreen): the exe isn't code-signed.
    Click More info > Run anyway.
  - Windows Firewall may ask to allow network access. This only matters if you
    want to open the dashboard from another PC (https://<this-pc>:5055).
    To keep it local only, set "host": "127.0.0.1" in config.json.

WHERE THINGS ARE SAVED
  config.json and a data\ folder are created next to LagSleuth.exe.
  If that folder is read-only (e.g. Program Files), they go to
  %LOCALAPPDATA%\LagSleuth instead. The console window shows which.
  Everything is kept for 3 months (retention_days, 90) and then deleted by
  itself: ping history, the deviation and incident lists, event logs read for
  incidents, the audit log. Server metrics and processes are kept 7 days
  (metrics_retention_days). The service log lagsleuth.log moves to
  lagsleuth.log.1 at 10 MB, so the two never pass ~20 MB.
  Rough disk use: about 1.1 MB per target per day of ping history, so
  100 targets x 90 days is about 10 GB.

MEMORY
  Ping history is written straight to the data folder; only the last 10
  minutes per target are kept in memory, and the board reads graphs from disk.
  memory_limit_mb (default 300) is a soft cap: near it LagSleuth frees memory
  harder, and it hands unused memory back to Windows every hour. 300 targets
  use about 75 MB. Live figures: https://<server>:<port>/api/diag ("memory").

COMMAND LINE OPTIONS
  LagSleuth.exe -port 8080         use a different port
  LagSleuth.exe -no-browser        don't open the browser (e.g. when started at logon)
  LagSleuth.exe -data D:\pingdata  keep config + data somewhere else
  LagSleuth.exe -set-admin-password   set the admin password, then exit
  LagSleuth.exe -install / -uninstall  add / remove the Windows service
  LagSleuth.exe -title "Network Monitor"  set the board title (saved)

  To start it automatically at logon, put a shortcut to
  "LagSleuth.exe -no-browser" in shell:startup.

PING GRAPH: PAUSE AND HISTORY
  The graph runs live by default (green LIVE badge).
  - Pause (or Space) freezes it, ready for screenshots.
    "Back to live" (or Space again) resumes.
  - Drag the graph left/right to scroll back through history. Use the mouse
    wheel to zoom from 30 seconds out to 30 days.
  - Use the dropdown for a set width (2 min to 7 days), and the arrows / arrow
    keys to step back and forward.
  - Type a date and time and press Go to jump straight to that moment.
  - With "All targets", click a host in the legend under the graph to show
    only that host; click it again to show all hosts. Ctrl+click (or
    Shift+click) adds or removes a single host. Your choice is remembered.
  - Click any row in "Deviations from normal", or any heatmap cell, to jump
    the graph to that event, ping by ping.
  - Long periods show each point as the worst ping in that slice of time,
    so short spikes are never averaged away. Zoom in to see every ping.
  - "Copy image" puts the graph on the clipboard (with host + time range in
    the title) for pasting into Teams or email. "Save PNG" saves it as a file.

TIME PATTERN (e.g. "high ping every hour on the hour")
  The Time pattern panel stacks every hour on top of each other:
  - A finding at the top, e.g. "High ping recurs at :00-:01 past the hour.
    It was seen in 22 of 25 hours..."
    A minute is flagged when its deviation rate is at least 3x the overall rate
    (and at least 5%), AND it recurs in at least 40% of the hours (minimum 3).
    It needs 4+ hours of data, so use the 24h or 7d window.
  - By-minute bar chart: deviation % (or typical peak / average ms) for
    minutes :00-:59. Flagged minutes are orange.
  - Heatmap: one row per clock hour, one cell per minute, coloured by the
    worst ping in that minute (red = a timeout). An hourly problem shows as
    a vertical stripe. Hover a cell for its details.
  The printable Report includes the finding and the by-minute chart for every host.

INCIDENTS ACROSS HOSTS
  When several hosts go slow at the same moment, the Incidents panel shows it
  as one row: when it started, how long it lasted, which hosts were hit (worst
  first, with peak ms) and which hosts stayed normal.
  - Slow spells that start within incident_window_s (default 10 s) of each
    other, or while an incident is still in progress, are grouped together.
  - "Onset spread" is the time between the first and last host going slow:
    near 0 s means they all stalled at once.
  - A finding at the top spots incidents that recur at the same minute of the
    hour, e.g. "Incidents hitting several hosts start at :00 past the hour:
    seen in 5 of 5 hours". It needs 4+ hours of data.
  - "2+ hosts" hides single-host blips. Click a row to see all targets on the
    graph at that moment. Export CSV is ready to attach to a ticket.

SERVER METRICS (CPU, MEMORY, DISK)
  LagSleuth reads Windows performance counters every second from this PC and
  from every monitored host with a private address, and shows them live:
  - On each host card: CPU, disk latency and free memory right now.
  - In the Server metrics panel: one collapsible graph per metric, on the
    same timeline as the ping graph (pause, drag, zoom and jumping to an
    incident move them too; hiding a host in the legend hides it here too).
    Disk latency, CPU and CPU stolen are open by default; click a title to
    open or close a graph. The dashed line is this PC.
  - Metrics: CPU %, CPU queue, CPU stolen (VMware: time the host made the VM
    wait), memory available / committed / paging / ballooned (VMware), disk
    read and write latency, disk queue and disk I/O.
  - Each incident lists the worst disk latency, CPU and CPU stolen time of
    every affected host during the incident (hover for a per-host breakdown).
  - "Sample every" (1 s to 60 s) changes the interval immediately and saves it.
  - Reading a remote server uses the Windows account LagSleuth runs as. On
    each server that account must be in "Performance Monitor Users" (or an
    admin), the Remote Registry service must be running and the "File and
    Printer Sharing" firewall rule allowed. Servers without access show
    "no access" and are retried every minute.
  - Metrics are kept for metrics_retention_days (default 7): about 4.5 MB per
    host per day at 1-second sampling.
  Every panel below the targets can be collapsed with the arrow by its title.

SHOWING ONLY SOME SERVERS
  Each host card has a tick box. Untick a host to hide it from the ping graph
  (All targets), the server metric graphs and their legends. Ctrl+click a tick
  box to show only that host; "show all hosts" in the Server metrics panel
  brings them all back. Clicking a host in any legend does the same as in the
  ping graph legend. Your choice is remembered in the browser.

TOP PROCESSES (WHAT IS USING THE CPU)
  Every 5 seconds (process_interval_seconds) LagSleuth also records the 10
  busiest processes on each machine, with CPU as a share of the whole machine
  (like Task Manager) and private memory.
  - Host cards show the busiest processes right now ("top: sqlservr 22%").
  - The Top processes panel shows, for the machine picked at the top right
    (default: the selected card), a CPU graph of the busiest processes over
    the ping graph's time window, and a table: peak CPU, average CPU, peak
    memory and how often it was among the 10 busiest.
  - Each incident shows the busiest process during it, and the event log
    panel and the report list the top 3 per host.
  Uses the same access as the server metrics. Kept as long as the metrics.

REPORT AND PDF
  Report opens a printable page for the stats window (or, if the graph is
  paused, exactly the period shown on the graph). Pick a period or a custom
  From / To range at the top, and use the Targets list to report on one host
  or a few (hosts unticked on the dashboard are left out already). It
  contains: summary, ping graph for the period, server metric graphs,
  incidents with per-host disk / CPU figures and event log counts, then one
  section per host. "Export PDF" opens the print
  dialog: choose "Save as PDF" or "Microsoft Print to PDF" (A4 landscape).

EVENT LOGS AROUND INCIDENTS
  After an incident, LagSleuth reads the Windows event logs from this PC and
  from every affected host, from 3 minutes before the incident started to 3
  minutes after it ended, and collects them once that time has passed. Change
  the window with "event_log_before_s" and "event_log_after_s" in config.json
  (seconds). Click "Event logs" on the incident row to see them, grouped by
  host, with the time relative to the incident start.
  - Collected: Critical, Error and Warning events from System and Application,
    plus events that often explain a stall: clock changes, shadow copies /
    backups (VSS, volsnap, VMware Tools), scheduled tasks starting, Windows
    Update, Storport and Time-Service.
  - If Sysmon is installed, every program that started in that window, with
    the program that launched it and its command line. This names short
    scripts and scans that finish before a process sample can see them.
  - Short single-host blips are not collected automatically; use "Collect".
  - Public addresses (e.g. 8.8.8.8) are skipped.
  - Reading a remote server's logs uses the Windows account LagSleuth runs as.
    On each server, that account must be in the "Event Log Readers" group (or
    be an admin) and the "Remote Event Log Management" firewall rule must be
    enabled. Servers without access show "no access" and are retried after
    30 minutes or when you click "Collect again".
  - Some logs (e.g. Storport) can only be read by an admin; they are listed as
    "not readable" and the rest are still collected.
  - Set "event_logs": false in config.json to turn this off.

CREDENTIALS FOR A SERVER (MEMORY ONLY)
  For a server you can ping but not read, click the key button in the top
  bar (or "credentials" next to "no access") and enter a user name
  (DOMAIN\user, SERVER\user or user@domain) and password. They are used for
  that server's event logs and metrics.
  - One login, many servers: tick every server it is for and enter it once.
    A saved login appears under Login as "(saved)": pick it, tick more
    servers and save, with no need to type the password again.
  - Never stored: not in config.json, the data folder, Windows Credential
    Manager or any log. Closing LagSleuth wipes them.
  - The password is kept encrypted in memory, is never shown again and never
    appears on a command line.
  - Can only be entered on the PC running LagSleuth, at http://localhost:5055.

MONITOR SELF-CHECK
  The badge in the header checks that LagSleuth itself kept running on time.
  If the LagSleuth machine is paused for more than 250 ms (busy, frozen VM,
  sleep), the badge turns amber ("Monitor paused 2x") and any incident at that
  moment is marked "paused". Pings then may look slow because of the
  monitoring machine rather than the network.

UPGRADING
  Replace LagSleuth.exe with the new one. config.json and the data folder are
  kept, so existing history and events carry over.

HOW "NORMAL" AND "DEVIATION" WORK
  Normal    = the median of each host's last 300 successful pings (~5 minutes).
  Deviation = a timeout, OR a ping slower than 3x normal AND at least 10 ms above it.
              (A 3 ms host isn't flagged at 5 ms, but is flagged at 14 ms.)
  Optional  "high_ms": e.g. 100 means anything >= 100 ms always counts.
  An event opens on the first deviating ping and closes after 5 normal pings in a row.

config.json SETTINGS (edit, then restart LagSleuth)
  targets                  hosts to ping (also editable in the dashboard)
  interval_seconds         1      gap between pings per host
  timeout_ms               1000
  baseline_window          300    samples used to work out "normal"
  deviation_factor         3
  deviation_min_delta_ms   10
  high_ms                  0      0 = off
  event_close_after        5
  retention_days           90     days of history kept (3 months); older is deleted
  memory_limit_mb          300    soft memory cap
  alert_after_s            30     Down / Alert only once a problem lasts this long
  flap_breaches            5      Alert when MORE than this many breaches...
  flap_window_s            600    ...happen within this many seconds (flapping)
  breach_min_pings         2      a breach = this many slow / lost pings in a burst
  board_loss_pct           0      extra trigger: % lost in 5 min (0 = off)
  metrics_auto             false  true = read metrics from every private-IP target
                                  (the original behaviour; off for the board, where
                                  only targets ticked "Server" are read)
  proxy_port               0      plain HTTP on 127.0.0.1 for IIS (Add-IISSite.ps1)
  range_buckets_ms         bucket edges for the "Ranges" pie view
  incident_window_s        10     slow spells starting this close together form one incident
  event_logs               true   collect Windows event logs around incidents
  metrics                  true   read CPU / memory / disk counters from the hosts
  metrics_interval_seconds 1      how often (also changeable on the dashboard)
  metrics_retention_days   7      older metric and process files are deleted
  process_interval_seconds 5      how often the busiest processes are recorded
  host / port              0.0.0.0 / 5055
  open_browser             true

SOURCE
  source\ holds the Go code. To rebuild, install Go 1.22+ and run (from source\):
    go build -ldflags "-s -w" -o LagSleuth.exe .
