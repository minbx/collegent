package runlimits

import "testing"

// A row saved before the restart settings existed gets their defaults and
// still validates; unknown modes and out-of-range windows do not.
func TestRestartSettingsDefaultAndValidate(t *testing.T) {
	old := Limits{MaxTurns: 20, LeaderMaxTurns: 60, TimeoutMinutes: 60, AttachmentTTLHours: 24}
	fillNew(&old)
	if old.RestartResume != ResumeAuto || old.ResumeWithinMinutes != DefaultResumeWithinMinutes {
		t.Fatalf("defaults: %+v", old)
	}
	if err := Validate(old); err != nil {
		t.Fatalf("an older row with defaults filled in must validate: %v", err)
	}
	for _, bad := range []Limits{
		{RestartResume: "sometimes", ResumeWithinMinutes: 60},
		{RestartResume: ResumeAsk, ResumeWithinMinutes: 10081},
	} {
		l := old
		l.RestartResume, l.ResumeWithinMinutes = bad.RestartResume, bad.ResumeWithinMinutes
		if err := Validate(l); err == nil {
			t.Fatalf("should not validate: %+v", l)
		}
	}
}
