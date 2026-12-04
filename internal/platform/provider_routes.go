package platform

import (
	"baiz/internal/modelapi"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type providerPreset struct {
	BillingMode string `json:"billing_mode,omitempty"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	ShortName   string `json:"short_name,omitempty"`
	BaseURL     string `json:"base_url"`
	APIFormat   string `json:"api_format"`
	AuthMode    string `json:"auth_mode"`
	Featured    bool   `json:"featured,omitempty"`
	DocsURL     string `json:"docs_url,omitempty"`
	Note        string `json:"note,omitempty"`
}

//go:embed provider-presets.json
var providerPresetData []byte

var providerPresets = func() []providerPreset {
	var values []providerPreset
	if err := json.Unmarshal(providerPresetData, &values); err != nil {
		panic("invalid built-in provider catalog")
	}
	return values
}()

func providerConfig(p RuntimeItem, token string) modelapi.Config {
	return modelapi.Config{BaseURL: p.BaseURL, Model: p.Model, Token: token, Format: p.APIFormat, AuthMode: p.AuthMode, MaxOutputTokens: p.MaxOutputTokens}
}
func (s *Store) registerProviderRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/runtime/providers/test", s.handleProviderTest)
	mux.HandleFunc("GET /api/runtime/provider-presets", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]any{"presets": providerPresets})
	})
	mux.HandleFunc("POST /api/runtime/providers/models", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ProviderID string `json:"provider_id"`
			AuthMode   string `json:"auth_mode"`
			BaseURL    string `json:"base_url"`
			APIFormat  string `json:"api_format"`
			Token      string `json:"token"`
		}
		if !jsonBody(w, r, &in) {
			return
		}
		in.Token = strings.TrimSpace(in.Token)
		in.BaseURL = modelapi.BaseURL(in.BaseURL)
		in.APIFormat = modelapi.Format(in.APIFormat)
		if !secureEndpoint(in.BaseURL) || !modelapi.ValidFormat(in.APIFormat) || !modelapi.ValidAuthMode(in.AuthMode) || len(in.Token) > 16000 || strings.ContainsAny(in.Token, "\r\n") {
			respond(w, 400, nil, bad("请填写有效的 API 地址、协议和 Key"))
			return
		}
		token := strings.TrimSpace(in.Token)
		if token == "" && in.ProviderID != "" {
			e := s.transaction(func(tx *sql.Tx) error {
				p, e := get[RuntimeItem](tx, "runtime_providers", "runtime_providers:"+in.ProviderID)
				if e != nil {
					return e
				}
				if modelapi.BaseURL(p.BaseURL) != in.BaseURL || modelapi.Format(p.APIFormat) != in.APIFormat || modelapi.EffectiveAuth(p.AuthMode, p.APIFormat) != modelapi.EffectiveAuth(in.AuthMode, in.APIFormat) {
					return bad("地址或协议已变更，请重新输入 API Key 后获取模型")
				}
				token, e = s.runtimeSecret(tx, p.CredentialRef)
				return e
			})
			if e != nil {
				respond(w, 400, nil, e)
				return
			}
		}
		if token == "" {
			respond(w, 400, nil, bad("请先填写 API Key，或选择已保存凭证的 Provider"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		models, truncated, e := modelapi.New(modelapi.Config{BaseURL: in.BaseURL, Format: in.APIFormat, AuthMode: in.AuthMode, Token: token}).Models(ctx)
		if e != nil {
			respond(w, 502, nil, &Error{502, e.Error() + "；若服务未开放模型列表，可手工填写模型 ID"})
			return
		}
		reply(w, 200, map[string]any{"models": models, "truncated": truncated})
	})
}

// A connection test exercises the selected protocol and model, independently
// of model discovery, and never creates a provider or a task.
func (s *Store) handleProviderTest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProviderID string `json:"provider_id"`
		BaseURL    string `json:"base_url"`
		APIFormat  string `json:"api_format"`
		AuthMode   string `json:"auth_mode"`
		Token      string `json:"token"`
		Model      string `json:"model"`
	}
	if !jsonBody(w, r, &in) {
		return
	}
	in.Token = strings.TrimSpace(in.Token)
	in.BaseURL = modelapi.BaseURL(in.BaseURL)
	in.APIFormat = modelapi.Format(in.APIFormat)
	if !secureEndpoint(in.BaseURL) || !modelapi.ValidFormat(in.APIFormat) || !modelapi.ValidAuthMode(in.AuthMode) || len(in.Token) > 16000 || strings.ContainsAny(in.Token, "\r\n") || strings.TrimSpace(in.Model) == "" || len(in.Model) > 200 || strings.ContainsAny(in.Model, "\r\n") {
		respond(w, 400, nil, bad("请填写有效的地址、协议、模型和 API Key"))
		return
	}
	token := strings.TrimSpace(in.Token)
	if token == "" && in.ProviderID != "" {
		err := s.transaction(func(tx *sql.Tx) error {
			p, err := get[RuntimeItem](tx, "runtime_providers", "runtime_providers:"+in.ProviderID)
			if err != nil {
				return err
			}
			if modelapi.BaseURL(p.BaseURL) != in.BaseURL || modelapi.Format(p.APIFormat) != in.APIFormat || modelapi.EffectiveAuth(p.AuthMode, p.APIFormat) != modelapi.EffectiveAuth(in.AuthMode, in.APIFormat) {
				return bad("地址或协议已变更，请重新输入 API Key 后测试")
			}
			token, err = s.runtimeSecret(tx, p.CredentialRef)
			return err
		})
		if err != nil {
			respond(w, 400, nil, err)
			return
		}
	}
	if token == "" {
		respond(w, 400, nil, bad("请填写 API Key 或选择已保存凭证的 Provider"))
		return
	}
	start := time.Now()
	client := modelapi.New(modelapi.Config{BaseURL: in.BaseURL, Format: in.APIFormat, AuthMode: in.AuthMode, Model: in.Model, Token: token})
	response, attempts, err := testModelConnection(r.Context(), 250*time.Millisecond, func(ctx context.Context) (map[string]any, error) {
		return client.Respond(ctx, map[string]any{"input": "Reply OK.", "max_output_tokens": 32, "tools": []any{}, "tool_choice": "none"})
	})
	if err != nil {
		problem := map[string]any{"error": fmt.Sprintf("模型连接测试失败（尝试 %d/5）：%s", attempts, err), "attempts": attempts}
		var apiError *modelapi.APIError
		if errors.As(err, &apiError) {
			problem["diagnostic"] = map[string]any{"phase": apiError.Phase, "code": apiError.Code, "http_status": apiError.HTTPStatus, "provider_code": apiError.ProviderCode}
		}
		reply(w, 502, problem)
		return
	}
	if response["status"] == "failed" {
		respond(w, 502, nil, &Error{502, "模型返回 failed 状态，请检查模型权限及协议"})
		return
	}
	reply(w, 200, map[string]any{"ok": true, "attempts": attempts, "model": in.Model, "api_format": in.APIFormat, "duration_ms": time.Since(start).Milliseconds(), "output_limited": response["status"] == "incomplete", "saved": false})
}

func testModelConnection(ctx context.Context, backoff time.Duration, probe func(context.Context) (map[string]any, error)) (map[string]any, int, error) {
	for attempts := 0; ; {
		if err := ctx.Err(); err != nil {
			return nil, attempts, err
		}
		attempts++
		attemptCtx, cancel := context.WithTimeout(ctx, 17*time.Second)
		response, err := probe(attemptCtx)
		cancel()
		var apiErr *modelapi.APIError
		timedOut := errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &apiErr) && (apiErr.Code == "request_timeout" || apiErr.HTTPStatus == 408 || apiErr.HTTPStatus == 504))
		if !timedOut || attempts == 5 || ctx.Err() != nil {
			return response, attempts, err
		}
		timer := time.NewTimer(time.Duration(attempts) * backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, attempts, ctx.Err()
		case <-timer.C:
		}
	}
}
