<#
.SYNOPSIS
  Publishes LagSleuth (e.g. "Network Monitor") on the office network under its own name through IIS,
  like other IIS sites on the same server: https://networkmonitor.<domain>, no port number.

.DESCRIPTION
  Run on the server, in an Administrator PowerShell, after LagSleuth is installed as a service (-install).
    powershell -ExecutionPolicy Bypass -File .\Add-IISSite.ps1
    powershell -ExecutionPolicy Bypass -File .\Add-IISSite.ps1 -HostName networkmonitor.contoso.local

  It:
    1. checks IIS, URL Rewrite and Application Request Routing (ARR) are installed, and turns ARR's proxy on
    2. sets LagSleuth's proxy port (plain HTTP on 127.0.0.1 only) and restarts the service
    3. creates the IIS site "<title>" for the address, with its own app pool and a web.config that sends
       http to https and forwards everything to LagSleuth
    4. makes (or reuses) a certificate for the address, binds it, and exports it as <name>.cer for Intune
    5. opens the firewall for 80/443 (Domain and Private networks) and checks the site answers
  Other IIS sites keep working: each site has its own address on the shared ports 80/443.

  -InstallAddOns downloads URL Rewrite 2.1 and ARR 3.0 from download.microsoft.com if they are missing, checks
  each installer is signed by Microsoft, and installs them silently.
  -Remove takes the IIS site, app pool and proxy port away again (LagSleuth itself keeps running).
#>
[CmdletBinding()]
param(
  [string]$HostName,
  [string]$InstallDir,
  [int]$ProxyPort = 8096,
  [string]$ServiceName = 'LagSleuth',
  [switch]$InstallAddOns,
  [switch]$Remove
)
$ErrorActionPreference = 'Stop'
function Step($t) { Write-Host "`n== $t" -ForegroundColor Cyan }
function Ok($t) { Write-Host "  OK  $t" -ForegroundColor Green }
function Note($t) { Write-Host "  ..  $t" -ForegroundColor Yellow }
function Fail($t) { Write-Host "  !!  $t" -ForegroundColor Red; exit 1 }

if (-not ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
  Fail 'Run this from an Administrator PowerShell.'
}

