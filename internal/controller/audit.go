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
	defaultAuditRetain   = 7 * 24 * time.Hour
)

type AuditEntry struct {
	Time         time.Time `json:"time"`
	Method       string    `json:"method"`
	Path         string    `json:"path"`
	Status       int       `json:"status"`
	RemoteAddr   string    `json:"remote_addr,omitempty"`
	DurationMS   int64     `json:"duration_ms"`
	Actor        string    `json:"actor,omitempty"`
	Role         string    `json:"role,omitempty"`
	TenantID     string    `json:"tenant_id,omitempty"`
	CredentialID string    `json:"credential_id,omitempty"`
	RequestID    string    `json:"request_id,omitempty"`
}

type AuditLog struct {
	mu       sync.Mutex
	path     string
	entries  []AuditEntry
	maxBytes int64
	maxFiles int
	retain   time.Duration
	size     int64
}

func OpenAuditLog(path string) (*AuditLog, error) {
	return OpenAuditLogWithRetention(path, defaultAuditMaxBytes, defaultAuditMaxFiles, defaultAuditRetain)
}

func OpenAuditLogOptions(path string, maxBytes int64, maxFiles int) (*AuditLog, error) {
	return OpenAuditLogWithRetention(path, maxBytes, maxFiles, 0)
}

func OpenAuditLogWithRetention(path string, maxBytes int64, maxFiles int, retain time.Duration) (*AuditLog, error) {
	a := &AuditLog{path: path, maxBytes: maxBytes, maxFiles: maxFiles, retain: retain}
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
	if retain > 0 {
		_ = a.Prune(time.Now().UTC())
	}
	return a, nil
}

// Prune removes audit entries older than the configured retention duration
// from the current file, rotated files, and the in-memory tail.
func (a *AuditLog) Prune(now time.Time) error {
	if a == nil || a.retain <= 0 {
		return nil
	}
	cutoff := now.Add(-a.retain)
	a.mu.Lock()
	defer a.mu.Unlock()
	kept := a.entries[:0]
	for _, entry := range a.entries {
		if entry.Time.IsZero() || !entry.Time.Before(cutoff) {
			kept = append(kept, entry)
		}
	}
	a.entries = kept
	if a.path == "" {
		return nil
	}
	names := []string{a.path}
	for i := 1; i <= a.maxFiles; i++ {
		names = append(names, fmt.Sprintf("%s.%d", a.path, i))
	}
	for _, name := range names {
		data, err := os.ReadFile(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		var out []byte
		for _, line := range splitLines(data) {
			var entry AuditEntry
			if json.Unmarshal(line, &entry) != nil {
				continue
			}
			if entry.Time.IsZero() || !entry.Time.Before(cutoff) {
				out = append(out, line...)
				out = append(out, '\n')
			}
		}
		if name != a.path && len(out) == 0 {
			_ = os.Remove(name)
			continue
		}
		if len(out) == 0 {
			_ = os.Remove(name)
			if name == a.path {
				a.size = 0
			}
			continue
		}
		if err := writeAuditFile(name, out); err != nil {
			return err
		}
		if name == a.path {
			a.size = int64(len(out))
		}
	}
	return nil
}

func splitLines(data []byte) [][]byte {
	var lines [][]byte
	start := 0
	for i, b := range data {
		if b == '\n' {
			if i > start {
				lines = append(lines, data[start:i])
			}
			start = i + 1
		}
	}
	if start < len(data) {
		lines = append(lines, data[start:])
	}
	return lines
}

func writeAuditFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".audit-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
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
