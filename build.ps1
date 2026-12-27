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
} finally { Pop-Location }
