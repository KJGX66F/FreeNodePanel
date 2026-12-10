package main

import (
	"strings"
	"testing"
)

// 内置外部源清单守卫：key 唯一、三链路齐全（FreeNodeBiz 除外）、
// 2026-12-10 补入的 7 个公共节点库不能被误删。
func TestExtSources_UniqueAndComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range extSources {
		if seen[s.Key] {
			t.Fatalf("重复的源 key: %s", s.Key)
		}
		seen[s.Key] = true
		if s.URL == "" || s.Label == "" {
			t.Fatalf("源 %s 缺 URL/Label", s.Key)
		}
		if s.Key != "freenodebiz" && (s.Mirror == "" || s.Relay == "") {
			t.Fatalf("源 %s 缺镜像/中继链路", s.Key)
		}
		if strings.Contains(s.URL, "raw.githubusercontent.com") &&
			!strings.Contains(s.Mirror, "cdn.jsdelivr.net/gh/") {
			t.Fatalf("源 %s 的镜像不是 jsDelivr", s.Key)
		}
	}
	for _, k := range []string{"pawdroid", "free18", "snakem982", "zhuhaiuk",
		"haiwanai", "passionsu", "sunmiao"} {
		if !seen[k] {
			t.Fatalf("2026-12-10 补入的源 %s 不见了", k)
		}
	}
	if len(extSources) != 18 {
		t.Fatalf("外部源应为 18 个，实际 %d", len(extSources))
	}
}
