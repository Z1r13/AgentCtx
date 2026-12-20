#requires -Version 5.1
# Real-client verification probes. Each probe uses isolated profiles/projects and
# an isolated mock model provider where noted; no paid quota or external network.
$ErrorActionPreference = "Stop"
$Repo = Split-Path -Parent $PSScriptRoot
Push-Location $Repo
try {
  if (-not (Test-Path "bin/agentctx.exe")) { throw "Run scripts/build.ps1 first (bin/agentctx.exe missing)" }
  $results = @()
  foreach ($script in @("tests/real/opencode_mock_provider.mjs", "tests/real/codex_mock_provider.mjs", "tests/real/codex_probe.mjs")) {
    Write-Host "==> $script"
    $out = & node $script
    $code = $LASTEXITCODE
    $out | Set-Content -Path (Join-Path $env:TEMP ((Split-Path -Leaf $script) + ".last.json")) -Encoding utf8
    $parsed = $out | ConvertFrom-Json
    $results += [pscustomobject]@{ probe = $script; exit = $code; ok = $parsed.ok; kind = $parsed.kind }
    $out | Write-Host
    if ($code -ne 0 -and $script -notmatch "codex_probe") { throw "probe failed: $script" }
  }
  Write-Host "==> antigravity probe"
  $agy = Get-Command agy -ErrorAction SilentlyContinue
  if ($agy) {
    & $agy plugin validate --strict "adapters/antigravity"
    $results += [pscustomobject]@{ probe = "antigravity"; exit = $LASTEXITCODE; ok = ($LASTEXITCODE -eq 0); kind = "real agy CLI validate" }
  } else {
    Write-Host "agy CLI not installed: Antigravity real-client verification NOT_RUN (contract validation only)."
    $results += [pscustomobject]@{ probe = "antigravity"; exit = $null; ok = $null; kind = "NOT_RUN: agy CLI absent" }
  }
  $results | Format-Table -AutoSize | Out-String | Write-Host
} finally {
  Pop-Location
}
