# Installs the kith-setup.exe given, checks that what it installed runs, installs over it
# while it runs, and uninstalls it. For CI: it uses the machine's own kith folders.
param([Parameter(Mandatory)][string]$Setup)
$ErrorActionPreference = 'Stop'

$dir = "$env:LOCALAPPDATA\Programs\kith"
$startup = "$env:APPDATA\Microsoft\Windows\Start Menu\Programs\Startup\kithd.lnk"

function Setup([string]$exe) {
    $p = Start-Process $exe '/S' -Wait -PassThru
    if ($p.ExitCode -ne 0) { throw "$exe exited with $($p.ExitCode)" }
}
function Running([string]$name) {
    foreach ($i in 1..30) {
        if (Get-Process $name -ErrorAction SilentlyContinue) { return }
        Start-Sleep 1
    }
    throw "$name is not running"
}

Setup $Setup
& "$dir\kith.exe" --version

# The first run writes the config; then the login shortcut's own command starts kithd.
'' | & "$dir\kith.exe" login | Out-Host
Get-Process kithd -ErrorAction SilentlyContinue | Stop-Process -Force -PassThru | Wait-Process
Start-Process $startup
Running kithd
foreach ($i in 1..30) {
    & "$dir\kith.exe" status | Out-Host
    if ($LASTEXITCODE -eq 0) { break }
    Start-Sleep 1
}
if ($LASTEXITCODE -ne 0) { Get-Content "$env:LOCALAPPDATA\kith\kithd.log"; throw 'kithd does not answer' }

$window = Start-Process "$dir\kith-gio.exe" -PassThru -RedirectStandardError gio.log
Start-Sleep 10
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
$screen = [System.Windows.Forms.SystemInformation]::VirtualScreen
$shot = [System.Drawing.Bitmap]::new($screen.Width, $screen.Height)
[System.Drawing.Graphics]::FromImage($shot).CopyFromScreen($screen.Location, [System.Drawing.Point]::Empty, $screen.Size)
$shot.Save("$PWD\window.png")
Get-Content gio.log
$window.Refresh()
if ($window.HasExited -or $window.MainWindowHandle -eq 0) { throw 'the window did not open' }

Setup $Setup # over the running programs
if (Get-Process kithd, kith-gio -ErrorAction SilentlyContinue) { throw 'the upgrade left the old programs running' }

Setup "$dir\uninstall.exe"
foreach ($i in 1..30) { if (-not (Test-Path $dir)) { break }; Start-Sleep 1 } # it goes on from a copy of itself
if ((Test-Path $dir) -or (Test-Path $startup)) { throw 'the uninstall left files' }
if (-not (Test-Path "$env:LOCALAPPDATA\kith\config.toml")) { throw 'the uninstall took the config' }
