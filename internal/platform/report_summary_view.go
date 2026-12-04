package platform

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/http"

	"baiz/internal/reportdoc"
)

func reportSummaryMarkdown(facts reportFacts) []byte {
	return reportdoc.Markdown(reportdoc.Document{Title: "当前内审摘要", Blocks: reportSummaryBlocks(facts)})
}

func reportSummaryHash(markdown []byte) string {
	hash := sha256.Sum256(markdown)
	return hex.EncodeToString(hash[:])
}

// Build the live summary in a single read transaction, including for old and
// unfinished tasks. Opening the report tab must not start work or write files.
func (rt *RuntimeIntegration) serveReportSummary(w http.ResponseWriter, r *http.Request) {
	tx, err := rt.store.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		respond(w, 200, nil, err)
		return
	}
	defer tx.Rollback()
	task, err := get[Task](tx, "task", r.PathValue("id"))
	if err != nil {
		respond(w, 200, nil, err)
		return
	}
	facts, _, err := reportSummaryFacts(tx, task)
	if err != nil {
		respond(w, 200, nil, err)
		return
	}
	if err := tx.Commit(); err != nil {
		respond(w, 200, nil, err)
		return
	}
	markdown := reportSummaryMarkdown(facts)
	matches := task.Status == "completed" && task.ReportGeneration != nil && task.ReportGeneration.SummaryHash == reportSummaryHash(markdown)
	w.Header().Set("Cache-Control", "no-store")
	reply(w, 200, map[string]any{"task_id": task.ID, "markdown": string(markdown), "matches_published": matches})
}
