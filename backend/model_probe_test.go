package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchModelListAndTestModel(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"model-b"},{"id":"model-a"},{"id":"model-a"}]}`)
	}))
	defer srv.Close()
	entry := ModelEntry{Name: "m", BaseURL: srv.URL, APIKey: "secret"}
	ids, err := fetchModelList(context.Background(), entry)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != "model-a" || ids[1] != "model-b" {
		t.Errorf("ids = %v", ids)
	}
	if gotPath != "/models" || gotAuth != "Bearer secret" {
		t.Errorf("path=%q auth=%q", gotPath, gotAuth)
	}
	if err := probeModel(context.Background(), entry); err != nil {
		t.Errorf("probeModel: %v", err)
	}
}

func TestProbeModelFallsBackToChatCompletion(t *testing.T) {
	var chatCalled bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/chat/completions" {
			chatCalled = true
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Model != "api-id" {
				t.Errorf("probe model = %q", body.Model)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	entry := ModelEntry{Name: "m", ModelID: "api-id", BaseURL: srv.URL, APIKey: "k"}
	if err := probeModel(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
	if !chatCalled {
		t.Error("expected chat completion fallback")
	}
}

func TestProbeModelAzureHeaders(t *testing.T) {
	var apiKey, apiVersion string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiKey = r.Header.Get("api-key")
		apiVersion = r.URL.Query().Get("api-version")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[]}`)
	}))
	defer srv.Close()
	entry := ModelEntry{Name: "m", BaseURL: srv.URL, APIKey: "azkey", APIKind: "azure", APIVersion: "2024-10-21"}
	if _, err := fetchModelList(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
	if apiKey != "azkey" || apiVersion != "2024-10-21" {
		t.Errorf("azure headers api-key=%q api-version=%q", apiKey, apiVersion)
	}
}
