# Shared runner for the Windows investigation scripts (PowerShell 7).
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function New-ProbeSuite([string]$Name, [switch]$SkipLargeLayouts, [switch]$SkipHeldText) {
    if (!$IsWindows) { throw 'These probes require Windows.' }
    $repo = Split-Path $PSScriptRoot
    $dir = Join-Path $repo "build/memprof-investigation/$Name-$([guid]::NewGuid().ToString('N'))"
    if ($env:AIBO_INVESTIGATION_SUITE) { $dir = $env:AIBO_INVESTIGATION_SUITE }
    New-Item -ItemType Directory -Path $dir | Out-Null
    Write-Host $dir
    Push-Location $repo
    try {
        $flags = @()
        if ($SkipLargeLayouts -or $SkipHeldText) {
            # Build-only control. Leave the module cache and normal build untouched.
            $module = go list -m -f '{{.Dir}}' github.com/egoist/mygo
            if ($LASTEXITCODE) { throw 'Cannot locate MyGO' }
            $src = Join-Path $module 'internal/text/layout.go'
            $body = Get-Content -Raw -LiteralPath $src
            $needle = 'if c.bytes <= maxLayoutBytes || c.bytes <= maxLargeLayoutBytes && s.roomBesideLive(c.bytes) {'
            if ($body.Split($needle,[StringSplitOptions]::None).Length -ne 2) { throw 'MyGO cache policy changed' }
            Copy-Item -LiteralPath $module -Destination "$dir/mygo" -Recurse
            $copy = Get-Item "$dir/mygo/internal/text/layout.go"
            $copy.IsReadOnly = $false
            if ($SkipLargeLayouts) {
                $body.Replace($needle,'if c.bytes <= maxLayoutBytes {') | Set-Content -LiteralPath $copy.FullName
            }
            if ($SkipHeldText) {
                $ui = Get-Item "$dir/mygo/ui/layoutcache.go"
                $ui.IsReadOnly = $false
                $source = Get-Content -LiteralPath $ui.FullName -Raw
                $line = 't.at[t.next] = l'
                if ($source.Split($line,[StringSplitOptions]::None).Length -ne 2) { throw 'MyGO node cache changed' }
                $source.Replace($line,'if len(p.Text) < 204800 { t.at[t.next] = l }') | Set-Content -LiteralPath $ui.FullName
            }
            Copy-Item go.mod "$dir/control.mod"
            Copy-Item go.sum "$dir/control.sum"
            go mod edit "-modfile=$dir/control.mod" "-replace=github.com/egoist/mygo=$dir/mygo"
            if ($LASTEXITCODE) { throw 'Failed to configure MyGO control' }
            $flags = @("-modfile=$dir/control.mod")
        }
        go build @flags -tags memprof -o "$dir/probe.exe" ./cmd/aibo
        if ($LASTEXITCODE) { throw 'Probe build failed' }
        if ($Name -eq 'retention') {
            @{SkipLargeLayouts=[bool]$SkipLargeLayouts; SkipHeldText=[bool]$SkipHeldText} | ConvertTo-Json | Set-Content "$dir/policy.json"
        }
        if ($Name -eq 'window') {
            go build -tags memprof -o "$dir/go-only.exe" ./cmd/aibo-memprobe
            if ($LASTEXITCODE) { throw 'Go baseline build failed' }
        }
        go list -m github.com/egoist/mygo | Set-Content "$dir/mygo.txt"
        if ($LASTEXITCODE) { throw 'Missing MyGO version' }
    } finally { Pop-Location }
    return $dir
}

