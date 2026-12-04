<#
.SYNOPSIS
    Launches one bot process for each of the 8 local seeded teams (Alpha through Theta).

.DESCRIPTION
    Builds the Go bot binary once, then starts 8 bot processes against the game server.
    Each team writes logs to logs/bots/<Team>.log (already gitignored). Press Ctrl+C to
    stop all running bots cleanly, or pass -SeparateWindows to open a console per team.

.EXAMPLE
    .\run-all-bots.ps1
    Runs your smart bot (bot/) for all 8 teams against http://localhost:8080.

.EXAMPLE
    .\run-all-bots.ps1 -Mode spar
    Runs your smart bot as Team Alpha against 7 reference playbot/ opponents.

.EXAMPLE
    .\run-all-bots.ps1 -Server http://localhost:8080 -PlayingTicks 50 -SeparateWindows
    Opens 8 separate PowerShell windows so you can watch each team live.
#>
[CmdletBinding()]
param(
    [string]$Server = "http://localhost:8080",

    [ValidateSet("all-smart", "spar", "all-playbot")]
    [string]$Mode = "all-smart",

    [int]$PlayingTicks = 50,

    [ValidateSet("debug", "info", "warn", "error")]
    [string]$LogLevel = "info",

    [switch]$DryRun,

    [switch]$SeparateWindows
)

$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $MyInvocation.MyCommand.Path
$smartBotDir = Join-Path $repoRoot "bot"
$playbotDir = Join-Path $repoRoot "playbot"
$logDir = Join-Path $repoRoot "logs\bots"

# All 8 local seeded teams (SHA-256 verified against Liquibase changelogs 002, 005, 006).
$teams = @(
    @{ Name = "Team Alpha";   Slug = "team-alpha";   Key = "alpha-key-0000000100000000000000" }
    @{ Name = "Team Beta";    Slug = "team-beta";    Key = "beta-key-00000000200000000000000" }
    @{ Name = "Team Gamma";   Slug = "team-gamma";   Key = "gamma-key-0000000300000000000000" }
    @{ Name = "Team Delta";   Slug = "team-delta";   Key = "delta-key-0000000400000000000000" }
    @{ Name = "Team Epsilon"; Slug = "team-epsilon"; Key = "epsilon-key-00000050000000000000" }
    @{ Name = "Team Zeta";    Slug = "team-zeta";    Key = "zeta-key-00000006000000000000000" }
    @{ Name = "Team Eta";     Slug = "team-eta";     Key = "eta-key-000000007000000000000000" }
    @{ Name = "Team Theta";   Slug = "team-theta";   Key = "theta-key-0000000800000000000000" }
)

if (-not (Test-Path $logDir)) {
    New-Item -ItemType Directory -Path $logDir -Force | Out-Null
}

$smartExe = Join-Path $env:TEMP "sapibot-runner.exe"
$playbotExe = Join-Path $env:TEMP "playbot-runner.exe"

if ($Mode -eq "all-smart" -or $Mode -eq "spar") {
    Write-Host "Building smart bot (bot/)..." -ForegroundColor Cyan
    Push-Location $smartBotDir
    try {
        & go build -o $smartExe ./cmd/bot
        if ($LASTEXITCODE -ne 0) { throw "Failed to build bot/" }
    } finally {
        Pop-Location
    }
}

if ($Mode -eq "spar" -or $Mode -eq "all-playbot") {
    Write-Host "Building reference playbot (playbot/)..." -ForegroundColor Cyan
    Push-Location $playbotDir
    try {
        & go build -o $playbotExe ./cmd/bot
        if ($LASTEXITCODE -ne 0) { throw "Failed to build playbot/" }
    } finally {
        Pop-Location
    }
}

$processes = New-Object System.Collections.ArrayList

try {
    Write-Host ("Starting {0} bots in mode '{1}' against {2}..." -f $teams.Count, $Mode, $Server) -ForegroundColor Green

    for ($i = 0; $i -lt $teams.Count; $i++) {
        $team = $teams[$i]
        $useSmart = ($Mode -eq "all-smart") -or ($Mode -eq "spar" -and $i -eq 0)

        if ($useSmart) {
            $exe = $smartExe
            $botKind = "smartbot"
            $argList = @(
                "--server", $Server,
                "--api-key", $team.Key,
                "--playing-ticks", "$PlayingTicks",
                "--log-level", $LogLevel
            )
            if ($DryRun) {
                $argList += "--dry-run"
            }
        } else {
            $exe = $playbotExe
            $botKind = "playbot"
            $playLog = $LogLevel
            if ($playLog -eq "warn") { $playLog = "info" }
            $argList = @(
                "--server", $Server,
                "--api-key", $team.Key,
                "--log-level", $playLog
            )
        }

        if ($SeparateWindows) {
            $proc = Start-Process -FilePath $exe -ArgumentList $argList -PassThru
            [void]$processes.Add(@{ Team = $team.Name; Kind = $botKind; Proc = $proc; Log = "(window)" })
            Write-Host ("  [{0}] {1,-13} PID={2} (new window)" -f $botKind, $team.Name, $proc.Id)
        } else {
            $logFile = Join-Path $logDir ("{0}.log" -f $team.Slug)
            $errFile = Join-Path $logDir ("{0}.err.log" -f $team.Slug)
            if (Test-Path $logFile) { Remove-Item -Force $logFile }
            if (Test-Path $errFile) { Remove-Item -Force $errFile }

            # Go slog writes structured logs to stderr; capture both stdout and stderr.
            $proc = Start-Process -FilePath $exe -ArgumentList $argList -NoNewWindow -PassThru `
                -RedirectStandardOutput $logFile -RedirectStandardError $errFile
            [void]$processes.Add(@{ Team = $team.Name; Kind = $botKind; Proc = $proc; Log = $errFile })
            Write-Host ("  [{0}] {1,-13} PID={2} log={3}" -f $botKind, $team.Name, $proc.Id, $errFile)
        }

        # Stagger startup slightly so all 8 teams don't hit auth/SSE on the exact same millisecond.
        Start-Sleep -Milliseconds 120
    }

    Write-Host ""
    Write-Host "All 8 bots launched. Start the game in the Player Console or Admin Lobby." -ForegroundColor Yellow
    if (-not $SeparateWindows) {
        Write-Host ("Per-team logs are in: {0}" -f $logDir) -ForegroundColor DarkGray
        Write-Host "Press Ctrl+C to stop all bots early, or wait for the game to finish." -ForegroundColor DarkGray
    }

    while ($true) {
        $alive = 0
        foreach ($entry in $processes) {
            if (-not $entry.Proc.HasExited) {
                $alive++
            }
        }
        if ($alive -eq 0) {
            Write-Host "All 8 bots have exited." -ForegroundColor Green
            break
        }
        Start-Sleep -Milliseconds 500
    }

    Write-Host ""
    Write-Host "Exit summary:" -ForegroundColor Cyan
    foreach ($entry in $processes) {
        Write-Host ("  {0,-13} [{1,-8}] exit={2}" -f $entry.Team, $entry.Kind, $entry.Proc.ExitCode)
    }
}
finally {
    foreach ($entry in $processes) {
        try {
            if ($entry.Proc -and -not $entry.Proc.HasExited) {
                Stop-Process -Id $entry.Proc.Id -Force -ErrorAction SilentlyContinue
            }
        } catch {
            # Ignore already-exited processes during cleanup.
        }
    }
}
