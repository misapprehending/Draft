# Exercise the upgrade function against disposable binaries and registry keys.
$ErrorActionPreference = 'Stop'
$source = Get-Content "$PSScriptRoot\..\site\public\install.ps1" -Raw
$ast = [scriptblock]::Create($source).Ast
$fn = $ast.Find({param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq 'Update-Draft'},$true)
$root = New-Item -ItemType Directory -Path "$env:TEMP\DraftTest-$([guid]::NewGuid())"
$keyRoot = "HKCU:\Software\DraftTest-$([guid]::NewGuid())"
$code = $fn.Extent.Text.Replace('$env:ProgramFiles','$root').Replace('C:\ProgramData\Draft\config.json',"$root\config.json").Replace('HKCU:\Software',$keyRoot)
if ($code.Contains('HKCU:\Software\Google') -or $code.Contains('HKCU:\Software\Mozilla')) { throw 'Unexpected registry path' }
. ([scriptblock]::Create($code))
$script:state = 'Running'
$script:stops = 0
function Get-CimInstance { @{PathName="$root\Draft\daemon.exe"; StartName='LocalSystem'; State=$script:state} }
function Get-Service { @{Status=$script:state} }
function Stop-Service { $script:state = 'Stopped'; $script:stops++ }
function Start-Service { $script:state = 'Running' }
function Read-DraftStatus {
    if ($script:failHealth -and $script:stops) { throw 'Simulated health check failure' }
    @{Jobs=@(@{State=$script:job})}
}
function Get-DraftHash($Path) {
    if (Test-Path -LiteralPath $Path) { (Get-FileHash -LiteralPath $Path).Hash }
}
function Assert-Result($ok) { if (!$ok) { throw "Failed assertion at $($MyInvocation.ScriptLineNumber)" } }
try {
    New-Item -ItemType Directory "$root\Draft","$root\dist","$root\staging" | Out-Null
    @{owner_sid=[Security.Principal.WindowsIdentity]::GetCurrent().User.Value; staging_dir="$root\staging"} | ConvertTo-Json | Set-Content "$root\config.json"
    '[]' | Set-Content "$root\staging\history.json"
    '{}' | Set-Content "$root\staging\settings.json"
    'existing' | Set-Content "$root\Draft\draft_host.json"
    foreach ($file in 'daemon.exe','shim.exe') {
        'old' | Set-Content "$root\Draft\$file"
        'new' | Set-Content "$root\dist\$file"
    }
    $script:job = 'running'
    try { Update-Draft $root; throw 'Expected refusal' } catch {
        if ($_.Exception.Message -notlike 'Finish or dismiss*') { throw }
    }
    Assert-Result ($script:stops -eq 0)
    $script:job = 'complete'
    $script:failHealth = $true
    try { Update-Draft $root; throw 'Expected rollback' } catch {
        if ($_.Exception.Message -ne 'Simulated health check failure') { throw }
    }
    Assert-Result ($script:state -eq 'Running')
    Assert-Result (!(Test-Path "$root\Draft\chrome_host.json"))
    $script:failHealth = $false
    foreach ($file in 'daemon.exe','shim.exe') {
        Assert-Result ((Get-Content "$root\Draft\$file") -eq 'old')
        'new' | Set-Content "$root\dist\$file"
    }
    Update-Draft $root
    Assert-Result ((Get-Content "$root\Draft\draft_host.json") -eq 'existing')
    Assert-Result ((Get-Content "$root\Draft\chrome_host.json" -Raw | ConvertFrom-Json).path -eq "$root\Draft\shim.exe")
    foreach ($file in 'daemon.exe','shim.exe') {
        Assert-Result ((Get-Content "$root\Draft\$file") -eq 'new')
        'new' | Set-Content "$root\dist\$file"
    }
    Update-Draft $root
    Assert-Result ($script:stops -eq 3)
    Write-Host 'Active job refusal, rollback, upgrade and repeat run passed.'
} finally {
    if (Test-Path -LiteralPath $keyRoot) { Remove-Item -LiteralPath $keyRoot -Recurse -Force }
    Remove-Item -LiteralPath $root.FullName -Recurse -Force
}
