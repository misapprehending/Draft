$ErrorActionPreference='Stop'
Push-Location $PSScriptRoot
try {
  New-Item -ItemType Directory -Force dist | Out-Null
  go test ./...
  if ($LASTEXITCODE) { throw 'Go tests failed' }
  foreach ($name in 'daemon','shim') {
    go build -trimpath -o "dist/$name.exe" "./cmd/$name"
    if ($LASTEXITCODE) { throw "Build failed for $name" }
  }
  # Keep the development identity out of the Web Store upload.
  Add-Type -AssemblyName System.IO.Compression.FileSystem
  $out = Join-Path $PSScriptRoot 'dist\chrome'
  New-Item -ItemType Directory -Force $out | Out-Null
  $shared = 'background.js','bridge.js','dashboard.html','draft.svg','downloading.png','popup.html','style.css','ui.js'
  foreach ($file in $shared) { Copy-Item "extension\$file" $out }
  Copy-Item chrome\worker.js,chrome\draft.png $out
  $manifest = Get-Content chrome\manifest.json -Raw | ConvertFrom-Json
  $manifest | Add-Member NoteProperty key (Get-Content chrome\public.key -Raw).Trim()
  [IO.File]::WriteAllText("$out\manifest.json", ($manifest | ConvertTo-Json -Depth 6))
  $zipPath = Join-Path $PSScriptRoot 'dist\draft-chrome-store.zip'
  if (Test-Path -LiteralPath $zipPath) { Remove-Item -LiteralPath $zipPath }
  $zip = [IO.Compression.ZipFile]::Open($zipPath, 'Create')
  try {
    foreach ($file in $shared + @('worker.js','draft.png')) {
      [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip, "$out\$file", $file) | Out-Null
    }
    [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip, "$PSScriptRoot\chrome\manifest.json", 'manifest.json') | Out-Null
  } finally { $zip.Dispose() }
} finally { Pop-Location }
