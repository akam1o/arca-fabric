package controller

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	auditMemoryLimit     = 1000
	defaultAuditMaxBytes = 10 << 20
	defaultAuditMaxFiles = 5
)

type AuditEntry struct {
	Time       time.Time `json:"time"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	Status     int       `json:"status"`
	RemoteAddr string    `json:"remote_addr,omitempty"`
	DurationMS int64     `json:"duration_ms"`
}

type AuditLog struct {
	mu       sync.Mutex
	path     string
	entries  []AuditEntry
	maxBytes int64
	maxFiles int
	size     int64
}

func OpenAuditLog(path string) (*AuditLog, error) {
	return OpenAuditLogOptions(path, defaultAuditMaxBytes, defaultAuditMaxFiles)
}

func OpenAuditLogOptions(path string, maxBytes int64, maxFiles int) (*AuditLog, error) {
	a := &AuditLog{path: path, maxBytes: maxBytes, maxFiles: maxFiles}
	if path == "" {
		return a, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if info, err := os.Stat(path); err == nil {
		a.size = info.Size()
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
			data = append(data, '\n')
			if a.maxBytes > 0 && a.size > 0 && a.size+int64(len(data)) > a.maxBytes {
				a.rotate()
			}
			if f, err := os.OpenFile(a.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				if n, werr := f.Write(data); werr == nil {
					a.size += int64(n)
				}
				_ = f.Sync()
				_ = f.Close()
			}
		}
	}
}

func (a *AuditLog) rotate() {
	if a.maxFiles <= 0 {
		_ = os.Remove(a.path)
		a.size = 0
		return
	}
	_ = os.Remove(fmt.Sprintf("%s.%d", a.path, a.maxFiles))
	for i := a.maxFiles - 1; i >= 1; i-- {
		_ = os.Rename(fmt.Sprintf("%s.%d", a.path, i), fmt.Sprintf("%s.%d", a.path, i+1))
	}
	_ = os.Rename(a.path, a.path+".1")
	a.size = 0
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
