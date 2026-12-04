package platform

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"net/http"
	"sort"
)

//go:embed knowledge-guide.md
var knowledgeGuideTemplate string

const knowledgeGuidePath = "knowledge/README.md"

type knowledgeReference struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Topic    string `json:"topic"`
	Title    string `json:"title"`
}

func (s *Store) knowledgeGuide() (string, error) {
	items := []Knowledge{}
	e := s.transaction(func(tx *sql.Tx) error {
		rows, e := tx.Query(`SELECT id,COALESCE(json_extract(body,'$.category'),''),COALESCE(json_extract(body,'$.topic'),''),COALESCE(json_extract(body,'$.title'),'') FROM records WHERE kind='knowledge' ORDER BY rowid DESC`)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var k Knowledge
			if e = rows.Scan(&k.ID, &k.Category, &k.Topic, &k.Title); e != nil {
				return e
			}
			items = append(items, k)
		}
		return rows.Err()
	})
	if e != nil {
		return "", e
	}
	counts := map[string]int{}
	refs := []knowledgeReference{}
	used := 0
	short := func(value string) string {
		r := []rune(value)
		if len(r) > 120 {
			return string(r[:120]) + "…"
		}
		return value
	}
	for _, k := range items {
		category := k.Category
		if category == "" {
			category = "未分类"
		}
		counts[category]++
		ref := knowledgeReference{k.ID, short(category), short(k.Topic), short(k.Title)}
		raw, _ := json.Marshal(ref)
		if len(refs) >= 120 || used+len(raw) > 20<<10 {
			continue
		}
		used += len(raw)
		refs = append(refs, ref)
	}
	names := []string{}
	for name := range counts {
		names = append(names, name)
	}
	sort.Strings(names)
	categories := []map[string]any{}
	for _, name := range names[:min(32, len(names))] {
		categories = append(categories, map[string]any{"name": short(name), "count": counts[name]})
	}
	for {
		raw, e := json.MarshalIndent(map[string]any{"generated_at": now(), "total": len(items), "included": len(refs), "omitted": len(items) - len(refs), "category_total": len(names), "categories_omitted": len(names) - len(categories), "categories": categories, "items": refs}, "", "  ")
		if e != nil {
			return "", e
		}
		text := knowledgeGuideTemplate + "\n```json\n" + string(raw) + "\n```\n"
		if len(text) <= 32<<10 {
			return text, nil
		}
		if len(refs) > 0 {
			refs = refs[:len(refs)-1]
		} else {
			categories = categories[:len(categories)-1]
		}
	}
}

func (rt *RuntimeIntegration) handleKnowledgeGuide(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	if !emptyBody(w, r) {
		return
	}
	text, e := rt.store.knowledgeGuide()
	if expired := knowledgeSessionError(session); expired != nil {
		e = expired
	}
	respond(w, 200, map[string]any{"path": knowledgeGuidePath, "guide": text, "read_only": true}, e)
}
