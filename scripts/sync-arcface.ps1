$ErrorActionPreference = "Stop"

# Downloads / copies the ArcFace recognition weights (w600k_r50.onnx, from the
# insightface buffalo_l package) into IDPortrait's core/runtime/models dir.
# Supports an offline source zip via -ZipPath (e.g. a previously downloaded
# buffalo_l.zip); otherwise downloads from GitHub, optionally via -Proxy.

param(
  [string]$ZipPath = "",
  [string]$Proxy = ""
)

$repo = Resolve-Path (Join-Path $PSScriptRoot "..")
if (Test-Path (Join-Path $repo "IDPortrait\core\runtime")) {
  $idRoot = Join-Path $repo "IDPortrait"
} elseif (Test-Path (Join-Path $repo "core\runtime")) {
  $idRoot = $repo
} else {
  throw "Cannot find IDPortrait core/runtime from $PSScriptRoot"
}

$modelsDir = Join-Path $idRoot "core\runtime\models"
New-Item -ItemType Directory -Force -Path $modelsDir | Out-Null

$target = Join-Path $modelsDir "w600k_r50.onnx"
if (Test-Path $target) {
  Write-Host "ArcFace weights already present: $target"
  exit 0
}

$url = "https://github.com/deepinsight/insightface/releases/download/v0.7/buffalo_l.zip"

if ($ZipPath -and (Test-Path $ZipPath)) {
  $tmpZip = $ZipPath
} else {
  $tmpZip = Join-Path $env:TEMP "buffalo_l.zip"
  Write-Host "Downloading buffalo_l.zip (~288MB) from insightface releases..."
  $curlArgs = @("-sS", "-L", "--retry", "5", "-o", $tmpZip, $url)
  if ($Proxy) { $curlArgs = @("-x", $Proxy) + $curlArgs }
  & curl @curlArgs
  if ($LASTEXITCODE -ne 0) { throw "download failed (exit $LASTEXITCODE). Try -Proxy http://127.0.0.1:7890" }
}

Write-Host "Extracting w600k_r50.onnx..."
Expand-Archive -Path $tmpZip -DestinationPath "$env:TEMP\buffalo_l_extract" -Force
Copy-Item (Join-Path $env:TEMP "buffalo_l_extract\w600k_r50.onnx") $target -Force
Remove-Item "$env:TEMP\buffalo_l_extract" -Recurse -Force -ErrorAction SilentlyContinue

Write-Host "Synced ArcFace weights to $target"
Get-Item $target | Select-Object FullName, Length
