// Command bot-supplylord runs the SupplyLord wholesale-arbitrage strategy:
// targets high-capacity unconstrained stores, uses 4-tick contracts, proactive queue priority, and deep 50% shelf buffers.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("supplylord")
}
