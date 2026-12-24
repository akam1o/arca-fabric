package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akam1o/arca-fabric/internal/model"
)

func TestAuditLogRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	audit, err := OpenAuditLogOptions(path, 180, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		audit.Record(AuditEntry{Method: http.MethodPost, Path: "/v1/tenants", Status: http.StatusCreated})
	}
	for _, name := range []string{path, path + ".1", path + ".2"} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatalf("expected rotated audit file %s: %v", name, err)
		}
		if info.Size() == 0 {
			t.Fatalf("rotated audit file %s is empty", name)
		}
	}
	if _, err := os.Stat(path + ".3"); !os.IsNotExist(err) {
		t.Fatalf("expected at most 2 rotated files, .3 stat err=%v", err)
	}
	if got := len(audit.Tail(100)); got != 20 {
		t.Fatalf("in-memory tail = %d, want 20", got)
	}
	reloaded, err := OpenAuditLogOptions(path, 180, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(reloaded.Tail(100)); got == 0 || got >= 20 {
		t.Fatalf("reloaded current audit entries = %d, want between 1 and 19", got)
	}
}

func TestAuditLogRetentionPrunesOldEntries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	audit, err := OpenAuditLogWithRetention(path, 1<<20, 2, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	audit.Record(AuditEntry{Time: now.Add(-2 * time.Hour), Method: http.MethodPost, Path: "/old", Status: http.StatusCreated})
	audit.Record(AuditEntry{Time: now.Add(-10 * time.Minute), Method: http.MethodPost, Path: "/new", Status: http.StatusCreated})
	if err := audit.Prune(now); err != nil {
		t.Fatal(err)
	}
	tail := audit.Tail(10)
	if len(tail) != 1 || tail[0].Path != "/new" {
		t.Fatalf("in-memory tail after prune = %+v", tail)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "/old") || !strings.Contains(string(data), "/new") {
		t.Fatalf("unexpected audit file after prune: %s", data)
	}
	reloaded, err := OpenAuditLogWithRetention(path, 1<<20, 2, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Tail(10); len(got) != 1 || got[0].Path != "/new" {
		t.Fatalf("reloaded tail after prune = %+v", got)
	}
}

func TestAuditMetricsAndBackupRecovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	auditPath := filepath.Join(dir, "audit.log")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	audit, err := OpenAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(store, "secret")
	srv.Audit = audit
	do := func(method, target, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, target, &buf)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	if rec := do(http.MethodPost, "/v1/tenants", "secret", map[string]string{"id": "t1"}); rec.Code != http.StatusCreated {
		t.Fatalf("create t1 = %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/v1/tenants", "secret", map[string]string{"id": "t1"}); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate t1 = %d", rec.Code)
	}
	if rec := do(http.MethodPost, "/v1/tenants", "secret", map[string]string{"id": "t2"}); rec.Code != http.StatusCreated {
		t.Fatalf("create t2 = %d", rec.Code)
	}

	rec := do(http.MethodGet, "/metrics", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics = %d", rec.Code)
	}
	metrics := rec.Body.String()
	for _, want := range []string{
		`arca_fabric_resources{type="tenants"} 2`,
		`arca_fabric_http_requests_total{method="POST",status="201"} 2`,
		`arca_fabric_http_requests_total{method="POST",status="409"} 1`,
	} {
		if !strings.Contains(metrics, want) {
			t.Fatalf("metrics missing %q:\n%s", want, metrics)
		}
	}

	rec = do(http.MethodGet, "/v1/audit?limit=10", "secret", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("audit = %d (%s)", rec.Code, rec.Body.String())
	}
	var auditResp struct {
		Entries []AuditEntry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &auditResp); err != nil {
		t.Fatal(err)
	}
	if len(auditResp.Entries) < 3 {
		t.Fatalf("expected mutation audit entries, got %+v", auditResp.Entries)
	}
	if auditResp.Entries[0].Method != http.MethodPost || auditResp.Entries[0].Path != "/v1/tenants" {
		t.Fatalf("unexpected audit entry: %+v", auditResp.Entries[0])
	}
	if strings.Contains(rec.Body.String(), "secret") {
		t.Fatal("audit log leaked bearer token")
	}
	reloadedAudit, err := OpenAuditLog(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloadedAudit.Tail(10)) < 3 {
		t.Fatal("audit entries were not persisted")
	}

	// Corrupt the primary state file; OpenStore must recover the previous
	// valid revision from state.json.bak and restore the primary file.
	if err := os.WriteFile(path, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	recovered, err := OpenStore(path)
	if err != nil {
		t.Fatalf("recover store: %v", err)
	}
	if !recovered.RecoveredFromBackup {
		t.Fatal("expected RecoveredFromBackup=true")
	}
	_ = recovered.View(func(st *model.State) error {
		if _, ok := st.Tenants["t1"]; !ok {
			t.Fatal("recovered state lost t1")
		}
		if _, ok := st.Tenants["t2"]; ok {
			t.Fatal("recovered state unexpectedly has t2 (backup should be previous revision)")
		}
		if st.Revision != 2 {
			t.Fatalf("recovered revision = %d, want 2", st.Revision)
		}
		return nil
	})
	again, err := OpenStore(path)
	if err != nil {
		t.Fatalf("reopen restored state: %v", err)
	}
	if again.RecoveredFromBackup {
		t.Fatal("restored primary state should load without recovery")
	}
}
