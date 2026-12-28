[CmdletBinding()]
param(
    [ValidatePattern('^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$')]
    [string]$Version,
    [switch]$Publish,
    [switch]$Resume
)
$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
$oldOS, $oldArch = $env:GOOS, $env:GOARCH
function Assert-Success([string]$Step) {
    if ($LASTEXITCODE -ne 0) { throw "$Step failed ($LASTEXITCODE)" }
}
try {
    if ($env:OS -ne 'Windows_NT') { throw 'Build on Windows x64.' }
    if ($Resume -and (!$Publish -or $Version)) { throw 'Use -Resume with -Publish and no version.' }
    $dist = Join-Path $PSScriptRoot 'dist'
    $manifests = @('extension/manifest.json','chrome/manifest.json')
    $current = (Get-Content $manifests[0] -Raw | ConvertFrom-Json).version
    if ($current -ne (Get-Content $manifests[1] -Raw | ConvertFrom-Json).version) {
        throw 'Chrome and Firefox manifest versions must match.'
    }
    if ($Publish) {
        Get-Command git,gh,web-ext,node | Out-Null
        $changes = git status --porcelain
        Assert-Success 'git status'
        if ($changes -or (git branch --show-current) -ne 'main') { throw 'Publish from a clean main branch.' }
        $repo = gh repo view --json nameWithOwner --jq .nameWithOwner
        Assert-Success 'GitHub preflight'
        if ($repo -ne 'misapprehending/Draft') { throw "Unexpected repository $repo" }
        git fetch origin main
        Assert-Success 'git fetch'
        git merge-base --is-ancestor FETCH_HEAD HEAD
        Assert-Success 'Sync main before publishing'
        if (!$Resume -and !$Version) {
            $v = [version]$current
            $Version = "$($v.Major).$($v.Minor).$($v.Build + 1)"
        }
    }
    if ($Version) {
        if ([version]$Version -le [version]$current -or ($Version.Split('.') | Where-Object { [int]$_ -gt 65535 })) {
            throw "Choose a version above $current with components below 65536."
        }
        foreach ($file in $manifests) {
            $json = (Get-Content $file -Raw).Replace('"' + $current + '"','"' + $Version + '"')
            [IO.File]::WriteAllText((Resolve-Path $file).Path,$json,[Text.UTF8Encoding]::new($false))
        }
    } else { $Version = $current }
    Write-Host "Building Draft $Version"
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    go test ./...
    Assert-Success 'Go tests'
    if (Get-Command node -ErrorAction SilentlyContinue) {
        node --test tests/background.test.js tests/handoff.test.cjs tests/release.test.mjs
        Assert-Success 'Browser and release tests'
    }
    New-Item -ItemType Directory -Force $dist | Out-Null
    foreach ($name in 'daemon','shim') {
        go build -trimpath -o "$dist\$name.exe" "./cmd/$name"
        Assert-Success "Build $name"
    }

    # Assemble only allowlisted files, even when dist contains previous builds.
    $stage = New-Item -ItemType Directory -Path (Join-Path $dist ([guid]::NewGuid().ToString()))
    try {
        $windows = New-Item -ItemType Directory "$stage\windows"
        New-Item -ItemType Directory "$windows\dist","$windows\installer" | Out-Null
        Copy-Item "$dist\daemon.exe","$dist\shim.exe" "$windows\dist"
        Copy-Item installer/install.ps1,installer/uninstall.ps1,installer/chrome-host.ps1,installer/draft_host.json "$windows\installer"
        Copy-Item THIRD-PARTY-NOTICES.txt $windows
        Compress-Archive "$windows\*" "$dist\Draft-Windows-x64.zip" -Force

        $shared = 'background.js','bridge.js','dashboard.html','draft.svg','downloading.png','popup.html','style.css','ui.js'
        $firefox = New-Item -ItemType Directory "$stage\firefox"
        $chrome = New-Item -ItemType Directory "$stage\chrome"
        foreach ($file in $shared) {
            Copy-Item "extension\$file" $firefox
            Copy-Item "extension\$file" $chrome
        }
        Copy-Item extension/manifest.json $firefox
        Compress-Archive "$firefox\*" "$dist\Draft-Firefox-$Version.zip" -Force
        Copy-Item chrome/worker.js,chrome/draft.png,chrome/manifest.json $chrome
        Compress-Archive "$chrome\*" "$dist\draft-chrome-store.zip" -Force
        $manifest = Get-Content chrome/manifest.json -Raw | ConvertFrom-Json
        $manifest | Add-Member NoteProperty key (Get-Content chrome/public.key -Raw).Trim()
        [IO.File]::WriteAllText("$chrome\manifest.json",($manifest | ConvertTo-Json -Depth 10),[Text.UTF8Encoding]::new($false))
        Compress-Archive "$chrome\*" "$dist\Draft-Chrome.zip" -Force
        New-Item -ItemType Directory -Force "$dist\chrome" | Out-Null
        Copy-Item "$chrome\*" "$dist\chrome" -Force
        if ($Publish) {
            & "$PSScriptRoot\scripts\publish.ps1" -Version $Version -Source $firefox.FullName -Resume:$Resume
        }
    } finally {
        Remove-Item -LiteralPath $stage.FullName -Recurse -Force
    }
} finally {
    $env:GOOS, $env:GOARCH = $oldOS, $oldArch
    Pop-Location
}
