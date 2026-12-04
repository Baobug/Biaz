package platform

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"image"
	"path/filepath"
	"slices"

	"baiz/internal/traffic"
)

func (s *Store) restoreArchivedReportFacts(t Task, root string, facts *reportFacts) error {
	archives := map[string]EvidenceArchive{}
	err := s.transaction(func(tx *sql.Tx) error {
		all, e := list[EvidenceArchive](tx, "evidence_archive")
		if e != nil {
			return e
		}
		for _, a := range all {
			if a.TaskID == t.ID && a.ProjectID == t.ProjectID && a.Version > archives[a.FindingID].Version {
				archives[a.FindingID] = a
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	facts.EvidenceArchives = map[string]string{}
	for i := range facts.Detailed {
		f := &facts.Detailed[i]
		a, ok := archives[f.ID]
		if !ok {
			continue
		}
		facts.EvidenceArchives[f.ID] = a.ID
		for _, item := range a.Items {
			if item.Missing != "" {
				facts.Warnings = append(facts.Warnings, "固化证据 "+item.SourceID+"："+item.Missing)
			}
			if !slices.ContainsFunc(f.Observations, func(v reportObservation) bool { return v.ID == item.SourceID }) && len(item.Metadata) > 0 {
				text, at := string(item.Metadata), a.CreatedAt
				switch item.Kind {
				case "command":
					var c CommandObservation
					if json.Unmarshal(item.Metadata, &c) == nil {
						text = c.Command + "\n" + c.Output
						at = c.CreatedAt
					}
				case "probe_event":
					var p ProbeEvent
					if json.Unmarshal(item.Metadata, &p) == nil {
						text = p.Data
						at = p.CreatedAt
					}
				case "traffic":
					for _, b := range item.Blobs {
						if b.Role != "exchange" {
							continue
						}
						raw, e := s.readEvidenceBlob(b)
						if e != nil {
							return e
						}
						var ex traffic.Exchange
						if e = json.Unmarshal(raw, &ex); e != nil {
							return e
						}
						var d TrafficDetail
						_ = json.Unmarshal(item.Metadata, &d.TrafficEntry)
						d.Request = trafficMessage(ex.Request)
						d.Response = trafficMessage(ex.Response)
						text = reportPacket(d, true) + "\n" + reportPacket(d, false)
						at = d.StartedAt
					}
				default:
					var ev Evidence
					if json.Unmarshal(item.Metadata, &ev) == nil && ev.Content != "" {
						text = ev.Content
						at = ev.CreatedAt
					}
				}
				f.Observations = append(f.Observations, reportObservation{item.SourceID, item.Kind, at, text})
			}
			for _, b := range item.Blobs {
				if b.Role != "image" || len(f.Figures) >= 4 || slices.ContainsFunc(f.Figures, func(v reportFigure) bool { return v.ID == item.SourceID }) {
					continue
				}
				raw, e := s.readEvidenceBlob(b)
				if e != nil {
					return e
				}
				_, format, e := image.DecodeConfig(bytes.NewReader(raw))
				if e != nil || format != "png" && format != "jpeg" {
					continue
				}
				ext := ".png"
				if format == "jpeg" {
					ext = ".jpg"
				}
				source := filepath.Join("evidence", "confirmed", b.SHA256+ext)
				if e = workspaceWrite(root, source, raw); e != nil {
					return e
				}
				f.Figures = append(f.Figures, reportFigure{ID: item.SourceID, Path: filepath.ToSlash(filepath.Join("screenshots", b.SHA256[:32]+ext)), Caption: "已固化的原始界面证据 · " + item.SourceID, SHA256: b.SHA256, SourcePath: source, Data: raw})
			}
		}
	}
	return nil
}
