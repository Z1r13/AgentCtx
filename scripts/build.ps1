#requires -Version 5.1
# Reproducible build + test + package for the current platform (Windows PowerShell).
$ErrorActionPreference = "Stop"
$Repo = Split-Path -Parent $PSScriptRoot
Push-Location $Repo
try {
  $Version = "1.0.0"
  $Exe = if ($IsWindows -or $env:OS -eq "Windows_NT") { "agentctx.exe" } else { "agentctx" }
  $Goos = (& go env GOOS).Trim()
  $Goarch = (& go env GOARCH).Trim()
  $Target = "$Goos-$Goarch"

  Write-Host "==> go test ./..."
  & go test ./... -count=1
  if ($LASTEXITCODE -ne 0) { throw "go test failed" }

  Write-Host "==> go build"
  New-Item -ItemType Directory -Force -Path "bin" | Out-Null
  & go build -trimpath -o "bin/$Exe" ./cmd/agentctx
  if ($LASTEXITCODE -ne 0) { throw "go build failed" }

  Write-Host "==> adapter contract tests"
  $env:AGENTCTX_BIN = (Join-Path $Repo "bin/$Exe")
  & node --test "adapters/opencode/test/plugin.test.mjs"
  if ($LASTEXITCODE -ne 0) { throw "opencode adapter test failed" }

  Write-Host "==> validate packages"
  foreach ($client in @("opencode", "codex", "antigravity")) {
    & "bin/$Exe" validate --client $client --path "adapters/$client" --json | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "validate failed for $client" }
  }

  Write-Host "==> assemble dist"
  $BundleName = "agentctx-$Version-$Target"
  $Bundle = Join-Path "dist" $BundleName
  if (Test-Path $Bundle) { Remove-Item -Recurse -Force $Bundle }
  New-Item -ItemType Directory -Force -Path "$Bundle/bin", "$Bundle/adapters", "$Bundle/skills", "dist/packages" | Out-Null
  Copy-Item "bin/$Exe" "$Bundle/bin/$Exe"
  Copy-Item "LICENSE", "README.md", "THIRD_PARTY_NOTICES.md" $Bundle
  Copy-Item -Recurse "adapters/opencode", "adapters/codex", "adapters/antigravity" "$Bundle/adapters"
  Copy-Item -Recurse "skills/agentctx", "skills/research" "$Bundle/skills"
  Copy-Item -Recurse "fixtures" "$Bundle/fixtures"
  Copy-Item -Recurse "docs" "$Bundle/docs"
  # Drop any accidental local state from the bundle.
  Get-ChildItem -Path $Bundle -Recurse -Force -Directory -Filter "local" | Where-Object { $_.FullName -match "[\\/]\.ai[\\/]local$" } | Remove-Item -Recurse -Force

  # Separate client packages (adapter source packages; core binary is bundled in the main archive).
  $Packages = @()
  foreach ($client in @("opencode", "codex", "antigravity")) {
    $Zip = "dist/packages/agentctx-$client-$Version.zip"
    if (Test-Path $Zip) { Remove-Item -Force $Zip }
    Compress-Archive -Path "adapters/$client/*" -DestinationPath $Zip
    $Packages += $Zip
  }
  $CoreZip = "dist/packages/agentctx-core-$Version-$Target.zip"
  if (Test-Path $CoreZip) { Remove-Item -Force $CoreZip }
  Compress-Archive -Path "$Bundle/*" -DestinationPath $CoreZip
  $Packages += $CoreZip

  # Checksums for all bundle files and archives.
  $Lines = @()
  $Files = @()
  $Files += Get-ChildItem -Path $Bundle -Recurse -File
  $Files += Get-ChildItem -Path "dist/packages" -File
  $DistBase = (Resolve-Path (Join-Path $Repo "dist")).Path + [System.IO.Path]::DirectorySeparatorChar
  foreach ($f in ($Files | Sort-Object FullName)) {
    $rel = $f.FullName.Substring($DistBase.Length) -replace "\\", "/"
    $hash = (Get-FileHash -Algorithm SHA256 -Path $f.FullName).Hash.ToLowerInvariant()
    $Lines += "$hash  $rel"
  }
  $Lines | Set-Content -Path "$Bundle/SHA256SUMS.txt" -Encoding ascii
  $Lines | Set-Content -Path "dist/SHA256SUMS.txt" -Encoding ascii

  Write-Host "Built:"
  Write-Host "  $Bundle"
  foreach ($p in $Packages) { Write-Host "  $p" }
} finally {
  Pop-Location
}
