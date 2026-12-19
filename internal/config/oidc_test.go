// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kryton/internal/auth"
)

func setOIDCEnv(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"KRYTON_AUTH_MODE": "apikey", "KRYTON_API_KEYS_FILE": "/etc/kryton/keys.json", "KRYTON_PROJECTS": "default,lab",
		"KRYTON_OIDC_ISSUER": "https://idp.example.test/realms/zyvor", "KRYTON_OIDC_CLIENT_ID": "kryton",
		"KRYTON_OIDC_REDIRECT_URL": "https://kryton.example.test/api/v1/auth/sso/callback",
		"KRYTON_OIDC_ROLE_MAP":     `[{"group":"kryton-admins","role":"admin","projects":["*"]},{"group":"lab","role":"operator","projects":["lab"]}]`,
	} {
		t.Setenv(k, v)
	}
}

func TestLoadOIDC(t *testing.T) {
	setOIDCEnv(t)
	secretFile := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secretFile, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KRYTON_OIDC_CLIENT_SECRET_FILE", secretFile)
	t.Setenv("KRYTON_OIDC_SESSION_KEY", strings.Repeat("k", 40))
	t.Setenv("KRYTON_OIDC_SESSION_TTL", "2h")
	t.Setenv("KRYTON_OIDC_DEFAULT_PROJECTS", "lab")
	t.Setenv("KRYTON_OIDC_PROVIDER_NAME", "Veyron")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	o := cfg.OIDC
	if !o.Enabled() || o.ClientSecret != "from-file" || o.SessionTTL != 2*time.Hour || o.ProviderName != "Veyron" || cfg.OIDCKeyGenerated {
		t.Errorf("%+v", o)
	}
	if len(o.Rules) != 2 || o.Rules[0].Role != auth.Admin || o.GroupsClaim != "groups" || o.DefaultRole != auth.Viewer {
		t.Errorf("rules/defaults: %+v", o)
	}
	if strings.Join(o.Scopes, " ") != "openid profile email" {
		t.Errorf("scopes %v", o.Scopes)
	}
}

func TestLoadOIDCGeneratesSessionKey(t *testing.T) {
	setOIDCEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.OIDCKeyGenerated || len(cfg.OIDC.SessionKey) < 32 {
		t.Errorf("generated=%v len=%d", cfg.OIDCKeyGenerated, len(cfg.OIDC.SessionKey))
	}
}

func TestOIDCOffByDefault(t *testing.T) {
	cfg, err := Load()
	if err != nil || cfg.OIDC.Enabled() {
		t.Fatalf("%v %+v", err, cfg.OIDC)
	}
}

func TestOIDCRejectsBadConfig(t *testing.T) {
	cases := map[string]struct {
		set  map[string]string
		want string
	}{
		"auth disabled":             {map[string]string{"KRYTON_AUTH_MODE": "disabled", "KRYTON_PROVIDER": "demo"}, "requires KRYTON_AUTH_MODE=apikey"},
		"auth disabled on kubevirt": {map[string]string{"KRYTON_AUTH_MODE": "disabled", "KRYTON_PROVIDER": "kubevirt", "KRYTON_KUBERNETES_ENDPOINT": "https://k.test"}, "authentication cannot be disabled"},
		"proxy mode":                {map[string]string{"KRYTON_AUTH_MODE": "proxy", "KRYTON_TRUST_PROXY": "true", "KRYTON_PROXY_SECRET_FILE": "/x"}, "requires KRYTON_AUTH_MODE=apikey"},
		"bad role map json":         {map[string]string{"KRYTON_OIDC_ROLE_MAP": "nope"}, "KRYTON_OIDC_ROLE_MAP is not valid JSON"},
		"unknown field":             {map[string]string{"KRYTON_OIDC_ROLE_MAP": `[{"group":"g","role":"admin","projects":["*"],"x":1}]`}, "not valid JSON"},
		"bad role":                  {map[string]string{"KRYTON_OIDC_ROLE_MAP": `[{"group":"g","role":"root","projects":["*"]}]`}, "invalid role"},
		"unknown project":           {map[string]string{"KRYTON_OIDC_ROLE_MAP": `[{"group":"g","role":"viewer","projects":["nope"]}]`}, `project "nope"`},
		"unknown default proj":      {map[string]string{"KRYTON_OIDC_DEFAULT_PROJECTS": "nope"}, `project "nope"`},
		"missing client id":         {map[string]string{"KRYTON_OIDC_CLIENT_ID": ""}, "KRYTON_OIDC_CLIENT_ID is required"},
		"http issuer":               {map[string]string{"KRYTON_OIDC_ISSUER": "http://idp.example.test"}, "must use https"},
		"unreadable secret":         {map[string]string{"KRYTON_OIDC_CLIENT_SECRET_FILE": "/does/not/exist"}, "KRYTON_OIDC_CLIENT_SECRET_FILE"},
		"nobody allowed":            {map[string]string{"KRYTON_OIDC_ROLE_MAP": ""}, "let nobody in"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			setOIDCEnv(t)
			for k, v := range tc.set {
				t.Setenv(k, v)
			}
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestLoadSignInProtectionAndLoginExtras(t *testing.T) {
	setOIDCEnv(t)
	t.Setenv("KRYTON_OIDC_SESSION_KEY", strings.Repeat("k", 40))
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AuthMaxFailures != 10 || cfg.AuthFailureWindow != 5*time.Minute || cfg.AuthLockout != 5*time.Minute || cfg.AuthClientIPHeader != "" || cfg.OIDC.SSOOnly || cfg.OIDC.IdPLogout {
		t.Fatalf("defaults changed: %+v", cfg)
	}
	t.Setenv("KRYTON_AUTH_MAX_FAILURES", "3")
	t.Setenv("KRYTON_AUTH_FAILURE_WINDOW", "1m")
	t.Setenv("KRYTON_AUTH_LOCKOUT", "30s")
	t.Setenv("KRYTON_AUTH_CLIENT_IP_HEADER", " X-Forwarded-For ")
	t.Setenv("KRYTON_LOGIN_NOTICE", " Authorised use only. ")
	t.Setenv("KRYTON_OIDC_SSO_ONLY", "true")
	t.Setenv("KRYTON_OIDC_IDP_LOGOUT", "true")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AuthMaxFailures != 3 || cfg.AuthFailureWindow != time.Minute || cfg.AuthLockout != 30*time.Second || cfg.AuthClientIPHeader != "X-Forwarded-For" ||
		cfg.LoginNotice != "Authorised use only." || !cfg.OIDC.SSOOnly || !cfg.OIDC.IdPLogout {
		t.Fatalf("not loaded: %+v", cfg)
	}
	t.Setenv("KRYTON_LOGIN_NOTICE", strings.Repeat("x", 1001))
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "KRYTON_LOGIN_NOTICE") {
		t.Fatalf("overlong notice accepted: %v", err)
	}
}
