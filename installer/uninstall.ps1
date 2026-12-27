#Requires -RunAsAdministrator
$ErrorActionPreference = 'Stop'
$key = 'HKCU:\Software\Mozilla\NativeMessagingHosts\draft_host'
$bin = Join-Path $env:ProgramFiles 'Draft'
$chromeKey = 'HKCU:\Software\Google\Chrome\NativeMessagingHosts\draft_host'
if (Test-Path $chromeKey) {
    if ((Get-Item $chromeKey).GetValue('') -ne "$bin\chrome_host.json") { throw 'Unexpected Chrome registry target' }
    Remove-Item -LiteralPath $chromeKey
}
if (Test-Path $key) {
    if ((Get-Item $key).GetValue('') -ne "$bin\draft_host.json") { throw 'Unexpected registry target' }
    Remove-Item -LiteralPath $key
}
$service = Get-CimInstance Win32_Service -Filter "Name='DraftService'"
if ($service) {
    if ($service.PathName.Trim('"') -ne "$bin\daemon.exe") { throw 'Unexpected service path' }
    Stop-Service DraftService
    & sc.exe delete DraftService
    if ($LASTEXITCODE) { throw 'Service removal failed' }
}
if (Test-Path -LiteralPath $bin) {
    if ((Get-Item -LiteralPath $bin).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Unexpected link' }
    foreach ($file in 'daemon.exe','shim.exe','draft_host.json','chrome_host.json') {
        $path = Join-Path $bin $file
        if (Test-Path -LiteralPath $path -PathType Leaf) { Remove-Item -LiteralPath $path }
    }
    if (!(Get-ChildItem -Force -LiteralPath $bin)) { Remove-Item -LiteralPath $bin }
}
Write-Output 'Retained config, staging, history and downloads. Remove the browser extensions separately.'
