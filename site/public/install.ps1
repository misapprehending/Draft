# Draft service bootstrap. Run in elevated 64-bit PowerShell as the browser user.
& {
    $ErrorActionPreference = 'Stop'
    $user = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
    if (!$user.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator) -or ![Environment]::Is64BitProcess) {
        throw 'Open 64-bit PowerShell as administrator under your browser account and try again.'
    }
    if (Get-Service DraftService -ErrorAction SilentlyContinue) {
        throw 'DraftService already exists. Finish active downloads and uninstall before reinstalling.'
    }
    $release = Invoke-RestMethod 'https://api.github.com/repos/misapprehending/Draft/releases/latest' -Headers @{'User-Agent'='Draft-Installer'}
    $asset = @($release.assets | Where-Object { $_.name -ceq 'Draft-Windows-x64.zip' -and $_.state -eq 'uploaded' })
    if ($asset.Count -ne 1 -or $release.tag_name -cnotmatch '^v\d+\.\d+\.\d+$') {
        throw 'No compatible Windows x64 release found.'
    }
    $url = "https://github.com/misapprehending/Draft/releases/download/$($release.tag_name)/Draft-Windows-x64.zip"
    if ($asset[0].browser_download_url -cne $url -or $asset[0].digest -notmatch '^sha256:[a-f0-9]{64}$') {
        throw 'Missing release digest or unexpected download URL.'
    }
    $temp = New-Item -ItemType Directory -Path (Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString()))
    try {
        $zip = Join-Path $temp.FullName 'Draft.zip'
        Write-Host "Downloading Draft $($release.tag_name) for Windows x64..."
        Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $zip
        if ("sha256:$((Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash)" -ne $asset[0].digest) {
            throw 'SHA-256 verification failed. Installation stopped.'
        }
        Expand-Archive -LiteralPath $zip -DestinationPath "$temp\package"
        & "$temp\package\installer\install.ps1"
        Write-Host 'Draft installed. Open the browser extension to check the connection.'
    } finally {
        Remove-Item -LiteralPath $temp.FullName -Recurse -Force
    }
}
