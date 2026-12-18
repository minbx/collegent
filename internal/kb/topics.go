package kb

import (
	"strings"
)

// Topic is one entry of the controlled vocabulary entries are tagged with.
//
// The point of a controlled vocabulary is that the one who files an entry and
// the one who searches pick from the same list, so they meet even when their
// own words differ: MEDLINE indexers and PubMed searchers both use MeSH. Here
// the model that writes a lesson tags it, and an agent that searches can name
// the topics of its own problem. The lists are not ours, so neither side's
// wording was chosen by whoever wrote the other side:
//   - MITRE's CWE View-699 (topics_cwe.go), the kinds of software weakness;
//   - the second level of the 2012 ACM Computing Classification System, for
//     what is not a weakness; not distributed with this source (topics_acm.go).
//
// One list alone left whole fields without a word: a lesson on contrast and
// type scale had no CWE topic to go under, so lessons on design could not be
// gathered by topic, and a model forced to pick one picked a wrong one.
type Topic struct {
	ID    string // "CWE-411", "ACM-10003123"
	Name  string // official English name
	Zh    string // Chinese name (our translation)
	Group string // ACM: the branch it is in ("Human-centered computing / 以人为中心的计算")
}

// Topics is the whole vocabulary, CWE first.
var Topics = append(append([]Topic{}, cweTopics...), acmTopics...)

// Vocab is "CWE" or "ACM" for an id of the vocabulary, "" otherwise.
func Vocab(id string) string {
	switch {
	case strings.HasPrefix(id, "CWE-"):
		return "CWE"
	case strings.HasPrefix(id, "ACM-"):
		return "ACM"
	}
	return ""
}

// TopicHref is the official page for a topic: the CWE definition, or ACM's
// page on the classification (ACM serves no per-concept page we could check).
func TopicHref(id string) string {
	switch Vocab(id) {
	case "CWE":
		return "https://cwe.mitre.org/data/definitions/" + strings.TrimPrefix(id, "CWE-") + ".html"
	case "ACM":
		return "https://www.acm.org/publications/class-2012"
	}
	return ""
}

var topicByID = func() map[string]Topic {
	m := make(map[string]Topic, len(Topics))
	for _, t := range Topics {
		m[t.ID] = t
	}
	return m
}()

// topicByName finds a topic by its Chinese or English name, case and
// spacing aside; a Chinese name with a part in brackets ("可访问性（无障碍）")
// answers to either part too.
var topicByName = func() map[string]string {
	m := map[string]string{}
	for _, t := range Topics {
		names := []string{t.Name, t.Zh}
		if i := strings.Index(t.Zh, "（"); i > 0 {
			names = append(names, t.Zh[:i], strings.TrimSuffix(t.Zh[i+len("（"):], "）"))
		}
		for _, n := range names {
			m[nameKey(n)] = t.ID
		}
	}
	return m
}()

func nameKey(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// TopicByID returns a topic of the vocabulary, by id or by name.
func TopicByID(id string) (Topic, bool) {
	if t, ok := topicByID[NormalizeTopic(id)]; ok {
		return t, true
	}
	t, ok := topicByID[topicByName[nameKey(id)]]
	return t, ok
}

// NormalizeTopic accepts "CWE-411", "cwe-411", "cwe411", "411", "ACM-10003123",
// "acm 10003123", "10003123", or a string that starts with one of them
// ("CWE-411 Resource Locking Problems"). A bare number is an ACM concept when
// it has eight digits (all of theirs do) and a CWE id otherwise.
func NormalizeTopic(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	prefix := ""
	for _, p := range []string{"CWE", "ACM"} {
		if strings.HasPrefix(s, p) {
			prefix, s = p, s[len(p):]
			break
		}
	}
	s = strings.TrimLeft(s, "-_: ")
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 {
		return ""
	}
	if prefix == "" {
		prefix = "CWE"
		if end == 8 {
			prefix = "ACM"
		}
	}
	return prefix + "-" + s[:end]
}

// ValidTopics keeps the ids that are in the vocabulary, normalised, without
// duplicates, at most n of them; the rest are returned as unknown.
func ValidTopics(ids []string, n int) (valid, unknown []string) {
	seen := map[string]bool{}
	for _, raw := range ids {
		id := NormalizeTopic(raw)
		if _, ok := topicByID[id]; !ok {
			id = topicByName[nameKey(raw)]
		}
		if _, ok := topicByID[id]; !ok {
			if s := strings.TrimSpace(raw); s != "" {
				unknown = append(unknown, s)
			}
			continue
		}
		if seen[id] || len(valid) == n {
			continue
		}
		seen[id] = true
		valid = append(valid, id)
	}
	return valid, unknown
}

// TopicList is the vocabulary for a prompt: a heading per list, then one line
// per topic ("CWE-411 资源加锁问题 / Resource Locking Problems"); ACM topics
// come under the branch they are in.
func TopicList() string {
	var b strings.Builder
	b.WriteString("## 软件缺陷：MITRE CWE View-699（CWE " + CWEVersion + "）\n")
	for _, t := range cweTopics {
		b.WriteString(t.ID + " " + t.Zh + " / " + t.Name + "\n")
	}
	if len(acmTopics) == 0 {
		return b.String()
	}
	b.WriteString("\n## 其他计算领域：ACM 计算分类体系 " + ACMVersion + "\n")
	group := ""
	for _, t := range acmTopics {
		if t.Group != group {
			group = t.Group
			b.WriteString("### " + group + "\n")
		}
		b.WriteString(t.ID + " " + t.Zh + " / " + t.Name + "\n")
	}
	return b.String()
}

// TopicHint is the vocabulary by Chinese name only, a line per list, for a
// tool description: it is sent with every model call, and a name is enough
// since ValidTopics takes names as well as ids (ids would triple its size).
func TopicHint() string {
	names := func(ts []Topic) string {
		parts := make([]string, 0, len(ts))
		for _, t := range ts {
			parts = append(parts, t.Zh)
		}
		return strings.Join(parts, "、")
	}
	if len(acmTopics) == 0 {
		return "CWE: " + names(cweTopics)
	}
	return "CWE: " + names(cweTopics) + "\nACM: " + names(acmTopics)
}

// TopicLabel is "CWE-411 资源加锁问题" for one id (the id alone if unknown).
func TopicLabel(id string) string {
	if t, ok := TopicByID(id); ok {
		return t.ID + " " + t.Zh
	}
	return id
}
