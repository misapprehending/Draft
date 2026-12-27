param([string]$ChromeStoreId)
$ErrorActionPreference = 'Stop'
$bin = Join-Path $env:ProgramFiles 'Draft'
$key = 'HKCU:\Software\Google\Chrome\NativeMessagingHosts\draft_host'
$path = "$bin\chrome_host.json"
if ((Test-Path $key) -and (Get-Item $key).GetValue('') -ne $path) { throw 'Unexpected Chrome registry target' }
$origins = @('chrome-extension://fmpjgcbhlkpcfgdfmjhmnllhppjnhikn/')
if ($ChromeStoreId) {
    if ($ChromeStoreId -cnotmatch '^[a-p]{32}$') { throw 'Invalid Chrome extension ID' }
    $origins += "chrome-extension://$ChromeStoreId/"
}
$manifest = @{
    name='draft_host'
    description='Draft native messaging bridge'
    type='stdio'
    path="$bin\shim.exe"
    allowed_origins=$origins
}
[IO.File]::WriteAllText($path, ($manifest | ConvertTo-Json))
New-Item -Path $key -Force | Out-Null
Set-Item -Path $key -Value $path
