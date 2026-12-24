param([string]$Python = 'python')
$ErrorActionPreference = 'Stop'
$base = Join-Path ([IO.Path]::GetTempPath()) ('photoprism-shortcut-test-' + [guid]::NewGuid().ToString('N'))
$root = Join-Path $base 'originals'
$spool = Join-Path $base 'spool'
New-Item -ItemType Directory -Path $root,$spool | Out-Null
$worker = Join-Path $PSScriptRoot 'duplicate-shortcuts.py'
$arguments = @('"{0}"' -f $worker) + @('--root', ('"{0}"' -f $root), '--spool', ('"{0}"' -f $spool))
$process = Start-Process $Python -ArgumentList $arguments -WindowStyle Hidden -PassThru

function Apply-TestCopies([string[]]$names) {
    $hash = (Get-FileHash -Algorithm SHA1 "$root/original.jpg").Hash.ToLowerInvariant()
    $pairs = @($names | ForEach-Object { @{Original='original.jpg'; Hash=$hash; Copy=$_} })
    $id = [guid]::NewGuid().ToString('N')
    @{Pairs=$pairs} | ConvertTo-Json -Depth 4 -Compress | Set-Content -Encoding utf8 "$spool/$id.tmp"
    Move-Item -LiteralPath "$spool/$id.tmp" -Destination "$spool/$id.request"
    $response = "$spool/$id.response"
    for ($i=0; $i -lt 50 -and !(Test-Path -LiteralPath $response); $i++) {
        if ($process.HasExited) { throw 'The Windows worker exited' }
        Start-Sleep -Milliseconds 200
    }
    return (Get-Content -LiteralPath $response -Raw | ConvertFrom-Json).Results
}

try {
    'synthetic photograph' | Set-Content -Encoding utf8 "$root/original.jpg"
    Copy-Item "$root/original.jpg" "$root/regular.jpg"
    Copy-Item "$root/original.jpg" "$root/with-stream.jpg"
    Set-Content -LiteralPath "$root/with-stream.jpg" -Stream 'Test' -Value 'private metadata'
    New-Item -ItemType HardLink -Path "$root/linked.jpg" -Target "$root/original.jpg" | Out-Null
    'changed' | Set-Content "$root/changed.jpg"
    Copy-Item "$root/original.jpg" "$root/conflict.jpg"
    'existing' | Set-Content "$root/conflict.jpg.lnk"
    $results = Apply-TestCopies @('regular.jpg', 'with-stream.jpg', 'linked.jpg', 'changed.jpg', 'conflict.jpg', '../outside.jpg')
    if ($results.Count -ne 6 -or $results[0].Status -ne 'replaced' -or $results[2].Status -ne 'replaced' -or
        $results[1].Reason -ne 'extra_streams' -or $results[3].Reason -ne 'content_changed' -or
        $results[4].Reason -ne 'shortcut_exists' -or $results[5].Reason -ne 'unsafe_path') {
        throw ('Unexpected Windows worker results ' + ($results | ConvertTo-Json -Compress))
    }
    $shell = New-Object -ComObject WScript.Shell
    foreach ($name in 'regular.jpg', 'linked.jpg') {
        if (Test-Path -LiteralPath "$root/$name") { throw "$name still exists" }
        if ($shell.CreateShortcut("$root/$name.lnk").TargetPath -ne "$root\original.jpg") { throw 'Incorrect shortcut target' }
    }
    $retry = Apply-TestCopies @('regular.jpg')
    if ($retry.Status -ne 'replaced' -or $retry.Bytes -ne 0) { throw 'A retry could not reconcile the shortcut' }
    'Windows shortcut checks passed'
} finally {
    if (!$process.HasExited) { Stop-Process -Id $process.Id }
    $resolved = (Resolve-Path -LiteralPath $base).Path
    if ($resolved -eq $base -and (Split-Path -Leaf $resolved) -like 'photoprism-shortcut-test-*') {
        Remove-Item -LiteralPath $resolved -Recurse -Force
    }
}
