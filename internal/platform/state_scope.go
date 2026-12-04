package platform

import (
	"database/sql"
	"encoding/json"
)

func scopedTasks(tx *sql.Tx, projectID, taskID string) ([]Task, error) {
	where, args := "kind='task'", []any{}
	if taskID != "" {
		where += " AND id=?"
		args = append(args, taskID)
	} else if projectID != "" {
		where += " AND json_extract(body,'$.project_id')=?"
		args = append(args, projectID)
	}
	rows, err := tx.Query("SELECT body FROM records WHERE "+where+" ORDER BY rowid DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []Task{}
	for rows.Next() {
		var raw []byte
		var task Task
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &task); err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func taskCatalog(tx *sql.Tx, projectID string) ([]TaskSummary, error) {
	where, args := "kind='task'", []any{}
	if projectID != "" {
		where += " AND json_extract(body,'$.project_id')=?"
		args = append(args, projectID)
	}
	rows, err := tx.Query("SELECT id,json_extract(body,'$.project_id'),json_extract(body,'$.name'),json_extract(body,'$.module'),json_extract(body,'$.status') FROM records WHERE "+where+" ORDER BY rowid DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []TaskSummary{}
	for rows.Next() {
		var item TaskSummary
		if err = rows.Scan(&item.ID, &item.ProjectID, &item.Name, &item.Module, &item.Status); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
