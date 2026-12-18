package kb

import (
	"strings"
	"testing"
)

func TestTopicsVocabulary(t *testing.T) {
	if len(cweTopics) != 40 {
		t.Fatalf("CWE View-699 has 40 groupings in CWE %s, got %d", CWEVersion, len(cweTopics))
	}
	if len(acmTopics) != 0 || len(Topics) != 40 {
		t.Fatalf("no ACM topics are shipped, got %d (all %d)", len(acmTopics), len(Topics))
	}
	for _, tc := range []struct{ in, want string }{
		{"CWE-411", "CWE-411"}, {"cwe411", "CWE-411"}, {"411", "CWE-411"},
		{"CWE-840 Business Logic Errors", "CWE-840"}, {"deadlock", ""},
		{"ACM-10003123", "ACM-10003123"}, {"acm 10003123", "ACM-10003123"},
		{"10003123", "ACM-10003123"}, {"ACM-10003123 label", "ACM-10003123"},
	} {
		if got := NormalizeTopic(tc.in); got != tc.want {
			t.Errorf("NormalizeTopic(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	valid, unknown := ValidTopics([]string{"cwe-411", "CWE-411", "CWE-99999", "557", "840", "19"}, 3)
	if strings.Join(valid, ",") != "CWE-411,CWE-557,CWE-840" || strings.Join(unknown, ",") != "CWE-99999" {
		t.Fatalf("valid=%v unknown=%v", valid, unknown)
	}
	if !strings.Contains(TopicList(), "CWE-411 资源加锁问题 / Resource Locking Problems\n") || strings.Contains(TopicList(), "ACM") ||
		strings.Contains(TopicHint(), "ACM") {
		t.Fatalf("topic list:\n%s", TopicList())
	}
	if _, ok := TopicByID("ACM-10011738"); ok {
		t.Fatal("no ACM topic is known")
	}
	valid, unknown = ValidTopics([]string{"交互设计", "资源加锁问题", "配色"}, 5)
	if strings.Join(valid, ",") != "CWE-411" || strings.Join(unknown, ",") != "交互设计,配色" {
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
