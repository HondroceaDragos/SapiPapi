// Command bot-bully runs the Bully contested-zone predator strategy:
// heavy early jump-bids, aggressive undercutting price wars, and proactive supplier queue-jumping.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("bully")
}
