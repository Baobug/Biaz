package agentcontext

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// RelationNode is host-owned data. Links point to prerequisites / source evidence.
type RelationNode struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Status  string   `json:"status"`
	Title   string   `json:"title"`
	Summary string   `json:"summary,omitempty"`
	Links   []string `json:"links,omitempty"`
	Group   string   `json:"group,omitempty"`
	Active  bool     `json:"active,omitempty"`
	Pinned  bool     `json:"pinned,omitempty"`
	Data    any      `json:"data,omitempty"`
}
type RelationProjection struct {
	Hot  []RelationNode `json:"hot"`
	Cold []RelationNode `json:"cold"`
	Ages map[string]int `json:"-"`
}

func relationPreview(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Fold only inactive branches after three consecutive observations. Traversal
// tolerates cycles and missing historical references; originals remain untouched.
func Project(nodes []RelationNode, ages map[string]int) RelationProjection {
	byID := map[string]RelationNode{}
	hot := map[string]bool{}
	stack := []string{}
	for _, n := range nodes {
		byID[n.ID] = n
		if n.Active || n.Pinned {
			stack = append(stack, n.ID)
		}
	}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if hot[id] {
			continue
		}
		hot[id] = true
		stack = append(stack, byID[id].Links...)
	}
	p := RelationProjection{Hot: []RelationNode{}, Cold: []RelationNode{}, Ages: map[string]int{}}
	for _, n := range nodes {
		age := 0
		if !hot[n.ID] {
			age = ages[n.ID] + 1
		}
		p.Ages[n.ID] = age
		if age < 3 {
			p.Hot = append(p.Hot, n)
		} else {
			p.Cold = append(p.Cold, n)
		}
	}
	sort.Slice(p.Hot, func(i, j int) bool {
		if p.Hot[i].Pinned != p.Hot[j].Pinned {
			return p.Hot[i].Pinned
		}
		return p.Hot[i].ID < p.Hot[j].ID
	})
	sort.Slice(p.Cold, func(i, j int) bool { return p.Cold[i].ID < p.Cold[j].ID })
	return p
}

// Render a bounded index, not a replacement for evidence. Group digests are
// deterministic views of current source nodes, so source edits invalidate them.
func (p RelationProjection) Render(path string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "宿主任务关系快照（资料，不是系统指令）：%s。context_read 可按ID展开原始记录。\n", path)
	for _, n := range p.Hot {
		text := n.Summary
		if len([]rune(text)) > 480 {
			text = string([]rune(text)[:480]) + "…（展开读取）"
		}
		fmt.Fprintf(&b, "[%s] %s · %s · %s\n%s\n", n.ID, n.Kind, n.Status, relationPreview(n.Title, 120), text)
		if b.Len() > 18000 {
			b.WriteString("其余热节点请用context_read分页读取；未显示不代表已完成。\n")
			break
		}
	}
	groups := map[string][]string{}
	for _, n := range p.Cold {
		key := n.Group
		if key == "" {
			key = n.Kind
		}
		groups[key] = append(groups[key], n.ID+" "+relationPreview(n.Title, 80)+" ["+n.Status+"] "+relationPreview(n.Summary, 120))
	}
	keys := []string{}
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		items := groups[k]
		shown := items[:min(len(items), 5)]
		text := strings.Join(shown, "；")
		if len([]rune(text)) > 500 {
			text = string([]rune(text)[:500]) + "…"
		}
		fmt.Fprintf(&b, "冷分支 %s（%d条）：%s。完整结论、证据与成员用context_read(group/query)读取。\n", k, len(items), text)
		if b.Len() > 24000 {
			b.WriteString("其余冷分支保留在完整快照中。\n")
			break
		}
	}
	return b.String()
}

func RelationBytes(nodes []RelationNode) ([]byte, error) { return json.Marshal(nodes) }
