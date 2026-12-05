// Command bot-proxy runs the Proxy deterrence jump-bidder strategy:
// leaps straight to ~88% of disciplined maxBid on open to knock out rivals cleanly in one shot.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("proxy")
}
