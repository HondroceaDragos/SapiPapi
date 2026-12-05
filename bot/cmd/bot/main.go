// Command bot runs The Spice Rush bot (defaults to the "balanced" strategy;
// pass --strategy greedy|longterm|shortterm|sniper|monopolist to switch profiles).
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("balanced")
}
