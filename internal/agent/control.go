package agent

import (
	"baiz/internal/agent/contract"
	"baiz/internal/agent/session"
	"baiz/internal/storage"
	"context"
	"fmt"
	"path/filepath"
	"sync"
)

var active sync.Map

func Pause(database, session string) bool {
	v, ok := active.Load(database + "/" + session)
	if ok {
		v.(context.CancelFunc)()
	}
	return ok
}

// Reconcile records an explicitly supplied observation without repeating the external action.
func Reconcile(database, home, id, callID, observation string) error {
	unlock, err := session.Lock(filepath.Join(home, "locks"), id)
	if err != nil {
		return err
	}
	defer unlock()
	db, err := storage.Open(database)
	if err != nil {
		return err
	}
	defer db.Close()
	s, err := db.Load(id)
	if err != nil {
		return err
	}
	if s.Dispatching != callID || len(s.Pending) == 0 || s.Pending[0].ID != callID {
		return fmt.Errorf("pending tool call does not match")
	}
	s.Messages = append(s.Messages, contract.Message{Role: "tool", CallID: callID, Text: "用户核对的执行观察（不是自动验证结论）：" + observation})
	s.Pending = s.Pending[1:]
	s.Dispatching = ""
	s.Phase = "paused"
	s.Error = ""
	return db.Commit(&s, "tool.reconciled", map[string]string{"call_id": callID, "observation": observation})
}
