package platform

import (
	"baiz/internal/appidentity"
	"context"
	"database/sql"
	"path/filepath"
	"time"

	"baiz/internal/agent"
	"baiz/internal/provider"
	"baiz/internal/storage"
)

type auxiliaryJob struct {
	taskID string
	cancel context.CancelFunc
	done   chan struct{}
}

// Called with rt.mu held; the caller durably admits the request before launch.
func (rt *RuntimeIntegration) launchAuxiliary(id, taskID string, duration time.Duration, fn func(context.Context)) {
	ctx, cancel := context.WithTimeout(context.Background(), duration)
	job := auxiliaryJob{taskID, cancel, make(chan struct{})}
	if rt.auxJobs == nil {
		rt.auxJobs = map[string]auxiliaryJob{}
	}
	rt.auxJobs[id] = job
	rt.auxWG.Add(1)
	go func() {
		defer rt.auxWG.Done()
		defer cancel()
		defer close(job.done)
		defer func() { rt.mu.Lock(); delete(rt.auxJobs, id); rt.mu.Unlock() }()
		fn(ctx)
	}()
}
func (rt *RuntimeIntegration) stopTaskAuxiliary(ctx context.Context, taskID string) error {
	rt.mu.Lock()
	jobs := []auxiliaryJob{}
	for _, j := range rt.auxJobs {
		if j.taskID == taskID {
			j.cancel()
			jobs = append(jobs, j)
		}
	}
	rt.mu.Unlock()
	for _, j := range jobs {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-j.done:
		}
	}
	return nil
}
func (rt *RuntimeIntegration) auxiliarySpec(t Task, roleID string, modules ...string) (agent.Spec, error) {
	module := t.Module
	if len(modules) > 0 {
		module = modules[0]
	}
	b := runtimeForModule(t, module)
	if b == nil {
		b = t.ValidationRuntime
	}
	if b == nil {
		return agent.Spec{}, bad("任务没有已保存的模型配置")
	}
	root, err := rt.store.taskDirectory(t)
	if err != nil {
		return agent.Spec{}, err
	}
	var token string
	err = rt.store.transaction(func(tx *sql.Tx) error {
		var e error
		token, e = rt.store.currentProviderToken(tx, b.Provider)
		return e
	})
	if err != nil {
		return agent.Spec{}, err
	}
	limits, err := rt.store.RuntimeLimits()
	if err != nil {
		return agent.Spec{}, err
	}
	return agent.Spec{RoleID: roleID, TaskID: t.ID, Workspace: root, Home: appidentity.AgentHome(root), Database: filepath.Join(rt.store.Root, "agent.sqlite"), Model: b.Provider.Model, Provider: provider.New(providerConfig(b.Provider, token)), ContextWindow: b.Provider.ContextWindow, MaxOutput: b.Provider.MaxOutputTokens, Concurrency: limits.AgentConcurrency, ToolConcurrency: limits.LightToolConcurrency, MaxDepth: -1}, nil
}
func (rt *RuntimeIntegration) recoverAuxiliary() {
	if db, err := storage.Open(filepath.Join(rt.store.Root, "agent.sqlite")); err == nil {
		_ = db.InterruptModelCalls("")
		db.Close()
	}
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		for _, kind := range []string{"side_question", "finding_retest"} {
			_, err := tx.Exec(`UPDATE records SET body=json_set(body,'$.status','interrupted','$.error','宿主重启中断，已保存的输出与证据保留；不会自动重放请求','$.ended_at',?) WHERE kind=? AND json_extract(body,'$.status')='running'`, now(), kind)
			if err != nil {
				return err
			}
		}
		return nil
	})
}