# ------------------------------------------------------------------ where LagSleuth is
Step 'LagSleuth'
$svc = Get-CimInstance Win32_Service -Filter "Name='$ServiceName'" -ErrorAction SilentlyContinue
if (-not $InstallDir) {
  if ($svc -and $svc.PathName -match '^"([^"]+)"') { $InstallDir = Split-Path $Matches[1] }
  elseif (Test-Path (Join-Path $PSScriptRoot 'LagSleuth.exe')) { $InstallDir = $PSScriptRoot }
  else { $InstallDir = 'D:\LagSleuth' }
}
$exe = $null
if ($svc -and $svc.PathName -match '^"([^"]+)"') { $exe = $Matches[1] }
if (-not $exe) { $exe = Get-ChildItem $InstallDir -Filter *.exe -ErrorAction SilentlyContinue | Select-Object -First 1 -ExpandProperty FullName }
if (-not $exe -or -not (Test-Path $exe)) { Fail "Can't find LagSleuth in $InstallDir. Install it as a service first (LagSleuth.exe -install), or pass -InstallDir." }
if (-not $svc) { Fail "The '$ServiceName' service isn't installed. Run `"$exe`" -install first." }
Ok "Service '$ServiceName' runs $exe"
$cfgFile = Join-Path $InstallDir 'config.json'
$title = 'LagSleuth'
try { $c = Get-Content $cfgFile -Raw | ConvertFrom-Json; if ($c.board_title) { $title = $c.board_title } } catch { Note "Couldn't read $cfgFile ($($_.Exception.Message))" }
$siteName = $title
$poolName = ($title -replace '[^A-Za-z0-9]', '')
if (-not $poolName) { $poolName = 'LagSleuth' }
$siteDir = Join-Path $InstallDir 'iis'

# ------------------------------------------------------------------ IIS and its modules
Step 'IIS'
if (-not (Get-Service W3SVC -ErrorAction SilentlyContinue)) { Fail 'IIS is not installed on this server.' }
Import-Module WebAdministration
Ok 'IIS is installed'

function Set-ProxyPort([int]$port) {
  Stop-Service $ServiceName
  & $exe -proxy-port $port | Out-Host
  Start-Service $ServiceName
}

if ($Remove) {
  Step 'Removing the IIS site'
  if (Test-Path "IIS:\Sites\$siteName") { Remove-Website $siteName; Ok "Removed site '$siteName'" } else { Note "No site '$siteName'" }
  if (Test-Path "IIS:\AppPools\$poolName") { Remove-WebAppPool $poolName; Ok "Removed app pool '$poolName'" }
  if (Test-Path $siteDir) { Remove-Item $siteDir -Recurse -Force; Ok "Removed $siteDir" }
  Set-ProxyPort 0
  Ok 'LagSleuth no longer listens on a proxy port. The certificate and firewall rules were left in place.'
  exit 0
}

function Test-AddOns {
  $script:haveRewrite = [bool](Get-WebGlobalModule -Name 'RewriteModule' -ErrorAction SilentlyContinue)
  $script:haveArr = [bool](Get-WebGlobalModule -Name 'ApplicationRequestRouting' -ErrorAction SilentlyContinue)
}

# Downloads an add-on from Microsoft, refuses it unless it carries a valid Microsoft signature, installs silently.
function Install-AddOn([string]$name, [string]$url, [string]$file) {
  $dir = Join-Path $env:TEMP 'lagsleuth-iis-addons'
  New-Item -ItemType Directory -Force $dir | Out-Null
  $msi = Join-Path $dir $file
  Note "Downloading $name from download.microsoft.com"
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
  try { Invoke-WebRequest $url -OutFile $msi -UseBasicParsing } catch {
    Fail "Couldn't download $name ($($_.Exception.Message)). Download it on another PC from the iis.net page, copy it here, install it, and run this script again."
  }
  $sig = Get-AuthenticodeSignature $msi
  if ($sig.Status -ne 'Valid' -or $sig.SignerCertificate.Subject -notmatch 'O=Microsoft Corporation') {
    Remove-Item $msi -Force
    Fail "$name download is not signed by Microsoft (signature: $($sig.Status)). Not installed."
  }
  Note "Installing $name (signed by Microsoft)"
  $p = Start-Process msiexec.exe -ArgumentList '/i', "`"$msi`"", '/qn', '/norestart' -Wait -PassThru
  if ($p.ExitCode -ne 0 -and $p.ExitCode -ne 3010) { Fail "$name install failed (msiexec exit code $($p.ExitCode))." }
  Remove-Item $msi -Force -ErrorAction SilentlyContinue
  Ok "Installed $name"
}

Test-AddOns
if (-not ($haveRewrite -and $haveArr) -and $InstallAddOns) {
  # URL Rewrite must be in place before ARR
  if (-not $haveRewrite) { Install-AddOn 'URL Rewrite 2.1' 'https://download.microsoft.com/download/1/2/8/128E2E22-C1B9-44A4-BE2A-5859ED1D4592/rewrite_amd64_en-US.msi' 'rewrite_amd64_en-US.msi' }
  if (-not $haveArr) { Install-AddOn 'Application Request Routing 3.0' 'https://download.microsoft.com/download/E/9/8/E9849D6A-020E-47E4-9FD0-A023E99B54EB/requestRouter_amd64.msi' 'requestRouter_amd64.msi' }
  Test-AddOns
}
if (-not ($haveRewrite -and $haveArr)) {
  Note 'IIS needs two free Microsoft add-ons to forward a site to LagSleuth:'
  if (-not $haveRewrite) { Note '  URL Rewrite 2.1:                https://www.iis.net/downloads/microsoft/url-rewrite' }
  if (-not $haveArr) { Note '  Application Request Routing 3.0: https://www.iis.net/downloads/microsoft/application-request-routing' }
  Note 'Run this script again with -InstallAddOns to download (from Microsoft) and install them for you,'
  Fail 'or install them yourself (URL Rewrite first) and run it again.'
}
Ok 'URL Rewrite and Application Request Routing are installed'
Set-WebConfigurationProperty -PSPath 'MACHINE/WEBROOT/APPHOST' -Filter 'system.webServer/proxy' -Name 'enabled' -Value $true
try { Set-WebConfigurationProperty -PSPath 'MACHINE/WEBROOT/APPHOST' -Filter 'system.webServer/proxy' -Name 'xForwardedForHeaderName' -Value 'X-Forwarded-For' } catch { }
Ok 'ARR proxy is on (only sites with a forwarding rule use it)'