function Invoke-MemoryProbe($Suite, $Kind, $Iteration, $Bytes = 0, $TimeoutSec = 60, $Resize = 0, $Sessions = 1,
    [ValidateSet('','default','free','gc','96MiB','64MiB')][string]$Release = '', [switch]$AgeHistory) {
    $id = "$Kind-$Bytes-$Iteration"
    if ($Release) { $id = "release-$Release" }
    $dir = Join-Path $Suite $id
    New-Item -ItemType Directory -Path "$dir/data" | Out-Null
    Write-Host $id
    $start = [Diagnostics.ProcessStartInfo]::new("$Suite/probe.exe")
    if ($Kind -eq 'go-only') { $start.FileName = "$Suite/go-only.exe" }
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardError = $true
    foreach ($key in @($start.Environment.Keys)) {
        if ($key -like 'AIBO_*') { [void]$start.Environment.Remove($key) }
    }
    $start.Environment['AIBO_MEMPROF_DIR'] = $dir
    $start.Environment['AIBO_DATA_DIR'] = "$dir\data"
    $start.Environment['AIBO_MEMPROF_RUN'] = $id
    $start.Environment['AIBO_MEMPROF_INTERVAL'] = '1s'
    $start.Environment['AIBO_MEMPROF_PROBE'] = $Kind
    $start.Environment['AIBO_MEMPROF_BYTES'] = "$Bytes"
    if ($Release) {
        [void]$start.Environment.Remove('GOMEMLIMIT')
        [void]$start.Environment.Remove('GOGC')
        $start.Environment['AIBO_MEMPROF_RELEASE'] = $Release
        if ($Release -in '64MiB','96MiB') {
            $start.Environment['GOMEMLIMIT'] = $Release
            $start.Environment['AIBO_MEMPROF_RELEASE'] = 'default'
        }
    }
    if ($Kind -eq 'stream') { $start.Environment['AIBO_MEMPROF_INTERVAL'] = '100ms' }
    if ($Resize) { $start.Environment['AIBO_MEMPROF_RESIZE'] = "$Resize" }
    if ($Kind -in 'aibo-empty','retention') { $start.Environment['AIBO_MEMPROF_SCENARIO'] = 'cold-start' }
    if ($Kind -eq 'retention') {
        $start.Environment['AIBO_MEMPROF_ROUNDS'] = "$Iteration"
        $start.Environment['AIBO_MEMPROF_SESSIONS'] = "$Sessions"
        $start.Environment['AIBO_MEMPROF_AGE_HISTORY'] = [int]$AgeHistory.IsPresent
    }
    $proc = [Diagnostics.Process]::Start($start)
    try {
        $err = $proc.StandardError.ReadToEndAsync()
        if (!$proc.WaitForExit(1000*$TimeoutSec)) { throw "Timeout $id" }
        if ($proc.ExitCode) { throw "Exit $($proc.ExitCode) $id $($err.Result)" }
        $info = Get-Content "$dir/probe.json" -Raw | ConvertFrom-Json
        $meta = Get-Content "$dir/meta.json" -Raw | ConvertFrom-Json
        if ($info.PID -ne $proc.Id -or $info.RunID -ne $id -or $meta.status -ne 'complete' -or
            $meta.pid -ne $proc.Id -or $meta.run_id -ne $id -or
            $info.Kind -ne $Kind) { throw "Incomplete or mismatched $id" }
        if ($Kind -eq 'retention') { return $dir }
        if ($Kind -eq 'stream') {
            if ($info.Bytes -ne 204800 -or $info.Chunks -ne $Bytes) { throw "Incomplete stream $id" }
            return $dir
        }
        if ($info.Bytes -ne $Bytes) { throw "Incorrect length $id" }
        $samples = Import-Csv "$dir/samples.csv"
        $row = [ordered]@{Kind=$Kind; Bytes=$Bytes; Iteration=$Iteration; Width=$info.Width; Height=$info.Height; DPI=$info.DPI; FontSize=$info.FontSize; SHA256=$info.SHA256}
        foreach ($phase in 'before','after') {
            $regions = Get-Content "$dir/regions-$phase.json" -Raw | ConvertFrom-Json
            if ($regions.PID -ne $proc.Id -or $regions.RunID -ne $id -or $regions.Phase -ne $phase) { throw "Mismatched regions $id" }
            if ($regions.Error) { throw $regions.Error }
            $s = $samples[$regions.SampleSeq]
            if ($s.proc_pid -ne "$($proc.Id)" -or !$s.proc_private_bytes -or $s.seq -ne "$($regions.SampleSeq)") { throw "Missing sample $id" }
            if ($Kind -like 'aibo-*' -and ($s.wb_messages -ne '0' -or $s.wb_active_agents -ne '0' -or $s.wb_sessions_loaded -ne '0')) { throw "Nonempty workbench $id" }
            foreach ($metric in 'proc_private_bytes','proc_working_set_bytes','go_heap_alloc_bytes','go_sys_bytes','go_heap_released_bytes') {
                $row["${phase}_$metric"] = [long]$s.$metric
            }
            foreach ($type in 'Committed','Reserved','Free','Private','Mapped','Image') {
                $row["${phase}_region_$type"] = [long]$regions.Bytes.$type
            }
        }
        $row.Run = $dir
        [pscustomobject]$row
    } catch {
        $_.Exception.Message | Set-Content "$dir/failure.txt"
        throw
    } finally {
        if (!$proc.HasExited) { $proc.Kill(); $proc.WaitForExit() }
        $proc.Dispose()
    }
}

function Get-ProbeMedian($Values) {
    $v = @($Values | Sort-Object)
    if (!$v.Count) { return }
    ($v[[int][math]::Floor(($v.Count-1)/2)] + $v[[int][math]::Floor($v.Count/2)]) / 2
}
