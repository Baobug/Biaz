package agentcontext

import (
	"strings"
	"testing"
)

func TestRelationsKeepActiveAncestorsAndFoldOnlySettledBranches(t *testing.T) {
	nodes := []RelationNode{{ID: "goal", Pinned: true}, {ID: "run", Active: true, Links: []string{"fact"}}, {ID: "fact", Links: []string{"run"}}, {ID: "old", Kind: "intent", Status: "done", Title: "已排除路线", Summary: "不能作为漏洞", Group: "old-run", Data: "ORIGINAL"}}
	ages := map[string]int{}
	var p RelationProjection
	for range 3 {
		p = Project(nodes, ages)
		ages = p.Ages
	}
	if len(p.Hot) != 3 || len(p.Cold) != 1 || p.Cold[0].Data != "ORIGINAL" {
		t.Fatal(p)
	}
	if text := p.Render("artifact.json"); !strings.Contains(text, "已排除路线") || !strings.Contains(text, "context_read") {
		t.Fatal(text)
	}
	nodes[3].Active = true
	p = Project(nodes, ages)
	if len(p.Cold) != 0 || p.Ages["old"] != 0 {
		t.Fatal("revived branch remained cold", p)
	}
}
