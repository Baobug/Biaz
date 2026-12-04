package platform

import (
	"database/sql"
	"fmt"
	"net/http"

	"baiz/internal/guard"
)

func effectiveGuardPolicy(t Task) guard.PolicySnapshot {
	if t.GuardPolicy != nil {
		return *t.GuardPolicy
	}
	return guard.DefaultPolicy(t.ID, "legacy_default")
}

func ensureTaskGuardPolicyTx(tx *sql.Tx, t *Task) error {
	policy := effectiveGuardPolicy(*t)
	if err := policy.Validate(t.ID); err != nil {
		return bad(err.Error())
	}
	t.GuardPolicy = &policy
	key := fmt.Sprintf("%s_v%d", t.ID, policy.Revision)
	old, err := get[guard.PolicySnapshot](tx, "task_guard_policy", key)
	if err != nil && err != errNotFound {
		return err
	}
	if err == nil && old.Digest != policy.Digest {
		return &Error{409, "策略版本与历史快照不一致"}
	}
	return save(tx, "task_guard_policy", key, policy)
}

func (s *Store) TaskGuardPolicy(taskID string) (guard.PolicySnapshot, error) {
	var policy guard.PolicySnapshot
	err := s.transaction(func(tx *sql.Tx) error {
		task, err := get[Task](tx, "task", taskID)
		if err != nil {
			return err
		}
		policy = effectiveGuardPolicy(task)
		return policy.Validate(task.ID)
	})
	return policy, err
}

type GuardPolicyUpdate struct {
	Revision int `json:"revision"`
	Server   struct {
		BlockedMethods      *[]string `json:"blocked_methods"`
		BlockDestructiveSQL *bool     `json:"block_destructive_sql"`
		BlockBulkTransfer   *bool     `json:"block_bulk_transfer"`
		BlockMassProbing    *bool     `json:"block_mass_probing"`
		BlockServiceDamage  *bool     `json:"block_service_damage"`
	} `json:"server"`
}

// Draft-only updates preserve the existing task setting contract. A running
// model cannot loosen its own policy through a returned JSON or tool argument.
func (s *Store) UpdateTaskGuardPolicy(taskID string, input GuardPolicyUpdate) (guard.PolicySnapshot, error) {
	var out guard.PolicySnapshot
	err := s.transaction(func(tx *sql.Tx) error {
		task, err := get[Task](tx, "task", taskID)
		if err != nil {
			return err
		}
		if task.Status != "draft" {
			return &Error{409, "任务入队后护栏策略已固定；请在草稿阶段设置"}
		}
		if err = ensureTaskGuardPolicyTx(tx, &task); err != nil {
			return err
		}
		out = *task.GuardPolicy
		if out.Revision != input.Revision {
			return &Error{409, "策略版本已变化，请刷新后重试"}
		}
		patch := input.Server
		if patch.BlockedMethods != nil {
			out.Server.BlockedMethods = append([]string{}, (*patch.BlockedMethods)...)
		}
		if patch.BlockDestructiveSQL != nil {
			out.Server.BlockDestructiveSQL = *patch.BlockDestructiveSQL
		}
		if patch.BlockBulkTransfer != nil {
			out.Server.BlockBulkTransfer = *patch.BlockBulkTransfer
		}
		if patch.BlockMassProbing != nil {
			out.Server.BlockMassProbing = *patch.BlockMassProbing
		}
		if patch.BlockServiceDamage != nil {
			out.Server.BlockServiceDamage = *patch.BlockServiceDamage
		}
		out.Revision++
		out.Source = "user"
		out.Seal()
		if err = out.Validate(task.ID); err != nil {
			return bad(err.Error())
		}
		task.GuardPolicy = &out
		if err = ensureTaskGuardPolicyTx(tx, &task); err != nil {
			return err
		}
		event(&task, "guard_policy", fmt.Sprintf("已保存服务端护栏策略 v%d；入队后固定版本，设备准备与本机产出保留独立校验。", out.Revision))
		return save(tx, "task", task.ID, task)
	})
	return out, err
}

func (s *Store) registerTaskGuardPolicy(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tasks/{id}/guard-policy", func(w http.ResponseWriter, r *http.Request) {
		policy, err := s.TaskGuardPolicy(r.PathValue("id"))
		respond(w, 200, policy, err)
	})
	mux.HandleFunc("PUT /api/tasks/{id}/guard-policy", func(w http.ResponseWriter, r *http.Request) {
		var input GuardPolicyUpdate
		if !jsonBody(w, r, &input) {
			return
		}
		policy, err := s.UpdateTaskGuardPolicy(r.PathValue("id"), input)
		respond(w, 200, policy, err)
	})
}
