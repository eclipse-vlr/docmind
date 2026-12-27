# Resolve every path component, including junctions above the destination.
function Resolve-DocMindDirectory([string]$Path) {
    $item = Get-Item -LiteralPath $Path -Force
    if ($item -isnot [IO.DirectoryInfo]) { throw 'Expected a filesystem directory' }
    $parts = [Collections.Generic.Stack[string]]::new()
    while ($item.Parent) {
        $parts.Push($item.Name)
        $item = $item.Parent
    }
    foreach ($part in $parts) {
        $item = [IO.DirectoryInfo]::new([IO.Path]::Combine($item.FullName, $part))
        if ($item.LinkTarget) { $item = $item.ResolveLinkTarget($true) }
        if (!$item.Exists) { throw 'Backup directory unavailable' }
    }
    return $item
}

function Resolve-DocMindBackupDestination([string]$Destination) {
    $base = Resolve-DocMindDirectory $Destination
    $repo = Resolve-DocMindDirectory "$PSScriptRoot/.."
    if (!$base.Parent -or $base.FullName.Contains('"')) { throw 'Invalid backup destination' }
    for ($dir = $base; $dir; $dir = $dir.Parent) {
        if ($dir.FullName -eq $repo.FullName -or (Test-Path -LiteralPath (Join-Path $dir.FullName '.git'))) {
            throw 'Choose a private destination outside the repository'
        }
    }
    return $base.FullName
}
