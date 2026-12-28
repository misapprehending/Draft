# Called by build.ps1 after local builds and tests pass.
param([string]$Version, [string]$Source, [switch]$Resume)
$ErrorActionPreference = 'Stop'
$tag = "v$Version"
$dist = Join-Path (Split-Path $PSScriptRoot) 'dist'
$xpi = "$dist\Draft-Firefox-$Version.xpi"
$tags = git ls-remote --tags origin "refs/tags/$tag"
Assert-Success 'Check remote tags'
if ($tags) { throw "Tag $tag already exists. Check GitHub for an incomplete draft release." }
web-ext lint --source-dir $Source
Assert-Success 'Firefox lint'
if (!$Resume) {
    git commit -m "Release $tag" -- chrome/manifest.json extension/manifest.json
    Assert-Success 'Commit version'
}
$revision = git rev-parse HEAD
Assert-Success 'Read release revision'
if (!$Resume -or !(Test-Path -LiteralPath $xpi)) {
    $oldKey, $oldSecret = $env:WEB_EXT_API_KEY, $env:WEB_EXT_API_SECRET
    try {
        if (Test-Path .env.firefox.local) {
            foreach ($line in Get-Content .env.firefox.local) {
                if ($line -match '^\s*(API_KEY|API_SECRET)\s*=\s*(.+)$') {
                    $name = 'WEB_EXT_' + $Matches[1]
                    if (![Environment]::GetEnvironmentVariable($name)) {
                        [Environment]::SetEnvironmentVariable($name,$Matches[2].Trim().Trim('"',"'"))
                    }
                }
            }
        }
        if (!$env:WEB_EXT_API_KEY -or !$env:WEB_EXT_API_SECRET) { throw 'Missing Mozilla credentials. See docs/releases.md.' }
        $output = New-Item -ItemType Directory (Join-Path $dist ([guid]::NewGuid().ToString()))
        web-ext sign --channel unlisted --source-dir $Source --artifacts-dir $output.FullName --approval-timeout 900000
        Assert-Success 'Mozilla signing'
        $signed = @(Get-ChildItem -LiteralPath $output.FullName -Filter '*.xpi')
        if ($signed.Count -ne 1) { throw 'No unique signed XPI returned. Check Mozilla approval status.' }
        Move-Item -LiteralPath $signed[0].FullName -Destination $xpi -Force
        Remove-Item -LiteralPath $output.FullName -Recurse -Force
    } finally {
        $env:WEB_EXT_API_KEY, $env:WEB_EXT_API_SECRET = $oldKey, $oldSecret
    }
}
Add-Type -AssemblyName System.IO.Compression.FileSystem
$archive = [IO.Compression.ZipFile]::OpenRead($xpi)
try {
    $reader = [IO.StreamReader]::new($archive.GetEntry('manifest.json').Open())
    try { $manifest = $reader.ReadToEnd() | ConvertFrom-Json } finally { $reader.Dispose() }
    if ($manifest.version -ne $Version -or $manifest.browser_specific_settings.gecko.id -ne 'draft@local.dev' -or
        !$archive.GetEntry('META-INF/mozilla.rsa')) { throw 'Unexpected XPI identity, version or signature files.' }
} finally { $archive.Dispose() }

git push origin HEAD:main
Assert-Success 'Push release commit'
gh release create $tag "$dist\Draft-Windows-x64.zip" "$dist\Draft-Chrome.zip" $xpi --target $revision --title "Draft $tag" --generate-notes --latest
Assert-Success 'Create GitHub release'
