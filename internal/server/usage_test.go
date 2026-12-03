package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"hstun/internal/usage"
)

func TestUsageEndpoint(t *testing.T) {
	m, _ := usage.New(nil, "")
	m.Session("u0123456789ab", "ws", ":443").Add(10, 20)
	s := &Server{meter: m}

	rec := httptest.NewRecorder()
	s.usageReport(rec, httptest.NewRequest(http.MethodGet, "/usage", nil))
	var v struct {
		Users []usage.UserReport `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Users) != 1 || v.Users[0].ID != "0123456789ab" || v.Users[0].Up != 10 || v.Users[0].Down != 20 || v.Users[0].Total != 30 || v.Users[0].Sessions != 1 {
		t.Fatalf("/usage: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.usageReport(rec, httptest.NewRequest(http.MethodPost, "/usage", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST must be refused, got %d", rec.Code)
	}
}
