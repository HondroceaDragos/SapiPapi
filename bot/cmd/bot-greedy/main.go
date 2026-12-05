// Command bot-greedy runs the Greedy market-dominator strategy:
// aggressive early auction bidding, proactive queue-jumping, and volume-focused pricing.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("greedy")
}
