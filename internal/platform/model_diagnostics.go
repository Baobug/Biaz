package platform

import (
	"baiz/internal/modelapi"
	"database/sql"
	"fmt"
)

func (rt *RuntimeIntegration) recordModelDiagnostic(task Task, run RuntimeRun, d modelapi.Diagnostic) {
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		current, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		row, err := get[RuntimeRun](tx, "runtime_run", run.ID)
		if err != nil {
			return err
		}
		if current.Status != "running" || row.Status != "running" {
			return nil
		}
		if len(row.ModelDiagnostics) >= 30 {
			return nil
		}
		row.ModelDiagnostics = append(row.ModelDiagnostics, d)
		if err = save(tx, "runtime_run", row.ID, row); err != nil {
			return err
		}
		event(&current, "model_error", fmt.Sprintf("模型通道 · %s/%s · %s · 请求尝试 %d/3（含子线程）", d.Operation, d.Phase, d.Message, d.Attempt))
		return save(tx, "task", current.ID, current)
	})
}
