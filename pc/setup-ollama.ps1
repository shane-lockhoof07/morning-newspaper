<#
.SYNOPSIS
  Lets the newspaper server reach Ollama on this Windows PC, and nothing else.

.DESCRIPTION
  1. Sets OLLAMA_HOST=0.0.0.0:11434 for the current user, so Ollama listens on the network.
  2. Adds an inbound Windows Firewall rule. It allows TCP 11434 to ollama.exe only, and only
     from the addresses given in -AllowFrom (your server's LAN and/or Tailscale IP).

  Run it from an elevated PowerShell (Run as administrator), because the firewall rule
  needs admin rights. Running it again replaces the rule. Quit and restart Ollama afterwards.

.EXAMPLE
  .\setup-ollama.ps1 -AllowFrom 192.168.1.20,100.64.0.20

.EXAMPLE
  .\setup-ollama.ps1 -Remove     # remove the rule and the OLLAMA_HOST setting
#>
[CmdletBinding()]
param(
  [string[]]$AllowFrom,
  [int]$Port = 11434,
  [string]$OllamaExe = "$env:LOCALAPPDATA\Programs\Ollama\ollama.exe",
  [switch]$Remove
)

$ErrorActionPreference = 'Stop'
$RuleName = 'ai-newspaper: Ollama from server'

$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).
  IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdmin) { throw 'Run this from an elevated PowerShell (Run as administrator).' }

Get-NetFirewallRule -DisplayName $RuleName -ErrorAction SilentlyContinue | Remove-NetFirewallRule

if ($Remove) {
  [Environment]::SetEnvironmentVariable('OLLAMA_HOST', $null, 'User')
  Write-Host 'Removed the firewall rule and OLLAMA_HOST. Restart Ollama.'
  return
}

if (-not $AllowFrom) { throw 'Give -AllowFrom with the IP address(es) of your newspaper server.' }
foreach ($ip in $AllowFrom) {
  $parsed = $null
  if (-not [Net.IPAddress]::TryParse($ip, [ref]$parsed)) { throw "Not an IP address: $ip" }
}
if (-not (Test-Path $OllamaExe)) { throw "Ollama not found at $OllamaExe (use -OllamaExe)." }

[Environment]::SetEnvironmentVariable('OLLAMA_HOST', "0.0.0.0:$Port", 'User')

# Scoped to the program as well as the port. With a rule for ollama.exe in place, Windows
# doesn't show its "allow this app" prompt, which would otherwise add a broad allow rule.
New-NetFirewallRule -DisplayName $RuleName -Direction Inbound -Action Allow -Protocol TCP `
  -LocalPort $Port -Program $OllamaExe -RemoteAddress $AllowFrom -Profile Any | Out-Null

Write-Host "OLLAMA_HOST=0.0.0.0:$Port set for $env:USERNAME."
Write-Host "Firewall rule '$RuleName' allows TCP $Port from: $($AllowFrom -join ', ')"
Write-Host 'Now quit Ollama from the tray icon and start it again.'
