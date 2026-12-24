package controller

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const auditMemoryLimit = 1000

type AuditEntry struct {
	Time       time.Time `json:"time"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	Status     int       `json:"status"`
	RemoteAddr string    `json:"remote_addr,omitempty"`
	DurationMS int64     `json:"duration_ms"`
}

type AuditLog struct {
	mu      sync.Mutex
	path    string
	entries []AuditEntry
}

func OpenAuditLog(path string) (*AuditLog, error) {
	a := &AuditLog{path: path}
	if path == "" {
		return a, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err == nil {
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 64*1024), 1<<20)
		for scanner.Scan() {
			var entry AuditEntry
			if json.Unmarshal(scanner.Bytes(), &entry) == nil {
				a.entries = append(a.entries, entry)
			}
		}
		_ = f.Close()
		if len(a.entries) > auditMemoryLimit {
			a.entries = a.entries[len(a.entries)-auditMemoryLimit:]
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return a, nil
}

func (a *AuditLog) Record(entry AuditEntry) {
	if a == nil {
		return
	}
	if entry.Time.IsZero() {
		entry.Time = time.Now().UTC()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, entry)
	if len(a.entries) > auditMemoryLimit {
		a.entries = a.entries[len(a.entries)-auditMemoryLimit:]
	}
	if a.path != "" {
		data, err := json.Marshal(entry)
		if err == nil {
			if f, err := os.OpenFile(a.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				_, _ = f.Write(append(data, '\n'))
				_ = f.Sync()
				_ = f.Close()
			}
		}
	}
}

// Tail returns up to limit most recent entries, oldest first.
func (a *AuditLog) Tail(limit int) []AuditEntry {
	if a == nil {
		return []AuditEntry{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if limit <= 0 || limit > len(a.entries) {
		limit = len(a.entries)
	}
	out := make([]AuditEntry, limit)
	copy(out, a.entries[len(a.entries)-limit:])
	return out
}
