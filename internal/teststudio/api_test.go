package teststudio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRunAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-Test") != "yes" {
			t.Fatalf("request = %s / header %q", r.Method, r.Header.Get("X-Test"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"data":{"price":420.5}}`))
	}))
	defer server.Close()

	result := RunAPI(context.Background(), APIRequest{Method: "POST", URL: server.URL, Headers: map[string]string{"X-Test": "yes"}, Body: `{}`, ExpectedStatus: http.StatusCreated, Timeout: time.Second})
	if !result.Passed || result.Status != http.StatusCreated || result.Body == "" {
		t.Fatalf("unexpected API result: %+v", result)
	}
}
