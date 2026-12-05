// Command bot-shortterm runs the Short-Term fast-payback cash harvester:
// strict low auction caps, immediate high-margin pricing from tick 1, lean shelves, and 3-tick contracts.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("shortterm")
}
