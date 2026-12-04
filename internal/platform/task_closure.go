package platform

import "slices"

func closureEnded(task Task) bool {
	return task.EndedAt != "" && (task.Status == "blocked" || terminalTask(task.Status))
}

func markDeliveredReport(task *Task) bool {
	for _, file := range task.ReportFiles {
		if file.Module != "host" || file.Path == "" || file.Status != "published" && file.Status != "host_assembled" {
			continue
		}
		for index := range task.Nodes {
			if task.Nodes[index].Kind == "report" {
				task.Nodes[index].Status = "completed"
				task.Nodes[index].Summary = "宿主已登记报告文件"
				if file.Partial {
					task.Nodes[index].Summary = "宿主已登记阶段报告；验证仍有缺口"
				}
			}
		}
		return true
	}
	return false
}

func presentClosure(task *Task) {
	if task.Mode != "native" || !closureEnded(*task) {
		return
	}
	task.Nodes = slices.Clone(task.Nodes)
	delivered := markDeliveredReport(task)
	known := map[string]bool{}
	for _, item := range task.Evidence {
		known[item.ID] = true
	}
	for index := range task.Nodes {
		node := &task.Nodes[index]
		if node.Kind == "report" && !delivered {
			node.Status = "unrecorded"
			node.Summary = "尚无宿主交付的报告记录"
			continue
		}
		if node.Status != "pending" {
			continue
		}
		if node.Module == validationModule && node.Kind == "dynamic" && task.Validation != nil && task.Validation.Status == "blocked" {
			node.Status = "blocked"
			node.Summary = "验证阶段结束，仍有阻塞条件"
			continue
		}
		if node.Kind == "analysis" && node.Summary == "模型实际执行路线" && slices.ContainsFunc(node.EvidenceIDs, func(id string) bool { return known[id] }) {
			node.Status = "completed"
			continue
		}
		node.Status = "unrecorded"
		node.Summary = "任务已结束，未找到该节点的执行记录"
	}
}

func closureSnapshot(task Task) map[string]any {
	presentClosure(&task)
	counts := map[string]int{}
	run := ""
	if task.Validation != nil {
		run = task.Validation.RunID
		for _, candidate := range task.Validation.Candidates {
			counts[candidate.Status]++
		}
	}
	commands := map[string]string{}
	for _, command := range task.Commands {
		commands[command.ID] = command.RunID
	}
	attempts := make([]map[string]any, 0, len(task.ValidationAttempts))
	for _, attempt := range task.ValidationAttempts {
		sources := map[string]string{}
		for _, ref := range attempt.EvidenceIDs {
			if source, ok := commands[ref]; ok {
				sources[ref] = source
			}
		}
		attempts = append(attempts, map[string]any{"id": attempt.ID, "candidate_id": attempt.FindingID, "run_id": attempt.RunID, "status": attempt.Status, "evidence_ids": attempt.EvidenceIDs, "command_source_runs": sources})
	}
	return map[string]any{
		"schema_version": 1, "project_id": task.ProjectID, "task_id": task.ID, "run_id": run, "ended_at": task.EndedAt, "status": task.Status,
		"validation": task.Validation, "attempts": attempts, "candidate_status_counts": counts, "pending_validation": validationPendingWork(task),
		"nodes": task.Nodes, "coverage_registered": len(task.Features) > 0, "coverage": task.Features, "report_files": task.ReportFiles,
	}
}
