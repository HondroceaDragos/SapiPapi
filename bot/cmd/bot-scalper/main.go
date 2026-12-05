// Command bot-scalper runs the Scalper scarcity & luxury-margin strategy:
// prioritizes shelf-constrained bottleneck outposts and charges steep +3 margins with lean shelves.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("scalper")
}
