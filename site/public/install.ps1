# Draft service bootstrap. Run in elevated 64-bit PowerShell as the browser user.
& {
    $ErrorActionPreference = 'Stop'
    $user = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
    if (!$user.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator) -or ![Environment]::Is64BitProcess) {
        throw 'Open 64-bit PowerShell as administrator under your browser account and try again.'
    }
    function Read-DraftStatus([string]$Shim) {
        $proc = New-Object System.Diagnostics.Process
        $proc.StartInfo.FileName = $Shim
        $proc.StartInfo.UseShellExecute = $false
        $proc.StartInfo.CreateNoWindow = $true
        $proc.StartInfo.RedirectStandardInput = $true
        $proc.StartInfo.RedirectStandardOutput = $true
        try {
            [void]$proc.Start()
            $bytes = [Text.Encoding]::UTF8.GetBytes('{"Op":"list"}')
            $proc.StandardInput.BaseStream.Write([BitConverter]::GetBytes($bytes.Length),0,4)
            $proc.StandardInput.BaseStream.Write($bytes,0,$bytes.Length)
            $proc.StandardInput.Close()
            $reader = [IO.BinaryReader]::new($proc.StandardOutput.BaseStream)
            $length = $reader.ReadInt32()
            if ($length -lt 1 -or $length -gt 1048576) { throw 'Invalid Draft status length.' }
            $reply = [Text.Encoding]::UTF8.GetString($reader.ReadBytes($length)) | ConvertFrom-Json
            if (!$reply.OK -or !$proc.WaitForExit(5000)) { throw 'DraftService did not respond.' }
            return $reply
        } finally { $proc.Dispose() }
    }

    function Get-DraftHash([string]$Path) {
        if (Test-Path -LiteralPath $Path -PathType Leaf) {
            return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash
        }
    }

    function Update-Draft([string]$Package) {
        $bin = Join-Path $env:ProgramFiles 'Draft'
        $config = 'C:\ProgramData\Draft\config.json'
        $service = Get-CimInstance Win32_Service -Filter "Name='DraftService'"
        if ($service.PathName.Trim('"') -ne "$bin\daemon.exe" -or $service.StartName -ne 'LocalSystem') {
            throw 'Unexpected DraftService registration. No changes made.'
        }
        $cfg = Get-Content -LiteralPath $config -Raw | ConvertFrom-Json
        if ($cfg.owner_sid -ne [Security.Principal.WindowsIdentity]::GetCurrent().User.Value) {
            throw 'Run the upgrade as the Windows account that installed Draft.'
        }
        $stage = $cfg.staging_dir
        if (!$stage) { $stage = 'C:\ProgramData\Draft\staging' }
        if (!(Test-Path -LiteralPath $stage -PathType Container)) { throw 'Draft staging directory is unavailable.' }
        $hosts = @{
            'draft_host.json' = 'HKCU:\Software\Mozilla\NativeMessagingHosts\draft_host'
            'chrome_host.json' = 'HKCU:\Software\Google\Chrome\NativeMessagingHosts\draft_host'
        }
        $files = @('daemon.exe','shim.exe') + @($hosts.Keys)
        foreach ($path in @($bin) + @($files | ForEach-Object { "$bin\$_" })) {
            if ((Test-Path -LiteralPath $path) -and ((Get-Item -LiteralPath $path -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
                throw "Refusing to update a linked path: $path"
            }
        }
        $missing = @()
        foreach ($name in $hosts.Keys) {
            $key = $hosts[$name]
            if (!(Test-Path -LiteralPath $key)) { $missing += $name }
            elseif ((Get-Item -LiteralPath $key).GetValue('') -ne "$bin\$name") { throw "Unexpected registration: $key" }
        }
        $changed = @('daemon.exe','shim.exe' | Where-Object {
            if (!(Test-Path -LiteralPath "$Package\dist\$_" -PathType Leaf)) { throw "Missing $_ in package." }
            (Get-DraftHash "$bin\$_") -ne (Get-DraftHash "$Package\dist\$_")
        })
        $restart = $changed.Count -gt 0
        $running = $service.State -eq 'Running'
        if (!$running -and $service.State -ne 'Stopped') { throw 'DraftService is changing state. Retry shortly.' }
        if ($restart -and $running) {
            $before = Read-DraftStatus "$bin\shim.exe"
            if ($before.Jobs | Where-Object { $_ -and $_.State -ne 'complete' }) {
                throw 'Finish or dismiss outstanding Draft jobs before updating.'
            }
        }
        # Private jobs do not appear in the regular list. Startup cleans transient directories.
        if (($restart -or !$running) -and (Get-ChildItem -LiteralPath $stage -Directory -Force |
            Where-Object { $_.Name -match '^(private|single)-[a-f0-9]{32}$' })) {
            throw 'Transient Draft data is present. Finish private and single-stream jobs before updating.'
        }

        $protected = @{}
        foreach ($path in $config,"$stage\settings.json","$stage\history.json") {
            $protected[$path] = Get-DraftHash $path
        }
        $newHosts = @($hosts.Keys | Where-Object { !(Test-Path -LiteralPath "$bin\$_") })
        if (!$restart -and !$missing.Count -and !$newHosts.Count -and $running) {
            $null = Read-DraftStatus "$bin\shim.exe"
            Write-Host 'Draft is already current and responding.'
            return
        }
        $backup = New-Item -ItemType Directory -Path "$env:ProgramFiles\Draft-backup-$([guid]::NewGuid())"
        foreach ($file in $files) {
            if (Test-Path -LiteralPath "$bin\$file") { Copy-Item -LiteralPath "$bin\$file" -Destination $backup.FullName }
        }
        Write-Host "Previous files saved in $($backup.FullName)"
        $created = @()
        $replaced = @()
        try {
            if ($restart -and $running) { Stop-Service DraftService -ErrorAction Stop }
            foreach ($file in $changed) {
                $next = "$Package\dist\$file"
                $expected = Get-DraftHash $next
                if (Test-Path -LiteralPath "$bin\$file") {
                    [IO.File]::Replace($next,"$bin\$file","$Package\$file.old")
                } else { [IO.File]::Move($next,"$bin\$file") }
                $replaced += $file
                if ((Get-DraftHash "$bin\$file") -ne $expected) { throw "Failed to verify $file." }
            }
            # Keep existing host manifests, including any custom Chrome Web Store origins.
            foreach ($name in $newHosts) {
                if ($name -eq 'draft_host.json') {
                    $manifest = Get-Content "$Package\installer\draft_host.json" -Raw | ConvertFrom-Json
                } else {
                    $manifest = @{name='draft_host'; description='Draft native messaging bridge'; type='stdio';
                        allowed_origins=@('chrome-extension://fmpjgcbhlkpcfgdfmjhmnllhppjnhikn/')}
                }
                $manifest.path = "$bin\shim.exe"
                [IO.File]::WriteAllText("$bin\$name",($manifest | ConvertTo-Json),[Text.UTF8Encoding]::new($false))
            }
            foreach ($name in $missing) {
                New-Item -Path $hosts[$name] -Force | Out-Null
                $created += $name
                Set-Item -LiteralPath $hosts[$name] -Value "$bin\$name"
            }
            if ($restart -or !$running) { Start-Service DraftService -ErrorAction Stop }
            $after = Read-DraftStatus "$bin\shim.exe"
            foreach ($path in $protected.Keys) {
                if ((Get-DraftHash $path) -ne $protected[$path]) { throw "File changed during upgrade: $path" }
            }
            Write-Host 'DraftService is responding. Configuration, settings and history verified.'
        } catch {
            $failure = $_
            Write-Warning "Upgrade failed. Restoring previous installation from $($backup.FullName)"
            if (($replaced.Count -or !$running) -and (Get-Service DraftService).Status -eq 'Running') { Stop-Service DraftService }
            foreach ($file in $replaced) {
                if (Test-Path -LiteralPath "$backup\$file") {
                    Copy-Item -LiteralPath "$backup\$file" -Destination "$bin\$file" -Force
                } elseif (Test-Path -LiteralPath "$bin\$file") { Remove-Item -LiteralPath "$bin\$file" }
            }
            foreach ($name in $created) { Remove-Item -LiteralPath $hosts[$name] }
            foreach ($name in $newHosts) {
                if (Test-Path -LiteralPath "$bin\$name") { Remove-Item -LiteralPath "$bin\$name" }
            }
            if ($running -and (Get-Service DraftService).Status -eq 'Stopped') { Start-Service DraftService }
            throw $failure
        }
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
    $temp = New-Item -ItemType Directory -Path (Join-Path $env:ProgramFiles ([guid]::NewGuid().ToString()))
    try {
        $zip = Join-Path $temp.FullName 'Draft.zip'
        Write-Host "Downloading Draft $($release.tag_name) for Windows x64..."
        Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $zip
        if ("sha256:$((Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash)" -ne $asset[0].digest) {
            throw 'SHA-256 verification failed. Installation stopped.'
        }
        Expand-Archive -LiteralPath $zip -DestinationPath "$temp\package"
        if (Get-Service DraftService -ErrorAction SilentlyContinue) {
            Update-Draft "$temp\package"
        } else {
            & "$temp\package\installer\install.ps1"
        }
        Write-Host "Draft $($release.tag_name) installed. Open the browser extension to check the connection."
    } finally {
        Remove-Item -LiteralPath $temp.FullName -Recurse -Force
    }
}
