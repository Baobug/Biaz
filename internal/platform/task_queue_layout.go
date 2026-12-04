package platform

import (
	"database/sql"
	"net/http"
)

type queueDispatchControl struct {
	Paused bool `json:"paused"`
}

func queueDispatchPausedTx(tx *sql.Tx) (bool, error) {
	control, err := get[queueDispatchControl](tx, "queue_meta", "dispatch-control")
	if err == errNotFound {
		return false, nil
	}
	return control.Paused, err
}

func (s *Store) SetQueueDispatch(revision int64, paused bool) (TaskQueueState, error) {
	err := s.transaction(func(tx *sql.Tx) error {
		current, err := queueRevisionTx(tx)
		if err != nil {
			return err
		}
		if current != revision {
			return &Error{409, "队列已变化，请刷新后重试"}
		}
		if err = save(tx, "queue_meta", "dispatch-control", queueDispatchControl{paused}); err != nil {
			return err
		}
		if err = bumpQueue(tx); err != nil {
			return err
		}
		return s.dispatchModuleQueue(tx)
	})
	if err != nil {
		return TaskQueueState{}, err
	}
	return s.TaskQueue()
}

func (s *Store) registerQueueLayoutRoutes(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/queue/tasks/layout", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Revision int64      `json:"revision"`
			Stages   [][]string `json:"stages"`
		}
		if !jsonBody(w, r, &input) {
			return
		}
		mode := "serial"
		for _, stage := range input.Stages {
			if len(stage) > 1 {
				mode = "mixed"
			}
		}
		if len(input.Stages) == 1 && len(input.Stages[0]) > 1 {
			mode = "parallel"
		}
		state, err := s.applyQueuePlan(QueuePlanInput{Revision: input.Revision, Mode: mode, Stages: input.Stages}, true)
		respond(w, 200, state, err)
	})
	for _, action := range []string{"start", "hold"} {
		mux.HandleFunc("POST /api/queue/tasks/"+action, func(w http.ResponseWriter, r *http.Request) {
			var input struct {
				Revision int64 `json:"revision"`
			}
			if !jsonBody(w, r, &input) {
				return
			}
			state, err := s.SetQueueDispatch(input.Revision, action == "hold")
			respond(w, 200, state, err)
		})
	}
}

type QueueTaskSummary struct {
	Status         string `json:"status"`
	Goal           string `json:"goal"`
	Summary        string `json:"summary"`
	UpdatedAt      string `json:"updated_at"`
	CompletedNodes int    `json:"completed_nodes"`
	TotalNodes     int    `json:"total_nodes"`
	Findings       int    `json:"findings"`
}

func queueTaskSummary(t Task) *QueueTaskSummary {
	out := &QueueTaskSummary{Status: t.Status, Goal: t.Goal, UpdatedAt: t.UpdatedAt, TotalNodes: len(t.Nodes), Findings: len(t.Findings)}
	for _, node := range t.Nodes {
		if node.Status == "completed" {
			out.CompletedNodes++
		}
	}
	if t.GoalReview != nil {
		out.Summary = t.GoalReview.Summary
	}
	if out.Summary == "" && len(t.Events) > 0 {
		out.Summary = t.Events[len(t.Events)-1].Message
	}
	return out
}
