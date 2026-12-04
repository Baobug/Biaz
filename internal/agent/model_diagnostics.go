package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"baiz/internal/agent/contract"
	"baiz/internal/localtime"
	"baiz/internal/storage"
)

func (e *engine) requestModel(ctx context.Context, id string, req contract.Request, delta func(string) error) (contract.Response, error) {
	return e.observeModel(ctx, e.spec.Provider, id, "turn", req, delta)
}
func (e *engine) observeModel(ctx context.Context, p contract.Provider, id, operation string, req contract.Request, delta func(string) error) (response contract.Response, err error) {
	start := time.Now()
	row := storage.ModelCall{ID: id, TaskID: e.state.TaskID, SessionID: e.state.ID, TurnID: e.state.TurnID, RoleID: e.state.RoleID, Model: e.spec.Model, Operation: operation, Status: "running", StartedAt: localtime.StampAt(start), Request: &req}
	if err = e.store.SaveModelCall(row); err != nil {
		return response, err
	}
	if err = e.store.Commit(&e.state, "model.started", map[string]any{"request_id": id, "operation": operation, "model": row.Model}); err != nil {
		return response, err
	}
	var partial strings.Builder
	lastSave := start
	defer func() {
		row.EndedAt = localtime.Stamp()
		row.DurationMS = time.Since(start).Milliseconds()
		if _, marshalErr := json.Marshal(response); marshalErr != nil {
			raw, _ := json.Marshal(rejectedResponseData(response))
			row.RejectedResponse = string(raw)
			row.Response = nil
		} else {
			row.Response = &response
		}
		row.Usage = response.Usage
		row.Partial = partial.String()
		row.Status = "completed"
		if row.RejectedResponse != "" {
			row.Status = "invalid"
			row.Error = "模型返回结构无效，原文保存在rejected_response，待自校正"
		}
		if err != nil {
			row.Status = "failed"
			row.Error = err.Error()
			if ctx.Err() != nil {
				row.Status = "interrupted"
			}
		}
		if response.Incomplete {
			row.Status = "incomplete"
		}
		if saveErr := e.store.SaveModelCall(row); saveErr != nil {
			err = errors.Join(err, saveErr)
		}
		if saveErr := e.store.Commit(&e.state, "model.finished", map[string]any{"request_id": id, "status": row.Status, "duration_ms": row.DurationMS, "first_token_ms": row.FirstTokenMS, "usage": row.Usage, "error": row.Error}); saveErr != nil {
			err = errors.Join(err, saveErr)
		}
	}()
	return p.Stream(ctx, req, func(text string) error {
		if row.FirstTokenMS == nil {
			n := time.Since(start).Milliseconds()
			row.FirstTokenMS = &n
		}
		partial.WriteString(text)
		if time.Since(lastSave) > 250*time.Millisecond {
			row.Partial = partial.String()
			row.DurationMS = time.Since(start).Milliseconds()
			if err := e.store.SaveModelCall(row); err != nil {
				return err
			}
			lastSave = time.Now()
		}
		if delta != nil {
			return delta(text)
		}
		return nil
	})
}

type diagnosticProvider struct {
	e         *engine
	p         contract.Provider
	operation string
}

func (p diagnosticProvider) Stream(ctx context.Context, r contract.Request, delta func(string) error) (contract.Response, error) {
	return p.e.observeModel(ctx, p.p, contract.ID("request"), p.operation, r, delta)
}
