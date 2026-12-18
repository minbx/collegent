package kb

import (
	"strings"
	"testing"
)

func TestTopicsVocabulary(t *testing.T) {
	if len(cweTopics) != 40 {
		t.Fatalf("CWE View-699 has 40 groupings in CWE %s, got %d", CWEVersion, len(cweTopics))
	}
	// 14 branches with 88 concepts under them; the 4 under proper nouns are left out.
	if len(acmTopics) != 84 || len(Topics) != 124 {
		t.Fatalf("ACM CCS 2012 has 84 second-level concepts outside proper nouns, got %d (all %d)", len(acmTopics), len(Topics))
	}
	for _, tc := range []struct{ in, want string }{
		{"CWE-411", "CWE-411"}, {"cwe411", "CWE-411"}, {"411", "CWE-411"},
		{"CWE-840 Business Logic Errors", "CWE-840"}, {"deadlock", ""},
		{"ACM-10003123", "ACM-10003123"}, {"acm 10003123", "ACM-10003123"},
		{"10003123", "ACM-10003123"}, {"ACM-10003123 Interaction design", "ACM-10003123"},
	} {
		if got := NormalizeTopic(tc.in); got != tc.want {
			t.Errorf("NormalizeTopic(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	valid, unknown := ValidTopics([]string{"cwe-411", "CWE-411", "CWE-99999", "557", "840", "19"}, 3)
	if strings.Join(valid, ",") != "CWE-411,CWE-557,CWE-840" || strings.Join(unknown, ",") != "CWE-99999" {
		t.Fatalf("valid=%v unknown=%v", valid, unknown)
	}
	if !strings.Contains(TopicList(), "CWE-411 资源加锁问题 / Resource Locking Problems\n") ||
		!strings.Contains(TopicList(), "### Human-centered computing / 以人为中心的计算\nACM-10003121 人机交互 / Human computer interaction (HCI)\nACM-10003123 交互设计 / Interaction design\n") {
		t.Fatalf("topic list:\n%s", TopicList())
	}
	if tp, ok := TopicByID("acm-10011738"); !ok || tp.Name != "Accessibility" || Vocab(tp.ID) != "ACM" {
		t.Fatalf("accessibility: %+v %v", tp, ok)
	}
	valid, unknown = ValidTopics([]string{"交互设计", "accessibility", "无障碍", "资源加锁问题", "配色"}, 5)
	if strings.Join(valid, ",") != "ACM-10003123,ACM-10011738,CWE-411" || strings.Join(unknown, ",") != "配色" {
		t.Fatalf("by name: valid=%v unknown=%v", valid, unknown)
	}
	if TopicHref("CWE-411") != "https://cwe.mitre.org/data/definitions/411.html" || TopicHref("x") != "" {
		t.Fatal("href")
	}
	seen := map[string]bool{}
	for _, tp := range Topics {
		if seen[tp.ID] || tp.Zh == "" || tp.Name == "" {
			t.Fatalf("bad or duplicate topic %+v", tp)
		}
		seen[tp.ID] = true
	}
}
