// Command bot-monopolist runs the Niche Monopolist strategy:
// avoids crowded zones, targets monopolies/duopolies and co-ownership synergy, and harvests monopoly margins.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("monopolist")
}
