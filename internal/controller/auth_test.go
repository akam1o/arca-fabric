package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/akam1o/arca-fabric/internal/model"
)

func testDo(t *testing.T, srv *Server, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("X-Request-ID", "req-test")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func mustStatus(t *testing.T, rec *httptest.ResponseRecorder, want int, what string) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("%s = %d (%s), want %d", what, rec.Code, rec.Body.String(), want)
	}
}

func createCredentialToken(t *testing.T, srv *Server, adminToken, id, role, tenant, node string) string {
	t.Helper()
	rec := testDo(t, srv, http.MethodPost, "/v1/credentials", adminToken, map[string]any{
		"id": id, "role": role, "tenant_id": tenant, "node": node,
	})
	mustStatus(t, rec, http.StatusCreated, "create credential "+id)
	var out CredentialSecret
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Token == "" || !strings.HasPrefix(out.Token, "fabric_") {
		t.Fatalf("credential token missing or malformed: %q", out.Token)
	}
	return out.Token
}

func TestTenantCredentialsAuthorizationAndAudit(t *testing.T) {
	store, err := OpenStore("")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(store, "secret")
	srv.Audit = &AuditLog{}

	// Bootstrap with the shared token: nodes and two tenants.
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/nodes", "secret", map[string]any{
		"name": "n1", "underlay_ip": "10.255.0.1", "prefix_len": 24,
	}), http.StatusCreated, "create node")
	for _, id := range []string{"ta", "tb"} {
		mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/tenants", "secret", map[string]string{"id": id}),
			http.StatusCreated, "create tenant "+id)
	}
	tokenA := createCredentialToken(t, srv, "secret", "cred-a", RoleTenant, "ta", "")
	tokenB := createCredentialToken(t, srv, "secret", "cred-b", RoleTenant, "tb", "")

	// Tenant A creates its own resources; tenant B's resources are isolated.
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/vpcs", tokenA, map[string]string{
		"id": "va", "tenant_id": "ta", "cidr": "10.0.0.0/16",
	}), http.StatusCreated, "tenant A create vpc")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/vpcs", tokenA, map[string]string{
		"id": "va-default", "cidr": "10.1.0.0/16",
	}), http.StatusCreated, "tenant A create vpc with default tenant")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/vpcs", tokenB, map[string]string{
		"id": "vb", "tenant_id": "tb", "cidr": "10.0.0.0/16",
	}), http.StatusCreated, "tenant B create vpc")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/subnets", tokenA, map[string]string{
		"id": "sa", "vpc_id": "va", "cidr": "10.0.1.0/24",
	}), http.StatusCreated, "tenant A create subnet")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/subnets", tokenB, map[string]string{
		"id": "sb", "vpc_id": "vb", "cidr": "10.0.1.0/24",
	}), http.StatusCreated, "tenant B create subnet")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/ports", tokenA, map[string]any{
		"id": "pa", "subnet_id": "sa", "binding": map[string]string{"type": "netns", "node": "n1"},
	}), http.StatusCreated, "tenant A create port")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/ports", tokenB, map[string]any{
		"id": "pb", "subnet_id": "sb", "binding": map[string]string{"type": "netns", "node": "n1"},
	}), http.StatusCreated, "tenant B create port")

	// Cross-tenant references and mutations are rejected.
	if rec := testDo(t, srv, http.MethodPost, "/v1/vpcs", tokenA, map[string]string{
		"id": "va-evil", "tenant_id": "tb", "cidr": "10.9.0.0/16",
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant vpc create = %d, want 403", rec.Code)
	}
	if rec := testDo(t, srv, http.MethodPost, "/v1/subnets", tokenA, map[string]string{
		"id": "sa-evil", "vpc_id": "vb", "cidr": "10.0.2.0/24",
	}); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant subnet create = %d, want 404", rec.Code)
	}
	if rec := testDo(t, srv, http.MethodPost, "/v1/ports", tokenA, map[string]any{
		"id": "pa-evil", "subnet_id": "sb", "binding": map[string]string{"type": "netns", "node": "n1"},
	}); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant port create = %d, want 404", rec.Code)
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/ports/pb"},
		{http.MethodDelete, "/v1/ports/pb"},
		{http.MethodGet, "/v1/subnets/sb"},
		{http.MethodDelete, "/v1/subnets/sb"},
		{http.MethodDelete, "/v1/vpcs/vb"},
	} {
		if rec := testDo(t, srv, tc.method, tc.path, tokenA, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("tenant A %s %s = %d, want 404", tc.method, tc.path, rec.Code)
		}
	}

	// List endpoints only expose the caller's tenant.
	var vpcs []map[string]any
	rec := testDo(t, srv, http.MethodGet, "/v1/vpcs", tokenA, nil)
	mustStatus(t, rec, http.StatusOK, "tenant A list vpcs")
	if err := json.Unmarshal(rec.Body.Bytes(), &vpcs); err != nil {
		t.Fatal(err)
	}
	if len(vpcs) != 2 {
		t.Fatalf("tenant A sees %d vpcs, want 2: %s", len(vpcs), rec.Body.String())
	}
	for _, v := range vpcs {
		if v["tenant_id"] != "ta" {
			t.Fatalf("tenant A list leaked vpc %v", v)
		}
	}
	var ports []map[string]any
	rec = testDo(t, srv, http.MethodGet, "/v1/ports", tokenB, nil)
	mustStatus(t, rec, http.StatusOK, "tenant B list ports")
	if err := json.Unmarshal(rec.Body.Bytes(), &ports); err != nil {
		t.Fatal(err)
	}
	if len(ports) != 1 || ports[0]["id"] != "pb" {
		t.Fatalf("tenant B list ports = %s", rec.Body.String())
	}

	// Admin-only endpoints reject tenant credentials.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/nodes"},
		{http.MethodGet, "/v1/tenants"},
		{http.MethodGet, "/v1/credentials"},
		{http.MethodGet, "/v1/state"},
		{http.MethodGet, "/v1/audit"},
		{http.MethodGet, "/v1/evpn"},
		{http.MethodGet, "/v1/router/desired"},
	} {
		if rec := testDo(t, srv, tc.method, tc.path, tokenA, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("tenant A %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// Rotation and revocation take effect without restarting the controller.
	rec = testDo(t, srv, http.MethodPost, "/v1/credentials/cred-a/rotate", "secret", nil)
	mustStatus(t, rec, http.StatusOK, "rotate credential")
	var rotated CredentialSecret
	if err := json.Unmarshal(rec.Body.Bytes(), &rotated); err != nil {
		t.Fatal(err)
	}
	if rotated.Token == "" || rotated.Token == tokenA {
		t.Fatal("rotate did not issue a new token")
	}
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/vpcs", tokenA, nil), http.StatusUnauthorized, "old token after rotate")
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/vpcs", rotated.Token, nil), http.StatusOK, "new token after rotate")
	tokenA = rotated.Token
	mustStatus(t, testDo(t, srv, http.MethodDelete, "/v1/credentials/cred-b", "secret", nil), http.StatusNoContent, "delete credential")
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/vpcs", tokenB, nil), http.StatusUnauthorized, "deleted credential token")

	// Audit entries identify actor, role, tenant, credential, and request ID.
	rec = testDo(t, srv, http.MethodGet, "/v1/audit?limit=100", "secret", nil)
	mustStatus(t, rec, http.StatusOK, "admin audit")
	var auditResp struct {
		Entries []AuditEntry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &auditResp); err != nil {
		t.Fatal(err)
	}
	foundTenantMutation := false
	for _, e := range auditResp.Entries {
		if e.Method == http.MethodPost && e.Path == "/v1/vpcs" && e.Actor == "cred-a" && e.Role == RoleTenant && e.TenantID == "ta" && e.CredentialID == "cred-a" && e.RequestID == "req-test" {
			foundTenantMutation = true
		}
	}
	if !foundTenantMutation {
		t.Fatalf("audit missing tenant actor fields: %+v", auditResp.Entries)
	}
	body := rec.Body.String()
	if strings.Contains(body, tokenA) || strings.Contains(body, "secret") {
		t.Fatal("audit response leaked a token")
	}
	if strings.Contains(body, "token_hash") {
		t.Fatal("audit response leaked a credential hash")
	}
}

func TestDisableSharedTokenAndCredentialState(t *testing.T) {
	store, err := OpenStore("")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(store, "secret")
	adminToken := createCredentialToken(t, srv, "secret", "admin1", RoleAdmin, "", "")

	srv.DisableSharedToken = true
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/tenants", "secret", nil), http.StatusUnauthorized, "disabled shared token")
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/tenants", adminToken, nil), http.StatusOK, "admin credential")

	// Credential hashes persist and are never returned by list.
	var listed []CredentialView
	rec := testDo(t, srv, http.MethodGet, "/v1/credentials", adminToken, nil)
	mustStatus(t, rec, http.StatusOK, "list credentials")
	if strings.Contains(rec.Body.String(), "token_hash") || strings.Contains(rec.Body.String(), adminToken) {
		t.Fatalf("credential list leaked secret material: %s", rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != "admin1" || listed[0].Role != RoleAdmin {
		t.Fatalf("unexpected credential list: %+v", listed)
	}
	var storedHash string
	_ = store.View(func(st *model.State) error {
		storedHash = st.Credentials["admin1"].TokenHash
		return nil
	})
	if storedHash == "" || storedHash == adminToken {
		t.Fatalf("credential token must be stored as a hash, got %q", storedHash)
	}
}

func TestAgentCredentialScope(t *testing.T) {
	store, err := OpenStore("")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(store, "secret")
	for _, n := range []string{"n1", "n2"} {
		ip := "10.255.0.1"
		if n == "n2" {
			ip = "10.255.0.2"
		}
		mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/nodes", "secret", map[string]any{
			"name": n, "underlay_ip": ip, "prefix_len": 24,
		}), http.StatusCreated, "create node "+n)
	}
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/tenants", "secret", map[string]string{"id": "t1"}),
		http.StatusCreated, "create tenant")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/vpcs", "secret", map[string]string{
		"id": "v1", "tenant_id": "t1", "cidr": "10.0.0.0/16",
	}), http.StatusCreated, "create vpc")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/subnets", "secret", map[string]string{
		"id": "s1", "vpc_id": "v1", "cidr": "10.0.1.0/24",
	}), http.StatusCreated, "create subnet")
	agentN1 := createCredentialToken(t, srv, "secret", "agent-n1", RoleAgent, "", "n1")

	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/nodes/n1/desired", agentN1, nil), http.StatusOK, "own desired")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/nodes/n1/status", agentN1, map[string]any{
		"applied_revision": 1, "message": "in sync",
	}), http.StatusNoContent, "own status")
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/nodes/n2/desired", agentN1, nil), http.StatusForbidden, "other node desired")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/nodes/n2/status", agentN1, map[string]any{
		"applied_revision": 1, "message": "in sync",
	}), http.StatusForbidden, "other node status")
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/router/desired", agentN1, nil), http.StatusOK, "router desired")
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/nodes", agentN1, nil), http.StatusOK, "node list for CNI")
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/subnets/s1", agentN1, nil), http.StatusOK, "subnet read for CNI")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/ports", agentN1, map[string]any{
		"id": "cni-own", "subnet_id": "s1", "binding": map[string]string{"type": "netns", "node": "n1"},
	}), http.StatusCreated, "CNI port create on own node")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/ports", agentN1, map[string]any{
		"id": "cni-other", "subnet_id": "s1", "binding": map[string]string{"type": "netns", "node": "n2"},
	}), http.StatusForbidden, "CNI port create on other node")
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/ports/cni-own", agentN1, nil), http.StatusOK, "CNI port get")
	mustStatus(t, testDo(t, srv, http.MethodDelete, "/v1/ports/cni-own", agentN1, nil), http.StatusNoContent, "CNI port delete")
	mustStatus(t, testDo(t, srv, http.MethodPost, "/v1/tenants", agentN1, map[string]string{"id": "evil"}),
		http.StatusForbidden, "agent tenant create")
	mustStatus(t, testDo(t, srv, http.MethodGet, "/v1/vpcs", agentN1, nil), http.StatusForbidden, "agent vpc list")
}
