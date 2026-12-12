<#
.SYNOPSIS
  Starts Ollama when the PC boots, before anyone signs in, so the overnight paper still
  gets its AI writer after Windows Update restarts the PC.

.DESCRIPTION
  1. Writes a small launcher (%LOCALAPPDATA%\ai-newspaper\ollama-serve.cmd) that starts
     "ollama serve" with this user's OLLAMA_HOST, the model store (-ModelsDir, by default
     Ollama's usual %USERPROFILE%\.ollama\models) and logs to ollama.log next to it.
  2. Registers a scheduled task, "ai-newspaper - Ollama at boot", that runs the launcher
     at startup as you, without storing your password (Windows "S4U" logon: the task
     can't reach network shares, which Ollama doesn't need). If Ollama stops, the task
     restarts it (3 tries, a minute apart).
  3. Removes Ollama's own "start at sign-in" shortcut, since two Ollama servers can't
     share the port. Ollama's tray icon no longer appears; Ollama still runs. Use
     -KeepTrayApp to keep the shortcut anyway.

  Run it from an elevated PowerShell (Run as administrator). Running it again replaces
  the task. -Remove undoes everything and puts the shortcut back.

.EXAMPLE
  .\ollama-at-boot.ps1            # set up, and switch to it now
.EXAMPLE
  .\ollama-at-boot.ps1 -Remove    # back to Ollama starting at sign-in
#>
[CmdletBinding()]
param(
  [string]$OllamaExe = "$env:LOCALAPPDATA\Programs\Ollama\ollama.exe",
  # Ollama's model store: the same one the normal Ollama uses. Models kept on another
  # drive can be linked into it.
  [string]$ModelsDir = "$env:USERPROFILE\.ollama\models",
  [switch]$KeepTrayApp,
  [switch]$NoStart,
  [switch]$Remove
)

$ErrorActionPreference = 'Stop'
$TaskName = 'ai-newspaper - Ollama at boot'  # task names can't contain ':'
$Dir = Join-Path $env:LOCALAPPDATA 'ai-newspaper'
$Launcher = Join-Path $Dir 'ollama-serve.cmd'
$Startup = [Environment]::GetFolderPath('Startup')
$Shortcut = Join-Path $Startup 'Ollama.lnk'
$TrayApp = Join-Path (Split-Path $OllamaExe) 'ollama app.exe'

$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).
  IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdmin) { throw 'Run this from an elevated PowerShell (Run as administrator).' }

function Restore-Shortcut {
  if ((Test-Path $TrayApp) -and -not (Test-Path $Shortcut)) {
    $sh = New-Object -ComObject WScript.Shell
    $lnk = $sh.CreateShortcut($Shortcut)
    $lnk.TargetPath = $TrayApp
    $lnk.WorkingDirectory = Split-Path $TrayApp
    $lnk.Save()
  }
}

if ($Remove) {
  Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction SilentlyContinue
  Get-Process ollama -ErrorAction SilentlyContinue | Stop-Process -Force
  Restore-Shortcut
  Write-Host 'Removed the boot task and restored the sign-in shortcut. Start Ollama from the Start menu.'
  return
}

if (-not (Test-Path $OllamaExe)) { throw "Ollama isn't at $OllamaExe. Pass -OllamaExe <path>." }

# The task runs without the desktop session, so the settings go into the launcher.
$hostSetting = [Environment]::GetEnvironmentVariable('OLLAMA_HOST', 'User')
if (-not $hostSetting) { $hostSetting = '0.0.0.0:11434' }
$models = $ModelsDir
if (-not (Test-Path (Join-Path $models 'manifests'))) { throw "No Ollama models in $models. Pass -ModelsDir <path>." }
$keepAlive = [Environment]::GetEnvironmentVariable('OLLAMA_KEEP_ALIVE', 'User')
$contextLength = [Environment]::GetEnvironmentVariable('OLLAMA_CONTEXT_LENGTH', 'User')

New-Item -ItemType Directory -Force $Dir | Out-Null
$lines = @('@echo off', "set OLLAMA_HOST=$hostSetting")
if ($models) { $lines += "set OLLAMA_MODELS=$models" }
if ($keepAlive) { $lines += "set OLLAMA_KEEP_ALIVE=$keepAlive" }
if ($contextLength) { $lines += "set OLLAMA_CONTEXT_LENGTH=$contextLength" }
$lines += "`"$OllamaExe`" serve >> `"$Dir\ollama.log`" 2>&1"
Set-Content -Path $Launcher -Value $lines -Encoding ascii

$action = New-ScheduledTaskAction -Execute 'cmd.exe' -Argument "/c `"$Launcher`""
$trigger = New-ScheduledTaskTrigger -AtStartup
$trigger.Delay = 'PT30S'
$principal = New-ScheduledTaskPrincipal -UserId "$env:USERDOMAIN\$env:USERNAME" -LogonType S4U -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
  -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) `
  -MultipleInstances IgnoreNew -StartWhenAvailable
Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Principal $principal `
  -Settings $settings -Description 'Runs Ollama at boot for the morning paper (pc/ollama-at-boot.ps1).' -Force `
  -ErrorAction Stop | Out-Null
if (-not (Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue)) { throw 'The task was not registered.' }
Write-Host "Registered '$TaskName'. Launcher: $Launcher"

if (-not $KeepTrayApp -and (Test-Path $Shortcut)) {
  Remove-Item $Shortcut
  Write-Host 'Removed the Ollama sign-in shortcut (the boot task runs Ollama now).'
}

if (-not $NoStart) {
  # Switch over now: stop the sign-in copy, start the task's copy, and check it answers.
  Get-Process 'ollama app' -ErrorAction SilentlyContinue | Stop-Process -Force
  Get-Process ollama -ErrorAction SilentlyContinue | Stop-Process -Force
  Start-Sleep -Seconds 2
  Start-ScheduledTask -TaskName $TaskName -ErrorAction Stop
  $ok = $false
  foreach ($i in 1..30) {
    Start-Sleep -Seconds 1
    try { Invoke-RestMethod -TimeoutSec 2 http://127.0.0.1:11434/api/version | Out-Null; $ok = $true; break } catch {}
  }
  if ($ok) { Write-Host 'Ollama is running from the boot task.' }
  else {
    # Never leave the PC without Ollama: go back to the sign-in copy.
    Write-Warning "Ollama didn't answer from the boot task. See $Dir\ollama.log. Starting the normal Ollama again."
    Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    Restore-Shortcut
    if (Test-Path $TrayApp) { Start-Process $TrayApp }
  }
}
