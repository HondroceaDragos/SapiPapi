// Command bot-shill runs the Shill 0ms pace-setter & budget-drainer strategy:
// opens fast on profitable outposts to force rivals to burn cash early, hard-stopping at 44% ROI.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("shill")
}
