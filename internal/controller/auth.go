package controller

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/akam1o/arca-fabric/internal/model"
)

const (
	RoleAdmin  = "admin"
	RoleTenant = "tenant"
	RoleAgent  = "agent"
)

// ErrForbidden is returned when an authenticated principal lacks permission
// for the requested operation or resource.
var ErrForbidden = errors.New("forbidden")

// Principal identifies the caller of a controller API operation.
type Principal struct {
	ID           string
	Role         string
	TenantID     string
	Node         string
	CredentialID string
	Bootstrap    bool
	RequestID    string
}

func (p Principal) IsAdmin() bool { return p.Role == RoleAdmin }

func (p Principal) IsAgent() bool { return p.Role == RoleAgent }

func (p Principal) IsTenant() bool { return p.Role == RoleTenant }

func (p Principal) requireAdmin() error {
	if !p.IsAdmin() {
		return fmt.Errorf("%w: admin role required", ErrForbidden)
	}
	return nil
}

func (p Principal) requireTenantAccess(tenantID string) error {
	if p.IsAdmin() {
		return nil
	}
	if p.IsTenant() && p.TenantID != "" && p.TenantID == tenantID {
		return nil
	}
	return fmt.Errorf("%w: access to tenant %q is denied", ErrForbidden, tenantID)
}

func (p Principal) canTenantAccess(tenantID string) bool {
	return p.requireTenantAccess(tenantID) == nil
}

func (p Principal) requireAgentAccess(node string) error {
	if p.IsAdmin() {
		return nil
	}
	if p.IsAgent() && (p.Node == "" || p.Node == node) {
		return nil
	}
	return fmt.Errorf("%w: node %q access is denied", ErrForbidden, node)
}

func (p Principal) requireAgentOrAdmin() error {
	if p.IsAdmin() || p.IsAgent() {
		return nil
	}
	return fmt.Errorf("%w: agent or admin role required", ErrForbidden)
}

type principalKey struct{}

func withPrincipal(r *http.Request, p Principal) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), principalKey{}, p))
}

func principalFrom(r *http.Request) Principal {
	p, _ := r.Context().Value(principalKey{}).(Principal)
	return p
}

func generateToken() (string, string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	token := "fabric_" + base64.RawURLEncoding.EncodeToString(buf)
	return token, hashToken(token), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func tokenPrefix(token string) string {
	if len(token) > 16 {
		return token[:16] + "..."
	}
	return token
}

func newRequestID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func credentialMatches(cred *model.Credential, token string) bool {
	if cred == nil || cred.TokenHash == "" || token == "" {
		return false
	}
	h := hashToken(token)
	return subtle.ConstantTimeCompare([]byte(h), []byte(cred.TokenHash)) == 1
}

// authenticate resolves the bearer token to a Principal. It returns
// (principal, true) on success and (zero, false) when authentication is
// required and failed.
func (s *Server) authenticate(r *http.Request) (Principal, bool) {
	token := requestToken(r)
	reqID := r.Header.Get("X-Request-ID")
	if reqID == "" {
		reqID = newRequestID()
	}
	p := Principal{RequestID: reqID}

	var matched *model.Credential
	_ = s.Store.View(func(st *model.State) error {
		for _, cred := range st.Credentials {
			if credentialMatches(cred, token) {
				matched = cred
				return nil
			}
		}
		return nil
	})
	if matched != nil {
		p.ID = matched.ID
		p.Role = matched.Role
		p.TenantID = matched.TenantID
		p.Node = matched.Node
		p.CredentialID = matched.ID
		return p, true
	}
	if s.Token != "" && !s.DisableSharedToken && subtle.ConstantTimeCompare([]byte(token), []byte(s.Token)) == 1 {
		p.ID = "shared-token"
		p.Role = RoleAdmin
		p.CredentialID = "shared-token"
		p.Bootstrap = true
		return p, true
	}
	// Legacy open mode: no shared token configured, shared-token auth not
	// disabled, and no credentials exist yet. This keeps pre-v1.1 dev/test
	// setups working; configuring either a token or a credential enables auth.
	if s.Token == "" && !s.DisableSharedToken {
		hasCredentials := false
		_ = s.Store.View(func(st *model.State) error {
			hasCredentials = len(st.Credentials) > 0
			return nil
		})
		if !hasCredentials {
			p.ID = "anonymous"
			p.Role = RoleAdmin
			p.CredentialID = "anonymous"
			return p, true
		}
	}
	return Principal{}, false
}

func requestToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return r.Header.Get("X-Fabric-Token")
}

// CredentialView is the API representation of a credential without its hash.
type CredentialView struct {
	ID          string    `json:"id"`
	Name        string    `json:"name,omitempty"`
	Role        string    `json:"role"`
	TenantID    string    `json:"tenant_id,omitempty"`
	Node        string    `json:"node,omitempty"`
	TokenPrefix string    `json:"token_prefix,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

func credentialView(c *model.Credential) CredentialView {
	return CredentialView{
		ID: c.ID, Name: c.Name, Role: c.Role, TenantID: c.TenantID,
		Node: c.Node, TokenPrefix: c.TokenPrefix, CreatedAt: c.CreatedAt,
	}
}

type CredentialSecret struct {
	CredentialView
	Token string `json:"token"`
}

func CreateCredential(st *model.State, id, name, role, tenantID, node string) (*CredentialSecret, error) {
	if err := validateName("credential", id); err != nil {
		return nil, err
	}
	if _, ok := st.Credentials[id]; ok {
		return nil, fmt.Errorf("%w: credential %q already exists", ErrConflict, id)
	}
	switch role {
	case RoleAdmin:
		tenantID = ""
		node = ""
	case RoleTenant:
		if tenantID == "" {
			return nil, fmt.Errorf("%w: tenant role requires tenant_id", ErrInvalid)
		}
		if _, ok := st.Tenants[tenantID]; !ok {
			return nil, fmt.Errorf("%w: tenant %q", ErrNotFound, tenantID)
		}
		node = ""
	case RoleAgent:
		tenantID = ""
		if node != "" {
			if _, ok := st.Nodes[node]; !ok {
				return nil, fmt.Errorf("%w: node %q", ErrNotFound, node)
			}
		}
	default:
		return nil, fmt.Errorf("%w: role must be admin, tenant, or agent", ErrInvalid)
	}
	token, hash, err := generateToken()
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = id
	}
	cred := &model.Credential{
		ID:          id,
		Name:        name,
		Role:        role,
		TenantID:    tenantID,
		Node:        node,
		TokenHash:   hash,
		TokenPrefix: tokenPrefix(token),
		CreatedAt:   time.Now().UTC(),
	}
	st.Credentials[id] = cred
	return &CredentialSecret{CredentialView: credentialView(cred), Token: token}, nil
}

func RotateCredential(st *model.State, id string) (*CredentialSecret, error) {
	cred, ok := st.Credentials[id]
	if !ok {
		return nil, fmt.Errorf("%w: credential %q", ErrNotFound, id)
	}
	token, hash, err := generateToken()
	if err != nil {
		return nil, err
	}
	cred.TokenHash = hash
	cred.TokenPrefix = tokenPrefix(token)
	return &CredentialSecret{CredentialView: credentialView(cred), Token: token}, nil
}

func DeleteCredential(st *model.State, id string) error {
	if _, ok := st.Credentials[id]; !ok {
		return fmt.Errorf("%w: credential %q", ErrNotFound, id)
	}
	delete(st.Credentials, id)
	return nil
}
