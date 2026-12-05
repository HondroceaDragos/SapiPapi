// Command bot-inchworm runs the Inchworm strict +1 incremental bidder strategy:
// 0ms observe delay, opens at minBid, and counters by exact +1 to pay true second-price + 1.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("inchworm")
}
