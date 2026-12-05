// Command bot-scavenger runs the Scavenger deep-value contrarian strategy:
// avoids bidding wars, scoops overlooked late bargains, and enters PLAYING flush with cash.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("scavenger")
}
