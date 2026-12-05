// Command bot-patient runs the Patient late-wave momentum bidder strategy:
// stingy 0.72x cap early while rivals fight, normal 1.0x mid-auction, 1.15x late surge.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("patient")
}