# ------------------------------------------------------------------ address
$computer = Get-CimInstance Win32_ComputerSystem
$domain = if ($computer.PartOfDomain) { $computer.Domain.ToLower() } else { '' }
if (-not $HostName) {
  $label = (($title.ToLower() -replace '[^a-z0-9]+', '-').Trim('-'))
  if (-not $label -or $label -eq 'lagsleuth') { $label = 'networkmonitor' }
  if ($label -eq 'network-monitor') { $label = 'networkmonitor' }
  $default = if ($domain) { "$label.$domain" } else { $label }
  $answer = Read-Host "Address people will type, without https:// [$default]"
  $HostName = if ($answer) { $answer } else { $default }
}
$HostName = $HostName.Trim().ToLower() -replace '^https?://', '' -replace '/.*$', ''
Ok "Address: https://$HostName"

# ------------------------------------------------------------------ LagSleuth's proxy port
Step "LagSleuth proxy port $ProxyPort (127.0.0.1 only)"
$busy = Get-NetTCPConnection -LocalPort $ProxyPort -State Listen -ErrorAction SilentlyContinue
$svcPid = (Get-CimInstance Win32_Service -Filter "Name='$ServiceName'").ProcessId
if ($busy -and ($busy | Where-Object { $_.OwningProcess -ne $svcPid })) {
  Fail "Port $ProxyPort is used by $((Get-Process -Id $busy[0].OwningProcess).ProcessName). Run again with -ProxyPort <another free port>."
}
Set-ProxyPort $ProxyPort
$up = $false
for ($i = 0; $i -lt 20 -and -not $up; $i++) {
  Start-Sleep -Milliseconds 500
  try { $up = (Invoke-WebRequest "http://127.0.0.1:$ProxyPort/api/brand" -UseBasicParsing -TimeoutSec 3).StatusCode -eq 200 } catch { }
}
if (-not $up) { Fail "LagSleuth isn't answering on 127.0.0.1:$ProxyPort. Check $InstallDir\lagsleuth.log." }
Ok 'LagSleuth answers on the proxy port'

# ------------------------------------------------------------------ site folder and forwarding rule
Step "IIS site '$siteName'"
New-Item -ItemType Directory -Force $siteDir | Out-Null
@"
<?xml version="1.0" encoding="UTF-8"?>
<!-- Made by Add-IISSite.ps1: forwards $HostName to LagSleuth on 127.0.0.1:$ProxyPort -->
<configuration>
  <system.webServer>
    <rewrite>
      <rules>
        <rule name="HTTPS only" stopProcessing="true">
          <match url="(.*)" />
          <conditions><add input="{HTTPS}" pattern="off" /></conditions>
          <action type="Redirect" url="https://{HTTP_HOST}/{R:1}" redirectType="Permanent" />
        </rule>
        <rule name="To LagSleuth" stopProcessing="true">
          <match url="(.*)" />
          <action type="Rewrite" url="http://127.0.0.1:$ProxyPort/{R:1}" />
        </rule>
      </rules>
    </rewrite>
    <httpProtocol>
      <customHeaders>
        <add name="Strict-Transport-Security" value="max-age=31536000" />
      </customHeaders>
    </httpProtocol>
  </system.webServer>
</configuration>
"@ | Set-Content -Path (Join-Path $siteDir 'web.config') -Encoding UTF8

if (-not (Test-Path "IIS:\AppPools\$poolName")) { New-WebAppPool $poolName | Out-Null }
Set-ItemProperty "IIS:\AppPools\$poolName" managedRuntimeVersion ''
Set-ItemProperty "IIS:\AppPools\$poolName" startMode 'AlwaysRunning'
& icacls $siteDir /grant "IIS AppPool\${poolName}:(OI)(CI)RX" | Out-Null

$clash = Get-WebBinding | Where-Object { $_.ItemXPath -notmatch "@name='$([regex]::Escape($siteName))'" -and $_.bindingInformation -match ":$([regex]::Escape($HostName))$" }
if ($clash) { Fail "Another IIS site already uses the address $HostName." }
if (Test-Path "IIS:\Sites\$siteName") {
  Set-ItemProperty "IIS:\Sites\$siteName" physicalPath $siteDir
  Set-ItemProperty "IIS:\Sites\$siteName" applicationPool $poolName
  Get-WebBinding -Name $siteName | Where-Object { $_.bindingInformation -match ":$([regex]::Escape($HostName))$" } | Remove-WebBinding
} else {
  New-Website -Name $siteName -PhysicalPath $siteDir -ApplicationPool $poolName -HostHeader $HostName -Port 80 | Out-Null
  Get-WebBinding -Name $siteName | Remove-WebBinding
}
New-WebBinding -Name $siteName -Protocol http -Port 80 -HostHeader $HostName
New-WebBinding -Name $siteName -Protocol https -Port 443 -HostHeader $HostName -SslFlags 1
Ok "Site answers on http and https for $HostName (http goes to https)"

