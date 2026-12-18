package orchestrator

import (
	"reflect"
	"testing"
)

func TestEvidenceRefs(t *testing.T) {
	cases := map[string][]string{
		// run 01a1d52f…: the leader's evidence items, as written
		"/nas/实现/index.html（26918B，md5 0adb6ef6ebd3ffda60441d8bd5e7ccc7）": {"/nas/实现/index.html"},
		"/nas/验证/final/运行记录.md：10/10 PASS，命令 c29866 退出码 0":                {"/nas/验证/final/运行记录.md", "c29866"},
		"n4（已 verified）": {"n4"},
		"/nas/审查/review_check.py 7/7 PASS 退出码 0 + review_console.log（无 pageerror）+ r1~r7 截图": {"/nas/审查/review_check.py"},
		"e2e step 09 file:///nas/实现/index.html 加载无外部请求":                                      {"/nas/实现/index.html"},
		// plain references stay as they are
		"c123":           {"c123"},
		"/nas/a/b.log":   {"/nas/a/b.log"},
		"/nas/c12/n3.md": {"/nas/c12/n3.md"}, // a path's own c12/n3 are not references
		"来源 0b9e2f3a-1c2d-4e5f-8a9b-0c1d2e3f4a5b 第二段": {"0b9e2f3a-1c2d-4e5f-8a9b-0c1d2e3f4a5b"},
		// nothing recognisable: checked as is
		"初始站平台：step01 player=(0,0)": nil,
		"nas/report.md":             nil,
	}
	for in, want := range cases {
		if got := evidenceRefs(in); !reflect.DeepEqual(got, want) {
			t.Errorf("evidenceRefs(%q) = %q, want %q", in, got, want)
		}
	}
}
