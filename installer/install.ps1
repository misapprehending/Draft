#Requires -RunAsAdministrator
param(
  [string]$DownloadsDir = (Join-Path ([Environment]::GetFolderPath('UserProfile')) 'Downloads'),
  [string]$StagingDir = 'C:\ProgramData\Draft\staging',
  [ValidatePattern('^[a-p]{32}$')][string]$ChromeStoreId
)
$ErrorActionPreference = 'Stop'
if ($ChromeStoreId -and $ChromeStoreId -cnotmatch '^[a-p]{32}$') { throw 'Invalid Chrome extension ID' }
$bin = Join-Path $env:ProgramFiles 'Draft'
$data = 'C:\ProgramData\Draft'
$owner = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$chromeKey = 'HKCU:\Software\Google\Chrome\NativeMessagingHosts\draft_host'
$key = 'HKCU:\Software\Mozilla\NativeMessagingHosts\draft_host'
function Invoke-DraftSc {
    & sc.exe @args
    if ($LASTEXITCODE) { throw "sc.exe failed ($LASTEXITCODE)" }
}
function Set-DraftAcl([string]$Folder) {
    $acl = New-Object System.Security.AccessControl.DirectorySecurity
    $acl.SetAccessRuleProtection($true,$false)
    foreach ($id in 'S-1-5-18','S-1-5-32-544') {
        $sid = [Security.Principal.SecurityIdentifier]::new($id)
        $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new($sid,'FullControl','ContainerInherit,ObjectInherit','None','Allow'))
    }
    $acl.SetOwner([Security.Principal.SecurityIdentifier]::new('S-1-5-32-544'))
    Set-Acl -LiteralPath $Folder -AclObject $acl
}
function Assert-DraftDirectory([string]$Path) {
    if ($Path -notmatch '^[A-Za-z]:\\' -or [IO.DriveInfo]::new($Path.Substring(0,1)).DriveFormat -ne 'NTFS' -or [IO.DriveInfo]::new($Path.Substring(0,1)).DriveType -ne 'Fixed') {
        throw 'Use absolute local NTFS paths'
    }
    for ($p=$Path; $p; $p=Split-Path -Parent $p) {
        if ((Test-Path -LiteralPath $p) -and ((Get-Item -Force -LiteralPath $p).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw "Use a physical directory without junctions: $p"
        }
    }
}
if ((Get-Service DraftService -ErrorAction SilentlyContinue) -or (Test-Path $key) -or (Test-Path $chromeKey)) { throw 'Existing Draft registration found. Uninstall first.' }
foreach ($n in 'daemon','shim') {
    if (!(Test-Path "$PSScriptRoot\..\dist\$n.exe")) { throw 'Run build.ps1 first' }
}
$StagingDir = [IO.Path]::GetFullPath($StagingDir).TrimEnd('\')
$DownloadsDir = [IO.Path]::GetFullPath($DownloadsDir).TrimEnd('\')
foreach ($dir in $DownloadsDir,$StagingDir,$bin,$data) { Assert-DraftDirectory $dir }
if (!(Test-Path -LiteralPath $DownloadsDir -PathType Container)) { throw 'Downloads folder must already exist' }
if ($StagingDir -notmatch '^[a-z]:\\(?:ProgramData\\)?Draft\\staging$') {
    throw 'Use a dedicated drive:\Draft\staging or drive:\ProgramData\Draft\staging directory'
}
$stageRoot = Split-Path -Parent $StagingDir
$roots = @($data,$stageRoot) | Select-Object -Unique
foreach ($dir in @($roots)+@($bin)) {
    if (Test-Path -LiteralPath $dir) { throw "Refusing to replace existing $dir. Review and move it aside first." }
}
foreach ($dir in $roots) {
    New-Item -ItemType Directory -Path $dir | Out-Null
    Set-DraftAcl $dir
}
New-Item -ItemType Directory -Path $StagingDir | Out-Null
New-Item -ItemType Directory -Path $bin | Out-Null
foreach ($n in 'daemon','shim') { Copy-Item "$PSScriptRoot\..\dist\$n.exe" $bin }
$utf8 = [Text.UTF8Encoding]::new($false)
$config = @{owner_sid=$owner;downloads_dir=$DownloadsDir;staging_dir=$StagingDir}
[IO.File]::WriteAllText("$data\config.json",($config | ConvertTo-Json),$utf8)
$manifest = Get-Content "$PSScriptRoot\draft_host.json" -Raw | ConvertFrom-Json
$manifest.path = "$bin\shim.exe"
[IO.File]::WriteAllText("$bin\draft_host.json",($manifest | ConvertTo-Json),$utf8)
& "$PSScriptRoot\chrome-host.ps1" -ChromeStoreId $ChromeStoreId
# New-Service preserves the embedded executable quotes on Windows PowerShell 5.1 as well as PowerShell 7.
New-Service -Name DraftService -BinaryPathName ('"'+$bin+'\daemon.exe"') -StartupType Automatic | Out-Null
Invoke-DraftSc description DraftService 'Draft download manager'
Start-Service DraftService
New-Item -Path $key -Force | Out-Null
Set-Item -Path $key -Value "$bin\draft_host.json"
Get-Service DraftService
