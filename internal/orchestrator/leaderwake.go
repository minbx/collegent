package orchestrator

import "time"

// A leader waiting in wait_for_messages used to wake only for a member's
// report or message to it. Breakthroughs and members' messages to each other
// reach it as copies with its next tool results, so it saw them only after
// the next report: in the range comparison (nl1, 01a2834a…) the answer was in
// a member's output at 4.8 minutes and the leader, waiting since 3.2, woke at
// 6.4. Now a breakthrough wakes a waiting leader at once, and members'
// messages to each other at most once per chatWakeGap; the wait returns and
// the copies come with its result.

// nudgeLeader wakes the leader if it is blocked in wait_for_messages. chat
// says the cause is members' messages to each other, which wake it at most
// once per chatWakeGap. Call it after the news is queued for the leader.
func (t *teamRun) nudgeLeader(chat bool) {
	t.mu.Lock()
	if !t.leaderWaiting || (chat && time.Since(t.leaderChatWake) < chatWakeGap) {
		t.mu.Unlock()
		return
	}
	if chat {
		t.leaderChatWake = time.Now()
	}
	t.mu.Unlock()
	select {
	case t.leaderWake <- struct{}{}:
	default: // a wake is already on its way
	}
}

// waiting marks the leader as blocked in wait_for_messages (or not), and
// drops a wake left from an earlier wait so it does not end this one early.
func (t *teamRun) waiting(on bool) {
	t.mu.Lock()
	t.leaderWaiting = on
	t.mu.Unlock()
	if on {
		select {
		case <-t.leaderWake:
		default:
		}
	}
}
