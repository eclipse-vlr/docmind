#Requires -Version 7.4
[CmdletBinding(SupportsShouldProcess)]
param(
    [Parameter(Mandatory)][string]$Destination,
    [ValidatePattern('^[a-z0-9][a-z0-9_-]*$')][string]$Project='docmind',
    [ValidatePattern('^([01][0-9]|2[0-3]):[0-5][0-9]$')][string]$At='03:30'
)
$ErrorActionPreference='Stop'
if (!$IsWindows) { throw 'Windows Task Scheduler required' }
$path=(Resolve-Path -LiteralPath $Destination).Path
$repo=(Resolve-Path "$PSScriptRoot/..").Path
if ($path -eq $repo -or $path.StartsWith($repo+'\',[StringComparison]::OrdinalIgnoreCase) -or $path -eq [IO.Path]::GetPathRoot($path)) { throw 'Choose a private directory outside the repository' }
if (!(Test-Path -LiteralPath $path -PathType Container) -or $path.Contains('"')) { throw 'Invalid backup destination' }
$name="DocMind-backup-$Project"
$arguments='-NoLogo -NoProfile -NonInteractive -File "{0}" -Project "{1}" -Destination "{2}"' -f (Join-Path $PSScriptRoot 'backup.ps1'),$Project,$path.TrimEnd('\')
$action=New-ScheduledTaskAction -Execute (Join-Path $PSHOME 'pwsh.exe') -Argument $arguments
$trigger=New-ScheduledTaskTrigger -Daily -At ([datetime]::Today.Add([timespan]::ParseExact($At,'hh\:mm',[cultureinfo]::InvariantCulture)))
$settings=New-ScheduledTaskSettingsSet -MultipleInstances IgnoreNew -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([timespan]::Zero)
$user=New-ScheduledTaskPrincipal -UserId ([Security.Principal.WindowsIdentity]::GetCurrent().Name) -LogonType Interactive
if ($PSCmdlet.ShouldProcess($name,"Register daily backup at $At")) {
    Register-ScheduledTask -TaskName $name -Action $action -Trigger $trigger -Settings $settings -Principal $user
}
