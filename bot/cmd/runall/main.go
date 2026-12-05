// Command runall builds and launches one bot process for each of the 8 local
// seeded teams (Team Alpha through Team Theta).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
)

type localTeam struct {
	Name string
	Slug string
	Key  string
}

// All 8 local seeded teams (SHA-256 verified against Liquibase changelogs 002, 005, 006).
var localTeams = []localTeam{
	{Name: "Team Alpha", Slug: "team-alpha", Key: "alpha-key-0000000100000000000000"},
	{Name: "Team Beta", Slug: "team-beta", Key: "beta-key-00000000200000000000000"},
	{Name: "Team Gamma", Slug: "team-gamma", Key: "gamma-key-0000000300000000000000"},
	{Name: "Team Delta", Slug: "team-delta", Key: "delta-key-0000000400000000000000"},
	{Name: "Team Epsilon", Slug: "team-epsilon", Key: "epsilon-key-00000050000000000000"},
	{Name: "Team Zeta", Slug: "team-zeta", Key: "zeta-key-00000006000000000000000"},
	{Name: "Team Eta", Slug: "team-eta", Key: "eta-key-000000007000000000000000"},
	{Name: "Team Theta", Slug: "team-theta", Key: "theta-key-0000000800000000000000"},
}

func main() {
	serverURL := flag.String("server", "http://localhost:8080", "Game server base URL")
	mode := flag.String("mode", "all-smart", "Mode: all-smart, spar (Alpha=smart vs 7 playbots), or all-playbot")
	playingTicks := flag.Int("playing-ticks", 0, "Exact playingTicks if known (0 = unknown/auto: trade continuously until FINISHED)")
	logLevel := flag.String("log-level", "info", "Log level: debug, info, warn, or error")
	dryRun := flag.Bool("dry-run", false, "Pass --dry-run to smart bots")
	separateWindows := flag.Bool("separate-windows", false, "Open one console window per team (Windows)")
	flag.Parse()

	if *mode != "all-smart" && *mode != "spar" && *mode != "all-playbot" {
		fmt.Fprintf(os.Stderr, "invalid -mode %q (expected all-smart, spar, or all-playbot)\n", *mode)
		os.Exit(1)
	}

	// Resolve repo paths relative to bot/ (current working dir when run via `cd bot; go run ./cmd/runall`).
	botDir, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "getwd: %v\n", err)
		os.Exit(1)
	}
	repoRoot := filepath.Dir(botDir)
	playbotDir := filepath.Join(repoRoot, "playbot")
	logDir := filepath.Join(repoRoot, "logs", "bots")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "create log dir: %v\n", err)
		os.Exit(1)
	}

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	smartExe := filepath.Join(os.TempDir(), "sapibot-runner"+ext)
	playbotExe := filepath.Join(os.TempDir(), "playbot-runner"+ext)

	if *mode == "all-smart" || *mode == "spar" {
		fmt.Println("Building smart bot (bot/)...")
		if err := buildBinary(botDir, smartExe); err != nil {
			fmt.Fprintf(os.Stderr, "build bot/: %v\n", err)
			os.Exit(1)
		}
	}
	if *mode == "spar" || *mode == "all-playbot" {
		fmt.Println("Building reference playbot (playbot/)...")
		if err := buildBinary(playbotDir, playbotExe); err != nil {
			fmt.Fprintf(os.Stderr, "build playbot/: %v\n", err)
			os.Exit(1)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		fmt.Printf("\nReceived %s — stopping all bots...\n", sig)
		cancel()
	}()

	fmt.Printf("Launching %d bots in mode %q against %s...\n", len(localTeams), *mode, *serverURL)

	var wg sync.WaitGroup
	var mu sync.Mutex
	var procs []*os.Process

	for i, team := range localTeams {
		useSmart := *mode == "all-smart" || (*mode == "spar" && i == 0)
		logPath := filepath.Join(logDir, team.Slug+".log")
		var exe, kind string
		var args []string
		if useSmart {
			exe = smartExe
			kind = "smartbot"
			args = []string{
				"--server", *serverURL,
				"--api-key", team.Key,
				"--log-level", *logLevel,
				"--log-file", logPath,
			}
			if *playingTicks > 0 {
				args = append(args, "--playing-ticks", fmt.Sprintf("%d", *playingTicks))
			}
			if *dryRun {
				args = append(args, "--dry-run")
			}
		} else {
			exe = playbotExe
			kind = "playbot"
			playLog := *logLevel
			if playLog == "warn" {
				playLog = "info"
			}
			args = []string{
				"--server", *serverURL,
				"--api-key", team.Key,
				"--log-level", playLog,
			}
		}

		if *separateWindows && runtime.GOOS == "windows" {
			// Launch each team in its own Windows console window titled with team name.
			// Smart bots tee their output directly to logPath via --log-file as well.
			startArgs := append([]string{"/c", "start", fmt.Sprintf("%s (%s)", team.Name, kind), exe}, args...)
			cmd := exec.Command("cmd", startArgs...)
			if err := cmd.Run(); err != nil {
				fmt.Fprintf(os.Stderr, "failed to open window for %s: %v\n", team.Name, err)
				continue
			}
			if useSmart {
				fmt.Printf("  [%s] %-13s (new window + log=%s)\n", kind, team.Name, logPath)
			} else {
				fmt.Printf("  [%s] %-13s (new window)\n", kind, team.Name)
			}
		} else {
			var lf *os.File
			cmd := exec.CommandContext(ctx, exe, args...)
			if !useSmart {
				// Reference playbot only logs to stderr, so capture it to logPath here.
				f, err := os.Create(logPath)
				if err != nil {
					fmt.Fprintf(os.Stderr, "create log %s: %v\n", logPath, err)
					continue
				}
				lf = f
				cmd.Stdout = lf
				cmd.Stderr = lf
			}
			if err := cmd.Start(); err != nil {
				if lf != nil {
					_ = lf.Close()
				}
				fmt.Fprintf(os.Stderr, "start %s: %v\n", team.Name, err)
				continue
			}
			mu.Lock()
			procs = append(procs, cmd.Process)
			mu.Unlock()
			fmt.Printf("  [%s] %-13s PID=%d log=%s\n", kind, team.Name, cmd.Process.Pid, logPath)

			wg.Add(1)
			go func(t localTeam, k string, c *exec.Cmd, f *os.File) {
				defer wg.Done()
				if f != nil {
					defer f.Close()
				}
				err := c.Wait()
				code := 0
				if err != nil && c.ProcessState != nil {
					code = c.ProcessState.ExitCode()
				}
				fmt.Printf("  [exited] %-13s [%s] exit=%d\n", t.Name, k, code)
			}(team, kind, cmd, lf)
		}

		time.Sleep(120 * time.Millisecond)
	}

	fmt.Println()
	fmt.Println("All 8 bots launched. Start the game in the Player Console or Admin Lobby.")
	fmt.Printf("Per-team logs: %s\n", logDir)
	if *separateWindows && runtime.GOOS == "windows" {
		fmt.Println("Each bot is running in its own window and will exit when the game finishes.")
		return
	}

	fmt.Println("Press Ctrl+C to stop all bots early, or wait for the game to finish.")
	wg.Wait()

	// Ensure no stray child processes remain.
	mu.Lock()
	for _, p := range procs {
		_ = p.Kill()
	}
	mu.Unlock()
	fmt.Println("All bots stopped.")
}

func buildBinary(dir, outPath string) error {
	cmd := exec.Command("go", "build", "-o", outPath, "./cmd/bot")
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
