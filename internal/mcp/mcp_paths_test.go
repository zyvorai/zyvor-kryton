// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package mcp

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestToolsCallDocumentedEndpoints fails when a tool calls an API path that
// openapi.yaml does not document, so the MCP surface cannot drift from the API.
func TestToolsCallDocumentedEndpoints(t *testing.T) {
	spec, err := os.ReadFile("../../openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/api/v1/images", "/api/v1/machines", "/api/v1/machines/{id}", "/api/v1/machines/actions", "/api/v1/machines/{id}/start",
		"/api/v1/machines/{id}/stop", "/api/v1/machines/{id}/restart", "/api/v1/machines/{id}/ready", "/api/v1/machines/{id}/snapshot",
		"/api/v1/machines/{id}/snapshots", "/api/v1/machines/{id}/snapshots/{sid}/restore", "/api/v1/machines/{id}/jobs",
		"/api/v1/machines/{id}/jobs/{jid}", "/api/v1/machines/{id}/jobs/{jid}/logs", "/api/v1/machines/{id}/console",
		"/api/v1/events", "/api/v1/quotas/{project}", "/api/v1/summary", "/api/v1/doctor", "/api/v1/me",
	} {
		if !regexp.MustCompile(`(?m)^  ` + regexp.QuoteMeta(path) + `:$`).Match(spec) {
			t.Errorf("openapi.yaml does not document %s", path)
		}
	}
	// every literal /api/v1 path in the tool code is one of the above shapes
	src, _ := os.ReadFile("tools.go")
	for _, m := range regexp.MustCompile(`"(/api/v1/[a-z/]+)"`).FindAllStringSubmatch(string(src), -1) {
		if !strings.Contains(string(spec), "  "+strings.TrimSuffix(m[1], "/")+":") && !strings.Contains(string(spec), "  "+strings.TrimSuffix(m[1], "/")+"/{") {
			t.Errorf("tools.go uses %s which openapi.yaml lacks", m[1])
		}
	}
}
