package platform

import (
	"database/sql"
	"encoding/json"

	"baiz/internal/agent"
)

type TokenUsage struct {
	Input     int64 `json:"input_tokens"`
	Output    int64 `json:"output_tokens"`
	Cached    int64 `json:"cached_input_tokens"`
	Reasoning int64 `json:"reasoning_output_tokens"`
	Total     int64 `json:"total_tokens"`
	Reported  bool  `json:"reported"`
}

func tokenCounters(u agent.TokenUsage) TokenUsage {
	return TokenUsage{Input: u.Input, Output: u.Output, Cached: u.Cached, Reasoning: u.Reasoning, Total: u.Total, Reported: true}
}
func (s *Store) initTokenUsage() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS token_usage(task_id TEXT NOT NULL,thread_id TEXT NOT NULL,body BLOB NOT NULL,source TEXT NOT NULL,PRIMARY KEY(task_id,thread_id));`)
	return err
}
func addTokens(a, b TokenUsage) TokenUsage {
	a.Input += b.Input
	a.Output += b.Output
	a.Cached += b.Cached
	a.Reasoning += b.Reasoning
	a.Total += b.Total
	a.Reported = a.Reported || b.Reported
	return a
}
func (s *Store) recordTokenUsage(taskID, thread string, value TokenUsage, source string) error {
	if thread == "" || value.Input < 0 || value.Output < 0 || value.Total < 0 || value.Cached < 0 || value.Reasoning < 0 {
		return nil
	}
	if value.Total == 0 {
		value.Total = value.Input + value.Output
	}
	if value.Total == 0 {
		return nil
	}
	value.Reported = true
	return s.transaction(func(tx *sql.Tx) error {
		// Read only counters and lifecycle metadata. Task bodies include large
		// command outputs and frozen prompts; a usage event must not decode them.
		var status string
		var counters sql.NullString
		err := tx.QueryRow("SELECT coalesce(json_extract(body,'$.status'),''),json_extract(body,'$.token_usage') FROM records WHERE kind='task' AND id=?", taskID).Scan(&status, &counters)
		if err == sql.ErrNoRows {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if status == "deleting" {
			return &Error{409, "任务正在删除"}
		}
		var raw []byte
		previous := TokenUsage{}
		err = tx.QueryRow("SELECT body FROM token_usage WHERE task_id=? AND thread_id=?", taskID, thread).Scan(&raw)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if len(raw) > 0 {
			if err = json.Unmarshal(raw, &previous); err != nil {
				return err
			}
		}
		// Cumulative per-thread counters: resumed turns and repeat log imports never double count.
		if previous.Reported && (value.Total < previous.Total || value.Total == previous.Total && value.Cached <= previous.Cached && value.Reasoning <= previous.Reasoning) {
			return nil
		}
		// Partial reports must not erase an earlier cumulative cache counter;
		// otherwise a later complete report would count the same hits twice.
		value.Cached = max(value.Cached, previous.Cached)
		value.Reasoning = max(value.Reasoning, previous.Reasoning)
		data, _ := json.Marshal(value)
		if _, err = tx.Exec("INSERT INTO token_usage(task_id,thread_id,body,source) VALUES(?,?,?,?) ON CONFLICT(task_id,thread_id) DO UPDATE SET body=excluded.body,source=excluded.source", taskID, thread, data, source); err != nil {
			return err
		}
		current := TokenUsage{}
		if counters.Valid {
			if err = json.Unmarshal([]byte(counters.String), &current); err != nil {
				return err
			}
		}
		delta := TokenUsage{Input: max(0, value.Input-previous.Input), Output: max(0, value.Output-previous.Output), Cached: max(0, value.Cached-previous.Cached), Reasoning: max(0, value.Reasoning-previous.Reasoning), Total: max(0, value.Total-previous.Total), Reported: true}
		current = addTokens(current, delta)
		data, err = json.Marshal(current)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE records SET body=json_set(body,'$.token_usage',json(?)) WHERE kind='task' AND id=?", string(data), taskID); err != nil {
			return err
		}
		// A final import must also reach the durable artifact outbox. Running
		// counters do not change task history and need no synthetic audit event.
		if terminalTask(status) {
			if err = tx.QueryRow("SELECT body FROM records WHERE kind='task' AND id=?", taskID).Scan(&data); err != nil {
				return err
			}
			return queueTaskFileExportTx(tx, "task", data)
		}
		return nil
	})
}
func (s *Store) totalTokenUsage() (TokenUsage, error) {
	total := TokenUsage{}
	err := s.transaction(func(tx *sql.Tx) error {
		rows, err := tx.Query("SELECT body FROM token_usage")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			if err = rows.Scan(&raw); err != nil {
				return err
			}
			var item TokenUsage
			if err = json.Unmarshal(raw, &item); err != nil {
				return err
			}
			total = addTokens(total, item)
		}
		return rows.Err()
	})
	return total, err
}

// Existing task-local logs provide reported counts, never estimates. WalkDir does
// not follow links, and every parent component is checked before reading.
func (s *Store) importTokenUsageLogs(task Task) {}
func (s *Store) recoverTokenUsage()             {}

func usageFromResponse(response map[string]any) TokenUsage {
	raw, _ := json.Marshal(response["usage"])
	var value TokenUsage
	_ = json.Unmarshal(raw, &value)
	var details struct {
		Input struct {
			Cached int64 `json:"cached_tokens"`
		} `json:"input_tokens_details"`
		Output struct {
			Reasoning int64 `json:"reasoning_tokens"`
		} `json:"output_tokens_details"`
	}
	_ = json.Unmarshal(raw, &details)
	if value.Cached == 0 {
		value.Cached = details.Input.Cached
	}
	if value.Reasoning == 0 {
		value.Reasoning = details.Output.Reasoning
	}
	return value
}
func (s *Store) recordAuxiliaryUsage(taskID string, response map[string]any) {
	value := usageFromResponse(response)
	if value.Total == 0 && value.Input+value.Output == 0 {
		return
	}
	_ = s.recordTokenUsage(taskID, id("aux_usage"), value, "auxiliary_model")
}
