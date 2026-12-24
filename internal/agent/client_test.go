package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/akam1o/arca-fabric/internal/model"
)

func TestClientFailsOverControllers(t *testing.T) {
	badHits := 0
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badHits++
		http.Error(w, "primary down", http.StatusServiceUnavailable)
	}))
	defer bad.Close()

	goodHits := 0
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodHits++
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/v1/nodes/n1/desired" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(model.NodeDesired{Revision: 7, Node: "n1"})
	}))
	defer good.Close()

	c := NewClient(bad.URL+", "+good.URL+"/", "tok")
	d, err := c.Desired(context.Background(), "n1")
	if err != nil {
		t.Fatal(err)
	}
	if d.Revision != 7 || d.Node != "n1" {
		t.Fatalf("unexpected desired: %+v", d)
	}
	if c.BaseURL != good.URL {
		t.Fatalf("active controller = %q, want %q", c.BaseURL, good.URL)
	}
	if badHits != 1 || goodHits != 1 {
		t.Fatalf("hits bad=%d good=%d, want 1/1", badHits, goodHits)
	}
	if _, err := c.Desired(context.Background(), "n1"); err != nil {
		t.Fatal(err)
	}
	if badHits != 1 || goodHits != 2 {
		t.Fatalf("sticky controller hits bad=%d good=%d, want 1/2", badHits, goodHits)
	}
}
