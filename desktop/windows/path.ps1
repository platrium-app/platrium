# Puts a folder in the PATH of the user, or takes it out: path.ps1 add|remove FOLDER
param([string]$what, [string]$folder)
$ErrorActionPreference = 'Stop'
$key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
# As it is written there, with its variables.
$old = [string]$key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
$parts = @($old.Split(';') | Where-Object { $_ -and $_.TrimEnd('\') -ne $folder.TrimEnd('\') })
if ($what -eq 'add') { $parts += $folder }
$new = $parts -join ';'
if ($new -ne $old) {
  $key.SetValue('Path', $new, 'ExpandString')
  # Setting any variable this way tells the programs that run. This one doesn't exist.
  [Environment]::SetEnvironmentVariable('PLATRIUM_INSTALLED', $null, 'User')
}
