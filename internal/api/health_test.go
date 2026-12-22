package api_test

import (
	"net/http"
	"testing"
)

func TestHealthEndpoint(t *testing.T) {
	env := newTestEnv(t)
	client := &http.Client{}

	status, raw, header := env.do(client, http.MethodGet, "/health", nil, nil)
	requireStatus(t, status, http.StatusOK, raw)
	if ct := header.Get("Content-Type"); ct == "" {
		t.Fatalf("expected JSON content type, got empty")
	}
	body := decodeObj(t, raw)
	if fieldStr(body, "status") != "ok" {
		t.Fatalf("status = %q, want ok", fieldStr(body, "status"))
	}
	if fieldStr(body, "version") != "test-version" {
		t.Fatalf("version = %q, want test-version", fieldStr(body, "version"))
	}
	if _, ok := body["commit"]; !ok {
		t.Fatalf("missing commit in %v", body)
	}
}

func TestHealthDebugEndpointIsUnauthenticatedAndCountsResources(t *testing.T) {
	env := newTestEnv(t)
	client := &http.Client{}

	status, raw, header := env.do(client, http.MethodGet, "/health/debug", nil, nil)
	requireStatus(t, status, http.StatusOK, raw)
	if ct := header.Get("Content-Type"); ct == "" {
		t.Fatalf("expected JSON content type, got empty")
	}
	body := decodeObj(t, raw)

	if fieldStr(body, "status") != "ok" {
		t.Fatalf("status = %q, want ok", fieldStr(body, "status"))
	}
	if fieldStr(body, "go_version") == "" {
		t.Fatalf("missing go_version in %v", body)
	}
	if fieldInt(body, "users") != 0 {
		t.Fatalf("users = %d, want 0", fieldInt(body, "users"))
	}
	if fieldInt(body, "organizations") != 0 {
		t.Fatalf("organizations = %d, want 0", fieldInt(body, "organizations"))
	}
	if fieldInt(body, "workers") != 1 {
		t.Fatalf("workers = %d, want 1", fieldInt(body, "workers"))
	}
	scheduler := fieldObj(t, body, "scheduler")
	if running, ok := scheduler["running"].(bool); !ok || !running {
		t.Fatalf("scheduler.running = %v, want true", scheduler["running"])
	}
	if _, ok := body["data_dir"]; !ok {
		t.Fatalf("missing data_dir in %v", body)
	}
	if _, ok := body["stats"]; !ok {
		t.Fatalf("missing stats in %v", body)
	}

	// Create a user through the setup endpoint and ensure the count changes.
	status, raw, _ = env.do(client, http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"name":              "Admin",
		"email":             "admin@example.com",
		"password":          "password123",
		"organization_name": "Default",
	}, xhr("Accept", "application/json"))
	requireStatus(t, status, http.StatusCreated, raw)

	status, raw, _ = env.do(client, http.MethodGet, "/health/debug", nil, nil)
	requireStatus(t, status, http.StatusOK, raw)
	body = decodeObj(t, raw)
	if fieldInt(body, "users") < 1 {
		t.Fatalf("users = %d, want at least 1", fieldInt(body, "users"))
	}
	if fieldInt(body, "organizations") < 1 {
		t.Fatalf("organizations = %d, want at least 1", fieldInt(body, "organizations"))
	}
}
