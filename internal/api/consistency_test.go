// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func decodeEnvelope(t *testing.T, w *httptest.ResponseRecorder) APIError {
	t.Helper()
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type=%q body=%s", ct, w.Body.String())
	}
	var env errorEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Error.Code == "" {
		t.Fatalf("not an error envelope: %v %s", err, w.Body.String())
	}
	return env.Error
}

func TestInvalidLimitIsRejected(t *testing.T) {
	h, _ := testServer(t)
	for _, path := range []string{"/api/v1/machines", "/api/v1/events", "/api/v1/audit", "/api/v1/snapshots", "/api/v1/webhooks/deliveries"} {
		for _, v := range []string{"-1", "0", "abc", "99999999999999999999", "501", "1.5"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+"?limit="+v, nil))
			if w.Code == http.StatusOK {
				t.Errorf("%s limit=%s accepted", path, v)
				continue
			}
			if path == "/api/v1/audit" || path == "/api/v1/webhooks/deliveries" {
				continue // may be 501 when the feature is not configured
			}
			if w.Code != http.StatusBadRequest {
				t.Errorf("%s limit=%s status=%d", path, v, w.Code)
				continue
			}
			if e := decodeEnvelope(t, w); e.Code != "INVALID_REQUEST" {
				t.Errorf("%s limit=%s code=%s", path, v, e.Code)
			}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+"?limit=5", nil))
		if w.Code == http.StatusBadRequest {
			t.Errorf("%s valid limit rejected: %s", path, w.Body.String())
		}
	}
}

func TestEmptyListsAreArrays(t *testing.T) {
	var b []byte
	b, _ = json.Marshal(listResponse[string]{})
	if string(b) != `{"items":[]}` {
		t.Fatalf("got %s", b)
	}
	h, _ := testServer(t)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/machines", nil))
	if !strings.Contains(w.Body.String(), `"items":[]`) || strings.Contains(w.Body.String(), "null") {
		t.Fatalf("machines: %s", w.Body.String())
	}
	for _, p := range []string{"/api/v1/events", "/api/v1/jobs", "/api/v1/golden", "/api/v1/snapshots", "/api/v1/schedules", "/api/v1/webhooks", "/api/v1/quotas"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		if w.Code == http.StatusOK && strings.Contains(w.Body.String(), `"items":null`) {
			t.Errorf("%s returned null items: %s", p, w.Body.String())
		}
	}
}

func TestPlainTextErrorsUseEnvelope(t *testing.T) {
	h, viewer, _ := testServerAPIKeyRoles(t)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/machines", nil))
	if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("401: status=%d headers=%v", w.Code, w.Header())
	}
	if e := decodeEnvelope(t, w); e.Code != "UNAUTHORIZED" {
		t.Fatalf("code=%s", e.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/nope", nil)
	req.Header.Set("Authorization", "Bearer "+viewer)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("404: status=%d", w.Code)
	}
	if e := decodeEnvelope(t, w); e.Code != "NOT_FOUND" {
		t.Fatalf("code=%s", e.Code)
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/v1/images", nil)
	req.Header.Set("Authorization", "Bearer "+viewer)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed || !strings.Contains(w.Header().Get("Allow"), "GET") {
		t.Fatalf("405: status=%d allow=%q", w.Code, w.Header().Get("Allow"))
	}
	if e := decodeEnvelope(t, w); e.Code != "METHOD_NOT_ALLOWED" {
		t.Fatalf("code=%s", e.Code)
	}
}
