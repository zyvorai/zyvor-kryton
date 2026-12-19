// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package oidc

import (
	"errors"
	"fmt"
	"strings"

	"github.com/zyvorai/kryton/internal/auth"
)

// Rule grants Role on Projects to members of Group. Projects may contain
// "*" for every project.
type Rule struct {
	Group    string    `json:"group"`
	Role     auth.Role `json:"role"`
	Projects []string  `json:"projects"`
}

// ErrNoAccess means the user authenticated but no rule (and no default)
// gives them anything in Kryton.
var ErrNoAccess = errors.New("no Kryton access is mapped to this user")

func validRole(r auth.Role) bool { return r == auth.Viewer || r == auth.Operator || r == auth.Admin }

func roleRank(r auth.Role) int {
	switch r {
	case auth.Admin:
		return 3
	case auth.Operator:
		return 2
	case auth.Viewer:
		return 1
	}
	return 0
}

func validateRules(rules []Rule) error {
	for i, r := range rules {
		if strings.TrimSpace(r.Group) == "" {
			return fmt.Errorf("role map entry %d has no group", i)
		}
		if !validRole(r.Role) {
			return fmt.Errorf("role map entry %d (%q) has invalid role %q (use viewer, operator or admin)", i, r.Group, r.Role)
		}
		if len(r.Projects) == 0 {
			return fmt.Errorf("role map entry %d (%q) lists no projects", i, r.Group)
		}
		for _, p := range r.Projects {
			if strings.TrimSpace(p) == "" {
				return fmt.Errorf("role map entry %d (%q) has an empty project", i, r.Group)
			}
		}
	}
	return nil
}

// mapPrincipal turns verified ID token claims into a Kryton Principal. Group
// names match exactly (case-sensitive, as IdPs treat them). The highest role
// wins per project; a "*" rule becomes the principal's Role/Projects and the
// rest become per-project Grants. When no rule matches, the default role on
// the default projects applies; with no default projects the user is denied.
func (c Config) mapPrincipal(cl claims) (auth.Principal, error) {
	groups := map[string]bool{}
	for _, g := range cl.groups(c.GroupsClaim) {
		groups[g] = true
	}
	wild := auth.Role("")
	grants := map[string]auth.Role{}
	grant := func(role auth.Role, projects []string) {
		for _, p := range projects {
			if p == "*" {
				if roleRank(role) > roleRank(wild) {
					wild = role
				}
			} else if roleRank(role) > roleRank(grants[p]) {
				grants[p] = role
			}
		}
	}
	matched := false
	for _, r := range c.Rules {
		if groups[r.Group] {
			matched = true
			grant(r.Role, r.Projects)
		}
	}
	if !matched {
		grant(c.defaultRole(), c.DefaultProjects)
	}
	if wild == "" && len(grants) == 0 {
		return auth.Principal{}, ErrNoAccess
	}
	p := auth.Principal{Name: "sso:" + displayName(cl)}
	if wild != "" {
		p.Role, p.Projects = wild, []string{"*"}
	}
	if len(grants) > 0 {
		p.Grants = grants
	}
	return p, nil
}

// defaultRole is least privilege unless the operator says otherwise.
func (c Config) defaultRole() auth.Role {
	if validRole(c.DefaultRole) {
		return c.DefaultRole
	}
	return auth.Viewer
}

func displayName(cl claims) string {
	for _, k := range []string{"preferred_username", "email", "sub"} {
		if s := strings.TrimSpace(cl.str(k)); s != "" {
			if len(s) > 128 {
				s = s[:128]
			}
			return s
		}
	}
	return "unknown"
}
