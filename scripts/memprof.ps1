<#
.SYNOPSIS
Runs an isolated, profiled aibo and archives what it recorded.

.DESCRIPTION
Builds aibo with the memprof tag (and the aibo-memprof tool) into a new run
directory, starts it on a data directory of its own, and samples its memory
there. Interactively, or through -Commands, it marks phases and takes heap
snapshots; with -Scenario it seeds fixed data and lets aibo run the memory
scenarios by itself. At the end, or when interrupted (Ctrl+C), it stops the
aibo it started (and only that one), writes run.json, the HTML report and a
zip of the results. Nothing of the user's own aibo data is read or written.
See docs/memory-profiling.md.

.EXAMPLE
pwsh scripts/memprof.ps1
Interactive: type "p <name>" to mark a phase, "s <name>" / "sg <name>" for a
heap snapshot without / with a GC first, "q" to quit and archive.

.EXAMPLE
powershell -File scripts/memprof.ps1 -Scenario all -Name baseline
Runs every memory scenario on fixed data, then archives.
#>
param(
	# The scenarios to run ("all", or names separated by commas); none
	# runs interactively.
	[string]$Scenario = '',
	# The sampling interval (a Go duration); 5s, or 1s for scenarios.
	[string]$Interval = '',
	# Scenarios: collect garbage before each scenario's snapshot, or never.
	[ValidateSet('snapshot', 'none')][string]$Gc = 'snapshot',
	# Where the run directories go; build/memprof in the repository by default.
	[string]$OutDir = '',
	# A name added to the run directory's.
	[string]$Name = '',
	# The diagnostic listener's port; 0 lets aibo pick a free one.
	[int]$Port = 0,
	# Commands to run instead of asking, separated by commas: "phase <name>",
	# "snapshot <name>", "snapshot-gc <name>", "wait <seconds>", "quit".
	[string[]]$Commands = @(),
	# A built profiling aibo to run instead of building one.
	[string]$Exe = '',
	# A built aibo-memprof to use instead of building one.
	[string]$Tool = '',
	# Skip the HTML report.
	[switch]$NoReport,
	# How long a scenario run may take before it is stopped as incomplete.
	[int]$TimeoutSec = 900
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 3
$repo = Split-Path -Parent $PSScriptRoot
if (-not $OutDir) { $OutDir = Join-Path $repo 'build/memprof' }
if (-not $Interval) { if ($Scenario) { $Interval = '1s' } else { $Interval = '5s' } }
# Loopback requests never go through a proxy.
[System.Net.WebRequest]::DefaultWebProxy = New-Object System.Net.WebProxy

$bytes = New-Object byte[] 3
(New-Object System.Random).NextBytes($bytes)
$runId = (Get-Date).ToUniversalTime().ToString('yyyyMMdd-HHmmss') + '-' + (($bytes | ForEach-Object { $_.ToString('x2') }) -join '')
$dirName = $runId
if ($Name) { $dirName = "$runId-$($Name -replace '[^A-Za-z0-9._-]', '_')" }
$runDir = Join-Path $OutDir $dirName
if (Test-Path $runDir) { throw "The run directory $runDir exists: runs never overwrite one another." }
New-Item -ItemType Directory -Path $runDir | Out-Null
$runDir = (Resolve-Path $runDir).Path
$dataDir = Join-Path $runDir 'data'

# phases, snapshots and snapshot_failures are counted from phases.csv at
# the end, whoever marked them (the commands here, or the scenarios);
# requests_failed are the snapshot commands aibo refused or did not answer
# (a refused name is not on the timeline).
$state = [ordered]@{
	run_id = $runId; status = 'starting'; reason = ''; started = (Get-Date).ToString('o'); ended = $null
	scenario = $Scenario; gc_policy = $Gc; interval = $Interval; port = $Port; pid = $null; exit_code = $null
	phases = 0; snapshots = 0; snapshot_failures = 0; requests_failed = 0; archive = $null; report = $null
}
$utf8 = New-Object System.Text.UTF8Encoding $false
function Save-State {
	[System.IO.File]::WriteAllText((Join-Path $runDir 'run.json'), ($state | ConvertTo-Json), $utf8)
}
Save-State

$proc = $null
$stdout = $null
$stderr = $null
$addr = $null
$saved = @{}
$interrupted = $true

function Invoke-Control([string]$path) {
	Invoke-RestMethod -Method Post -Uri "http://$addr$path" -Headers @{ 'X-Aibo-Memprof' = '1' } -TimeoutSec 120
}

function Invoke-RunCommand([string]$line) {
	$parts = @($line.Trim() -split '\s+', 2)
	$verb = $parts[0]
	$arg = ''
	if ($parts.Count -gt 1) { $arg = $parts[1].Trim() }
	switch -Regex ($verb) {
		'^(p|phase)$' {
			if (-not $arg) { Write-Warning 'A phase needs a name.'; return $true }
			$p = Invoke-Control "/memprof/phase?name=$([uri]::EscapeDataString($arg))"
			Write-Host "phase '$arg' at $($p.ElapsedMS) ms (sample $($p.SampleSeq))"
		}
		'^(s|snapshot|sg|snapshot-gc)$' {
			$gc = '0'
			if ($verb -in @('sg', 'snapshot-gc')) { $gc = '1' }
			if (-not $arg) { Write-Warning 'A snapshot needs a name.'; return $true }
			try {
				$m = Invoke-Control "/memprof/snapshot?name=$([uri]::EscapeDataString($arg))&gc=$gc"
				Write-Host "snapshot $($m.file) (gc first: $($m.gc))"
			} catch {
				$state.requests_failed++
				$detail = ''
				if ($_.ErrorDetails) { $detail = $_.ErrorDetails.Message }
				Write-Warning "snapshot failed: $($_.Exception.Message) $detail"
			}
		}
		'^wait$' { Start-Sleep -Seconds ([double]$arg) }
		'^(q|quit)$' { return $false }
		'^interrupt$' { throw 'interrupted' } # as Ctrl+C, for tests
		default { Write-Warning "Unknown command '$line': p <name>, s <name>, sg <name>, q" }
	}
	Save-State
	return $true
}

try {
	# A port asked for must be free: never talk to another instance.
	if ($Port -ne 0) {
		$probe = New-Object System.Net.Sockets.TcpListener ([System.Net.IPAddress]::Loopback), $Port
		try { $probe.Start() } catch { throw "Port $Port is in use (another aibo, or another program): choose another, or 0 for a free one." }
		$probe.Stop()
	}

	if (-not $Exe -or ($Scenario -and -not $Tool) -or (-not $NoReport -and -not $Tool)) {
		$saved['CGO_ENABLED'] = $env:CGO_ENABLED
		$env:CGO_ENABLED = '0'
		Push-Location $repo
		try {
			if (-not $Exe) {
				$Exe = Join-Path $runDir 'bin/aibo.exe'
				Write-Host 'building aibo (-tags memprof)...'
				& go build -tags memprof -o $Exe ./cmd/aibo
				if ($LASTEXITCODE -ne 0) { throw 'Building aibo failed.' }
			}
			if (-not $Tool) {
				$Tool = Join-Path $runDir 'bin/aibo-memprof.exe'
				& go build -o $Tool ./cmd/aibo-memprof
				if ($LASTEXITCODE -ne 0) { throw 'Building aibo-memprof failed.' }
			}
		} finally { Pop-Location }
	}

	if ($Scenario) {
		& $Tool seed -dir $dataDir
		if ($LASTEXITCODE -ne 0) { throw 'Seeding the scenario data failed.' }
	}

	$vars = [ordered]@{
		AIBO_DATA_DIR = $dataDir; AIBO_MEMPROF_DIR = $runDir; AIBO_MEMPROF_RUN = $runId; AIBO_MEMPROF_INTERVAL = $Interval
		AIBO_MEMPROF_ADDR = "127.0.0.1:$Port"; AIBO_MEMPROF_SCENARIO = $Scenario; AIBO_MEMPROF_GC = $Gc; AIBO_DEMO = ''
	}
	foreach ($k in $vars.Keys) {
		if (-not $saved.ContainsKey($k)) { $saved[$k] = [Environment]::GetEnvironmentVariable($k) }
		[Environment]::SetEnvironmentVariable($k, $vars[$k])
	}
	# Started hidden, with no console window of its own, and its output
	# taken in memory: stdout is dropped; stderr is kept only to tell why a
	# run that is not complete ended (logs/, never archived).
	$psi = New-Object System.Diagnostics.ProcessStartInfo
	$psi.FileName = $Exe
	$psi.WorkingDirectory = $runDir
	$psi.UseShellExecute = $false
	$psi.CreateNoWindow = $true
	$psi.RedirectStandardInput = $true
	$psi.RedirectStandardOutput = $true
	$psi.RedirectStandardError = $true
	$proc = [System.Diagnostics.Process]::Start($psi)
	$proc.StandardInput.Close()
	$stdout = $proc.StandardOutput.ReadToEndAsync()
	$stderr = $proc.StandardError.ReadToEndAsync()
	$state.pid = $proc.Id
	$state.status = 'running'
	Save-State

	# The endpoint it writes, checked against this run: never another's.
	$endpoint = Join-Path $runDir 'endpoint.json'
	$deadline = (Get-Date).AddSeconds(60)
	while (-not (Test-Path $endpoint)) {
		if ($proc.HasExited) { throw "aibo exited at start (code $($proc.ExitCode)): see logs\aibo.stderr.log in $runDir" }
		if ((Get-Date) -gt $deadline) { throw 'aibo did not start its listener within 60 s.' }
		Start-Sleep -Milliseconds 100
	}
	$ep = Get-Content -Raw $endpoint | ConvertFrom-Json
	if ($ep.run_id -ne $runId -or $ep.pid -ne $proc.Id) { throw "endpoint.json names another instance (run $($ep.run_id), pid $($ep.pid))." }
	$addr = $ep.addr
	$info = Invoke-RestMethod -Uri "http://$addr/memprof/info" -TimeoutSec 30
	if ($info.run_id -ne $runId -or $info.pid -ne $proc.Id) { throw "$addr answers as another instance (run $($info.run_id), pid $($info.pid))." }
	Write-Host "aibo $($proc.Id) is sampled into $runDir, listening on $addr"

	if ($Scenario) {
		Write-Host "running scenarios '$Scenario' (GC policy $Gc); aibo quits when they are done"
		if (-not $proc.WaitForExit($TimeoutSec * 1000)) { throw "The scenarios took over $TimeoutSec s." }
	} elseif ($Commands.Count -gt 0) {
		# powershell -File passes "a,b" as one string: commas separate too.
		foreach ($c in @($Commands | ForEach-Object { $_ -split ',' } | Where-Object { $_.Trim() })) {
			if ($proc.HasExited) { break }
			if (-not (Invoke-RunCommand $c)) { break }
		}
	} else {
		Write-Host 'p <name>: mark a phase   s <name>: snapshot   sg <name>: snapshot after a GC   q: quit and archive'
		while (-not $proc.HasExited) {
			$line = Read-Host 'memprof'
			if ($proc.HasExited) { break }
			if ($line -and -not (Invoke-RunCommand $line)) { break }
		}
	}
	if (-not $proc.HasExited) {
		Invoke-Control '/memprof/quit' | Out-Null
		if (-not $proc.WaitForExit(30000)) { throw 'aibo did not quit within 30 s.' }
	}
	$interrupted = $false
} catch {
	$state.reason = $_.Exception.Message
	Write-Warning $state.reason
} finally {
	# Only what this run started is stopped; its data stays.
	if ($proc -and -not $proc.HasExited) {
		try { Invoke-Control '/memprof/quit' | Out-Null } catch {}
		if (-not $proc.WaitForExit(15000)) {
			& taskkill.exe /T /F /PID $proc.Id 2>&1 | Out-Null
			$proc.WaitForExit(5000) | Out-Null
		}
	}
	if ($proc) { $state.exit_code = $proc.ExitCode }
	foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }

	$meta = $null
	if (Test-Path (Join-Path $runDir 'meta.json')) { $meta = Get-Content -Raw (Join-Path $runDir 'meta.json') | ConvertFrom-Json }
	if ($interrupted) {
		if (-not $proc) { $state.status = 'failed' } else { $state.status = 'incomplete' }
		if (-not $state.reason) { $state.reason = 'interrupted' }
	} elseif (-not $meta -or $meta.status -eq 'running') {
		$state.status = 'incomplete'; $state.reason = 'aibo did not stop its sampling normally'
	} elseif ($meta.status -ne 'complete') {
		$state.status = 'incomplete'; $state.reason = "samples lost: $($meta.dropped) dropped, $($meta.write_failures) failed to write"
	} else {
		$state.status = 'complete'
	}
	# The counts are what the timeline holds, whoever marked them: a
	# phase is a mark or a stage started; a snapshot's failure is a fail
	# named "snapshot <name>" (TakeSnapshot).
	$phasesCsv = Join-Path $runDir 'phases.csv'
	if (Test-Path $phasesCsv) {
		$rows = @(Import-Csv $phasesCsv)
		$state.phases = @($rows | Where-Object { $_.kind -in @('mark', 'start') }).Count
		$state.snapshots = @($rows | Where-Object { $_.kind -eq 'snapshot' }).Count
		$state.snapshot_failures = @($rows | Where-Object { $_.kind -eq 'fail' -and $_.name -like 'snapshot *' }).Count
	}
	# aibo's output is not kept: it can hold what a user or an Agent said.
	# Only when the run is not complete is stderr written, to say why, in
	# logs/, which is never archived.
	if ($stdout) { $null = $stdout.Wait(5000) }
	if ($stderr -and $stderr.Wait(5000) -and $state.status -ne 'complete' -and $stderr.Result) {
		New-Item -ItemType Directory -Force -Path (Join-Path $runDir 'logs') | Out-Null
		[System.IO.File]::WriteAllText((Join-Path $runDir 'logs/aibo.stderr.log'), $stderr.Result, $utf8)
	}
	$stdout = $null; $stderr = $null
	if ($Scenario -and $state.status -eq 'complete') {
		$sc = $null
		if (Test-Path (Join-Path $runDir 'scenarios.json')) { $sc = Get-Content -Raw (Join-Path $runDir 'scenarios.json') | ConvertFrom-Json }
		$failed = @()
		if ($sc) { $failed = @($sc.results | Where-Object { $_.status -ne 'passed' } | ForEach-Object { $_.name }) }
		if (-not $sc -or -not $sc.complete -or $failed.Count -gt 0) { $state.status = 'incomplete'; $state.reason = "scenarios not passed: $($failed -join ', ')" }
	}
	$state.ended = (Get-Date).ToString('o')
	if ($meta -and -not $NoReport -and $Tool) {
		& $Tool report $runDir | Out-Null
		if ($LASTEXITCODE -eq 0) { $state.report = 'report.html' }
	}
	Save-State
	# Never archived: the build, the run's data, and any output log.
	$archivable = { $_.Name -notin @('bin', 'data', 'logs') -and $_.Extension -notin @('.zip', '.log') }
	$items = Get-ChildItem $runDir | Where-Object $archivable
	if ($items) {
		$zip = Join-Path $runDir "$dirName.zip"
		$state.archive = Split-Path -Leaf $zip
		Save-State
		$items = Get-ChildItem $runDir | Where-Object $archivable
		Compress-Archive -Path $items.FullName -DestinationPath $zip
	}
	Write-Host "run $runId $($state.status)$(if ($state.reason) { ': ' + $state.reason }) -> $runDir"
}
if ($state.status -eq 'complete') { exit 0 }
exit 1
