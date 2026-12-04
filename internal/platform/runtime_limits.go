package platform

import (
	"database/sql"
	"net/http"
)

type RuntimeLimits struct {
	AgentConcurrency     int `json:"agent_concurrency"`
	ToolConcurrency      int `json:"tool_concurrency"`
	LightToolConcurrency int `json:"light_tool_concurrency"`
	ToolMemoryMiB        int `json:"tool_memory_mib"`
}

func defaultRuntimeLimits() RuntimeLimits {
	return RuntimeLimits{AgentConcurrency: 3, ToolConcurrency: 2, LightToolConcurrency: 3, ToolMemoryMiB: 6144}
}

func normalizedRuntimeLimits(v RuntimeLimits) RuntimeLimits {
	if v.LightToolConcurrency == 0 {
		v.LightToolConcurrency = defaultRuntimeLimits().LightToolConcurrency
	}
	if v.ToolMemoryMiB == 0 {
		v.ToolMemoryMiB = 6144
	}
	return v
}

func (s *Store) RuntimeLimits() (RuntimeLimits, error) {
	if cached := s.runtimeLimits.Load(); cached != nil {
		return *cached, nil
	}
	value := defaultRuntimeLimits()
	err := s.transaction(func(tx *sql.Tx) error {
		saved, err := get[RuntimeLimits](tx, "runtime_meta", "runtime_meta:limits")
		if err == errNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		value = normalizedRuntimeLimits(saved)
		return nil
	})
	if err == nil {
		s.runtimeLimits.CompareAndSwap(nil, &value)
	}
	if current := s.runtimeLimits.Load(); current != nil {
		return *current, err
	}
	return value, err
}

func (s *Store) SaveRuntimeLimits(value RuntimeLimits) (RuntimeLimits, error) {
	s.runtimeLimitsMu.Lock()
	defer s.runtimeLimitsMu.Unlock()
	value = normalizedRuntimeLimits(value)
	if value.AgentConcurrency < 1 || value.AgentConcurrency > 16 || value.ToolConcurrency < 1 || value.ToolConcurrency > 8 {
		return RuntimeLimits{}, bad("Agent 并发须为1–16，工具并发须为1–8的整数")
	}
	if value.LightToolConcurrency < 1 || value.LightToolConcurrency > 4 || value.ToolMemoryMiB < 4096 || value.ToolMemoryMiB > 65536 {
		return RuntimeLimits{}, bad("轻量工具并发须为1–4，工具内存预算须为4096–65536 MiB")
	}
	err := s.transaction(func(tx *sql.Tx) error { return save(tx, "runtime_meta", "runtime_meta:limits", value) })
	if err == nil {
		s.runtimeLimits.Store(&value)
	}
	return value, err
}

func (s *Store) registerRuntimeLimits(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/runtime/limits", func(w http.ResponseWriter, r *http.Request) {
		value, err := s.RuntimeLimits()
		respond(w, 200, value, err)
	})
	mux.HandleFunc("PUT /api/runtime/limits", func(w http.ResponseWriter, r *http.Request) {
		var value RuntimeLimits
		if !jsonBody(w, r, &value) {
			return
		}
		saved, err := s.SaveRuntimeLimits(value)
		respond(w, 200, saved, err)
	})
}
