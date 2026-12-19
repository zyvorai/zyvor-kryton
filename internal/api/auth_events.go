// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package api

import (
	"net/http"
	"time"

	"github.com/zyvorai/kryton/internal/audit"
	"github.com/zyvorai/kryton/internal/auth"
	"github.com/zyvorai/kryton/internal/oidc"
)

// Audit actions for sign-in events (GET /api/v1/audit, global admins only).
const (
	auditLogin       = "auth.login"        // browser SSO session created
	auditLoginFailed = "auth.login.failed" // SSO flow ended without a session; detail is the reason code
	auditLogout      = "auth.logout"
	auditKeyRejected = "auth.key.rejected" // a bearer key matched nothing
	auditKeyLockout  = "auth.key.lockout"  // an address hit the failed-key limit
)

// wireAuthEvents sends sign-in events from the authenticator and the SSO
// handler to the audit log and installs the JSON 429 for locked-out clients.
// Neither side ever passes a key or token, only who, what and from where.
func (s *Server) wireAuthEvents() {
	if s.auth != nil {
		s.auth.SetObserver(func(e auth.Event) {
			switch e.Kind {
			case auth.EventKeyLockout:
				s.recordAuth(audit.Entry{Actor: "anonymous", Action: auditKeyLockout, Result: audit.ResultDenied, Status: http.StatusTooManyRequests, Remote: e.Remote, Detail: e.Detail})
			default:
				if isMutating(e.Method) {
					return // auditMiddleware already records a rejected write, with its path
				}
				s.recordAuth(audit.Entry{Actor: "anonymous", Action: auditKeyRejected, Result: audit.ResultDenied, Status: http.StatusUnauthorized, Remote: e.Remote, Detail: e.Detail})
			}
		})
		s.auth.SetThrottleWriter(func(w http.ResponseWriter, r *http.Request, retry time.Duration) {
			if s.metrics != nil {
				s.metrics.RateLimited()
			}
			s.writeAPIError(w, r, http.StatusTooManyRequests, "TOO_MANY_FAILED_ATTEMPTS", "too many failed sign-in attempts from this address",
				"Wait "+retry.Round(time.Second).String()+" and try again with the correct API key.")
		})
	}
	if s.sso != nil {
		s.sso.SetObserver(func(e oidc.Event) {
			switch e.Kind {
			case oidc.EventLogin:
				s.recordAuth(audit.Entry{Actor: e.User, Role: string(e.Role), Action: auditLogin, Result: audit.ResultSuccess, Status: http.StatusFound, Remote: e.Remote, Detail: "single sign-on"})
			case oidc.EventLogout:
				s.recordAuth(audit.Entry{Actor: e.User, Role: string(e.Role), Action: auditLogout, Result: audit.ResultSuccess, Status: http.StatusNoContent, Remote: e.Remote})
			default:
				s.recordAuth(audit.Entry{Actor: "anonymous", Action: auditLoginFailed, Result: audit.ResultDenied, Status: http.StatusFound, Remote: e.Remote, Detail: "single sign-on: " + e.Detail})
			}
		})
	}
}

func (s *Server) recordAuth(e audit.Entry) {
	if s.audit == nil {
		return
	}
	if _, err := s.audit.Record(e); err != nil {
		s.log.Error("audit sink write failed", "error", err)
	}
}
