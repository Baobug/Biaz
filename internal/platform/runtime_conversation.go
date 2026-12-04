package platform

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"

	"baiz/internal/agent"
)

type conversationItem struct {
	file       *os.File
	pending    string
	bytes      int
	delta      bool
	done       bool
	digest     hash.Hash
	threadFile *os.File
	label      string
}

type runtimeConversation struct {
	mu         sync.Mutex
	root       *os.Root
	base       string
	secrets    *secretSet
	items      map[string]*conversationItem
	index      *os.File
	transcript *os.File
	lastSync   time.Time
	totalBytes int
	lastItem   *conversationItem
}

func conversationPart(id string) string {
	if safeStorageID(id) && len(id) <= 60 {
		return id
	}
	hash := sha256.Sum256([]byte(id))
	return hex.EncodeToString(hash[:16])
}

func newRuntimeConversation(workspace, runID string, secrets *secretSet) (*runtimeConversation, error) {
	base := filepath.Join("artifacts", "conversations", conversationPart(runID))
	if _, err := workspaceDir(workspace, base); err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	index, err := r.OpenFile(filepath.Join(base, "index.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		r.Close()
		return nil, err
	}
	transcript, err := r.OpenFile(filepath.Join(base, "conversation.md"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		index.Close()
		r.Close()
		return nil, err
	}
	return &runtimeConversation{root: r, base: base, secrets: secrets, items: map[string]*conversationItem{}, index: index, transcript: transcript}, nil
}

func (c *runtimeConversation) record(ev agent.MessageObservation) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := ev.ThreadID + "\x00" + ev.TurnID + "\x00" + ev.ItemID
	item := c.items[key]
	if item == nil {
		if len(c.items) >= 2048 {
			return fmt.Errorf("会话消息超过2048项，已保留流式产出")
		}
		keyHash := sha256.Sum256([]byte(key))
		path := filepath.Join(c.base, conversationPart(ev.ThreadID)+"-"+hex.EncodeToString(keyHash[:])+".md")
		f, err := c.root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(map[string]string{"thread_id": ev.ThreadID, "turn_id": ev.TurnID, "item_id": ev.ItemID, "path": filepath.ToSlash(path)})
		if _, err = c.index.Write(append(raw, '\n')); err != nil {
			f.Close()
			return err
		}
		threadDir := filepath.Join(c.base, conversationPart(ev.ThreadID))
		if err = c.root.MkdirAll(threadDir, 0700); err != nil {
			f.Close()
			return err
		}
		threadFile, err := c.root.OpenFile(filepath.Join(threadDir, "conversation.md"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			f.Close()
			return err
		}
		label := fmt.Sprintf("\n\n### thread=%s turn=%s item=%s\n\n", conversationPart(ev.ThreadID), conversationPart(ev.TurnID), conversationPart(ev.ItemID))
		if _, err = threadFile.WriteString(label); err != nil {
			f.Close()
			threadFile.Close()
			return err
		}
		item = &conversationItem{file: f, digest: sha256.New(), threadFile: threadFile, label: label}
		c.items[key] = item
	}
	if item.done {
		return nil
	}
	if ev.Completed && item.delta && ev.Text != "" {
		finalHash := sha256.Sum256([]byte(ev.Text))
		if !bytes.Equal(finalHash[:], item.digest.Sum(nil)) {
			ev.Text = "\n\n[宿主：完成事件全文，增量与最终文本不同]\n" + ev.Text
		} else {
			ev.Text = ""
		}
	}
	if ev.Text != "" {
		if item.bytes+len(ev.Text) > 8<<20 {
			return fmt.Errorf("单项会话消息超过8 MiB，停止运行并保留已有产出")
		}
		item.pending += ev.Text
		item.bytes += len(ev.Text)
	}
	if !ev.Completed {
		_, _ = item.digest.Write([]byte(ev.Text))
	}
	item.delta = item.delta || !ev.Completed
	if err := c.flush(item, ev.Completed); err != nil {
		return err
	}
	if ev.Completed {
		item.done = true
		if err := item.threadFile.Sync(); err != nil {
			return err
		}
		if err := item.threadFile.Close(); err != nil {
			return err
		}
		return item.file.Close()
	}
	return nil
}

// Preserve original streaming bytes, holding only an incomplete UTF-8 suffix.
func (c *runtimeConversation) flush(item *conversationItem, final bool) error {
	cut := len(item.pending)
	if !final {
		for cut > 0 && !utf8.ValidString(item.pending[:cut]) {
			cut--
		}
	}
	if cut == 0 {
		return nil
	}
	text := item.pending[:cut]
	prefix := ""
	if c.lastItem != item {
		prefix = item.label
	}
	if c.totalBytes+len(text)+len(prefix) > 64<<20 {
		return fmt.Errorf("流式会话超过64MiB，保留已有产出并停止重复展开")
	}
	if _, err := item.file.WriteString(text); err != nil {
		return err
	}
	if _, err := item.threadFile.WriteString(text); err != nil {
		return err
	}
	if _, err := c.transcript.WriteString(prefix + text); err != nil {
		return err
	}
	c.totalBytes += len(text) + len(prefix)
	c.lastItem = item
	item.pending = item.pending[cut:]
	if time.Since(c.lastSync) > time.Second {
		if err := item.file.Sync(); err != nil {
			return err
		}
		if err := item.threadFile.Sync(); err != nil {
			return err
		}
		if err := c.transcript.Sync(); err != nil {
			return err
		}
		if err := c.index.Sync(); err != nil {
			return err
		}
		c.lastSync = time.Now()
	}
	return nil
}

func (c *runtimeConversation) syncCheckpoint() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, item := range c.items {
		if !item.done {
			if err := c.flush(item, false); err != nil {
				return err
			}
			if err := item.file.Sync(); err != nil {
				return err
			}
			if err := item.threadFile.Sync(); err != nil {
				return err
			}
		}
	}
	if err := c.transcript.Sync(); err != nil {
		return err
	}
	return c.index.Sync()
}

func (c *runtimeConversation) close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var result error
	for _, item := range c.items {
		if !item.done {
			if err := c.flush(item, true); err != nil {
				result = err
			}
			if err := item.file.Close(); err != nil {
				result = err
			}
			if err := item.threadFile.Close(); err != nil {
				result = err
			}
		}
	}
	if err := c.index.Close(); err != nil {
		result = err
	}
	if err := c.transcript.Close(); err != nil {
		result = err
	}
	if err := c.root.Close(); err != nil {
		result = err
	}
	return result
}
