// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package api

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestOpenAPIOperationsHaveUniqueIDs keeps openapi.yaml usable for tool and
// client generation (MCP servers, SDKs): every operation has an operationId
// and no two share one.
func TestOpenAPIOperationsHaveUniqueIDs(t *testing.T) {
	b, err := os.ReadFile("../../openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	method := regexp.MustCompile(`^    (get|post|put|delete|patch):$`)
	opID := regexp.MustCompile(`^      operationId: ([A-Za-z][A-Za-z0-9]*)$`)
	seen := map[string]bool{}
	inPaths, ops := false, 0
	for i, l := range lines {
		switch {
		case l == "paths:":
			inPaths = true
		case l != "" && l[0] != ' ' && l[0] != '#':
			inPaths = false
		}
		if !inPaths || !method.MatchString(l) {
			continue
		}
		ops++
		if i+1 >= len(lines) || !opID.MatchString(lines[i+1]) {
			t.Errorf("line %d: %q has no operationId directly below it", i+1, strings.TrimSpace(l))
			continue
		}
		id := opID.FindStringSubmatch(lines[i+1])[1]
		if seen[id] {
			t.Errorf("duplicate operationId %s", id)
		}
		seen[id] = true
	}
	if ops < 70 {
		t.Errorf("only %d operations found; parser broke?", ops)
	}
	for _, want := range []string{"listMachines", "createMachine", "getMachine", "deleteMachine", "bulkMachineAction", "listEvents", "getQuota", "runDoctor"} {
		if !seen[want] {
			t.Errorf("missing operationId %s", want)
		}
	}
}
