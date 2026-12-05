// Command bot-sniper runs the Value Sniper strategy:
// holds bids until the final 35% of each round timer, hunts bargains at deep discounts, and avoids queue bidding wars.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("sniper")
}
