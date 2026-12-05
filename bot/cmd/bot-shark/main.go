// Command bot-shark runs the Shark last-second ambush striker strategy:
// silent until the final ~1.5s buzzer window, then strikes sharply to steal rounds cleanly.
package main

import "github.com/hackathon/sapibot/internal/runner"

func main() {
	runner.Run("shark")
}
