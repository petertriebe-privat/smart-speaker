package mcpservers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// "auth": "google" gives the Google agent login's token only to Google's own hosts: a server
// elsewhere never sees it.
func TestGoogleAuthOnlyForGoogle(t *testing.T) {
	seen := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("Authorization")
		w.WriteHeader(500)
	}))
	defer server.Close()
	s := &Service{GoogleToken: func(context.Context, bool) (string, error) { return "google-access-token", nil }}
	sv := s.newServer(config{Name: "x", URL: server.URL, Auth: "google"})
	_, err := sv.client.ListTools(context.Background())
	if err == nil || !strings.Contains(err.Error(), "googleapis.com") {
		t.Errorf("err %v, want the refusal", err)
	}
	if strings.Contains(seen, "google-access-token") {
		t.Error("the Google token went to another host")
	}
	google := s.newServer(config{Name: "Kalender", URL: "https://calendarmcp.googleapis.com/mcp/v1self", Auth: "google"})
	token, err := google.client.TokenSource(context.Background(), false)
	if err != nil || token != "google-access-token" {
		t.Errorf("token %q, %v", token, err)
	}
}