# ------------------------------------------------------------------ certificate
Step 'HTTPS certificate'
$cert = Get-ChildItem Cert:\LocalMachine\My |
  Where-Object { $_.HasPrivateKey -and $_.NotAfter -gt (Get-Date).AddDays(30) -and ($_.DnsNameList.Unicode -contains $HostName) } |
  Sort-Object NotAfter -Descending | Select-Object -First 1
if ($cert) { Ok "Reusing the certificate already made for $HostName" }
else {
  $cert = New-SelfSignedCertificate -DnsName $HostName -CertStoreLocation Cert:\LocalMachine\My -NotAfter (Get-Date).AddYears(5) `
    -FriendlyName "$title ($HostName)" -KeyAlgorithm RSA -KeyLength 2048 -HashAlgorithm SHA256
  Ok "Made a certificate for $HostName (valid 5 years)"
}
$cerFile = Join-Path $InstallDir "$($HostName.Split('.')[0]).cer"
Export-Certificate -Cert $cert -FilePath $cerFile -Force | Out-Null
if (-not (Get-ChildItem Cert:\LocalMachine\Root | Where-Object Thumbprint -eq $cert.Thumbprint)) {
  Import-Certificate -FilePath $cerFile -CertStoreLocation Cert:\LocalMachine\Root | Out-Null
}
if (Test-Path "IIS:\SslBindings\!443!$HostName") { Remove-Item "IIS:\SslBindings\!443!$HostName" }
(Get-WebBinding -Name $siteName -Protocol https -HostHeader $HostName).AddSslCertificate($cert.Thumbprint, 'My')
Ok "Certificate bound. For office PCs: push $cerFile with Intune as a Trusted Root certificate (like the ticketing site's)."

# ------------------------------------------------------------------ firewall
Step 'Windows Firewall'
foreach ($rule in @(@{ Name = "$title (HTTPS)"; Port = 443 }, @{ Name = "$title (HTTP)"; Port = 80 })) {
  if (-not (Get-NetFirewallRule -DisplayName $rule.Name -ErrorAction SilentlyContinue)) {
    New-NetFirewallRule -DisplayName $rule.Name -Direction Inbound -Protocol TCP -LocalPort $rule.Port -Action Allow -Profile Domain, Private | Out-Null
  }
}
Ok 'Ports 80 and 443 are open on the Domain and Private networks'

# ------------------------------------------------------------------ check
Step 'Check'
Start-Website $siteName -ErrorAction SilentlyContinue
try {
  $req = [Net.HttpWebRequest][Net.WebRequest]::Create('http://127.0.0.1/api/brand')
  $req.Host = $HostName; $req.AllowAutoRedirect = $false
  $resp = $req.GetResponse(); $code = [int]$resp.StatusCode; $resp.Close()
} catch [Net.WebException] { $code = [int]$_.Exception.Response.StatusCode }
if ($code -eq 301) { Ok "http://$HostName forwards to https" } else { Note "http://$HostName answered $code (expected 301)" }
$resolves = $false
try { $resolves = [bool]([Net.Dns]::GetHostAddresses($HostName)) } catch { }
if ($resolves) {
  try {
    $r = Invoke-WebRequest "https://$HostName/api/brand" -UseBasicParsing -TimeoutSec 30
    if ($r.StatusCode -eq 200) { Ok "https://$HostName answers: $($r.Content)" }
  } catch { Note "https://$HostName didn't answer yet: $($_.Exception.Message)" }
} else {
  Note "$HostName doesn't resolve yet. Add a DNS record for it pointing at this server ($env:COMPUTERNAME), like the ticketing site's."
}

Write-Host "`nDone. Office PCs: https://$HostName" -ForegroundColor Green
Write-Host "Still to do if not done yet: DNS record for $HostName -> $env:COMPUTERNAME, and push $cerFile via Intune (Trusted Root)."
