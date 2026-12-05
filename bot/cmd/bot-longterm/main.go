// Command bot-longterm runs the Long-Term compounding strategy:
// protects working capital, favors multi-zone hubs, invests early in rating growth, and harvests late.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("longterm")
}
