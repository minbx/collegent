package orchestrator

import "time"

// Tests run teams of mock agents that answer at once: collecting a leader's
// mail for seconds would only slow them down.
func init() {
	mailQuiet, mailWindow = 30*time.Millisecond, 200*time.Millisecond
	noticeDelay = 300 * time.Millisecond
}
