# Installs Platrium twice, as an update does, looks whether everything is there, and removes it: check.ps1 INSTALLER
param([string]$installer)
$ErrorActionPreference = 'Stop'
function Assert($what, $is) { if (-not $is) { throw "wrong: $what" }; "ok: $what" }
function UserPath { (Get-Item HKCU:\Environment).GetValue('Path', '', 'DoNotExpandEnvironmentNames') }
$folder = "$env:LOCALAPPDATA\Programs\Platrium"
$data = "$env:LOCALAPPDATA\Platrium"
$run = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
$listed = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\Platrium'

Set-ItemProperty HKCU:\Environment Path '%USERPROFILE%\one;C:\two' -Type ExpandString
foreach ($time in 1, 2) {
  $code = (Start-Process $installer /S -Wait -PassThru).ExitCode
  Assert "installed, time $time" ($code -eq 0)
  Assert 'the PATH has it once' ((UserPath) -eq "%USERPROFILE%\one;C:\two;$folder")
  # Somebody who is signed in stays so.
  if ($time -eq 1) { New-Item $data -ItemType Directory -Force | Out-Null; Set-Content "$data\accounts.json" '[]' }
}
Assert 'still signed in' (Test-Path "$data\accounts.json")
& "$folder\platrium.exe" --version
& "$folder\platrium-agent.exe" --version
Assert 'both start' ($LASTEXITCODE -eq 0)
Assert 'starts at login' ((Get-ItemProperty $run).Platrium -eq "`"$folder\platrium-desktop.exe`" --login")
Assert 'in the start menu' (Test-Path "$env:APPDATA\Microsoft\Windows\Start Menu\Programs\Platrium.lnk")
Assert 'in the list of apps' ((Get-ItemProperty $listed).DisplayName -eq 'Platrium')

# It has to end while it runs.
Start-Process "$folder\platrium-agent.exe" -WindowStyle Hidden
Start-Sleep 3
Assert 'the agent runs' (Get-Process platrium-agent)
Start-Process "$folder\uninstall.exe" /S -Wait
# It goes on as a copy of itself.
for ($i = 0; $i -lt 60 -and (Test-Path $folder); $i++) { Start-Sleep 1 }
Start-Sleep 2
Assert 'the programs are gone' (-not (Test-Path $folder))
Assert 'the data is gone' (-not (Test-Path $data))
Assert 'the PATH is as before' ((UserPath) -eq '%USERPROFILE%\one;C:\two')
Assert 'it does not start any more' (-not (Get-ItemProperty $run -ErrorAction SilentlyContinue).Platrium)
Assert 'it is not in the list any more' (-not (Test-Path $listed))
