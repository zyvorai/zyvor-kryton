// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cred

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *fakeClock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func envMap(m map[string]string) Env { return func(k string) string { return m[k] } }

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCachedRefreshesBeforeExpiry(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	n := 0
	c := &Cached[string]{Clock: clk.Now, Fetch: func(context.Context) (string, time.Time, error) {
		n++
		return fmt.Sprintf("v%d", n), clk.Now().Add(time.Hour), nil
	}}
	for i := 0; i < 3; i++ {
		if v, _ := c.Get(context.Background()); v != "v1" {
			t.Fatalf("got %s", v)
		}
	}
	clk.Advance(54 * time.Minute) // 6 minutes left: still outside the 5 minute skew
	if v, _ := c.Get(context.Background()); v != "v1" {
		t.Fatalf("refreshed too early: %s", v)
	}
	clk.Advance(2 * time.Minute) // 4 minutes left: inside the skew
	if v, _ := c.Get(context.Background()); v != "v2" || n != 2 {
		t.Fatalf("not refreshed before expiry: %s (%d fetches)", v, n)
	}
}

func TestAWSStaticEnvWinsAndNeverLeaks(t *testing.T) {
	src, err := NewAWS(AWSOptions{Env: envMap(map[string]string{"AWS_ACCESS_KEY_ID": "AKID", "AWS_SECRET_ACCESS_KEY": "SECRET", "AWS_SESSION_TOKEN": "TOK", "AWS_WEB_IDENTITY_TOKEN_FILE": "/nope", "AWS_ROLE_ARN": "arn"})})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := src.Retrieve(context.Background())
	if c.AccessKeyID != "AKID" || c.SecretAccessKey != "SECRET" || c.SessionToken != "TOK" {
		t.Fatalf("creds = %+v", c)
	}
	if strings.Contains(src.Description(), "SECRET") || strings.Contains(src.Description(), "AKID") {
		t.Fatal("description leaks credentials")
	}
}

func TestAWSSharedCredentialsFileProfiles(t *testing.T) {
	f := writeFile(t, "credentials", "[default]\naws_access_key_id = DEFAULT\naws_secret_access_key = dsecret\n\n# comment\n[lab]\naws_access_key_id=LAB\naws_secret_access_key=lsecret\naws_session_token=ltok\n")
	for profile, want := range map[string]string{"": "DEFAULT", "lab": "LAB"} {
		src, err := NewAWS(AWSOptions{Env: envMap(map[string]string{"AWS_SHARED_CREDENTIALS_FILE": f, "AWS_PROFILE": profile})})
		if err != nil {
			t.Fatal(err)
		}
		c, _ := src.Retrieve(context.Background())
		if c.AccessKeyID != want {
			t.Errorf("profile %q: %+v", profile, c)
		}
	}
	if _, err := NewAWS(AWSOptions{Env: envMap(map[string]string{"AWS_SHARED_CREDENTIALS_FILE": f, "AWS_PROFILE": "missing"})}); err == nil || strings.Contains(err.Error(), "dsecret") {
		t.Fatalf("missing profile error = %v", err)
	}
}

func TestAWSNoSourceExplains(t *testing.T) {
	_, err := NewAWS(AWSOptions{Env: envMap(map[string]string{"AWS_SHARED_CREDENTIALS_FILE": filepath.Join(t.TempDir(), "none")})})
	if err == nil || !strings.Contains(err.Error(), "AWS_WEB_IDENTITY_TOKEN_FILE") {
		t.Fatalf("err = %v", err)
	}
}

func TestAWSWebIdentityAssumesRoleAndRefreshes(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	var mu sync.Mutex
	var forms []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		forms = append(forms, r.PostForm)
		n := len(forms)
		mu.Unlock()
		_, _ = fmt.Fprintf(w, `<AssumeRoleWithWebIdentityResponse><AssumeRoleWithWebIdentityResult><Credentials><AccessKeyId>ASIA%d</AccessKeyId><SecretAccessKey>sk%d</SecretAccessKey><SessionToken>st%d</SessionToken><Expiration>%s</Expiration></Credentials></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`,
			n, n, n, clk.Now().Add(time.Hour).Format(time.RFC3339))
	}))
	defer srv.Close()
	tokFile := writeFile(t, "token", "jwt-one\n")
	src, err := NewAWS(AWSOptions{Clock: clk.Now, STSEndpoint: srv.URL, Env: envMap(map[string]string{"AWS_WEB_IDENTITY_TOKEN_FILE": tokFile, "AWS_ROLE_ARN": "arn:aws:iam::1:role/kryton"})})
	if err != nil {
		t.Fatal(err)
	}
	c, err := src.Retrieve(context.Background())
	if err != nil || c.AccessKeyID != "ASIA1" || c.SessionToken != "st1" {
		t.Fatalf("creds = %+v, %v", c, err)
	}
	if forms[0].Get("Action") != "AssumeRoleWithWebIdentity" || forms[0].Get("RoleArn") != "arn:aws:iam::1:role/kryton" || forms[0].Get("WebIdentityToken") != "jwt-one" || forms[0].Get("RoleSessionName") == "" {
		t.Fatalf("STS request = %v", forms[0])
	}
	_, _ = src.Retrieve(context.Background())
	if len(forms) != 1 {
		t.Fatalf("not cached: %d calls", len(forms))
	}
	if err := os.WriteFile(tokFile, []byte("jwt-two"), 0o600); err != nil {
		t.Fatal(err)
	}
	clk.Advance(56 * time.Minute) // within the refresh skew of the 1h credential
	c, _ = src.Retrieve(context.Background())
	if c.AccessKeyID != "ASIA2" || forms[1].Get("WebIdentityToken") != "jwt-two" {
		t.Fatalf("not refreshed with the rotated token: %+v %v", c, forms)
	}
}

func TestAWSWebIdentityFailureDoesNotEchoToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = fmt.Fprint(w, "InvalidIdentityToken")
	}))
	defer srv.Close()
	tokFile := writeFile(t, "token", "super-secret-jwt")
	src, _ := NewAWS(AWSOptions{STSEndpoint: srv.URL, Env: envMap(map[string]string{"AWS_WEB_IDENTITY_TOKEN_FILE": tokFile, "AWS_ROLE_ARN": "arn"})})
	_, err := src.Retrieve(context.Background())
	if err == nil || strings.Contains(err.Error(), "super-secret-jwt") {
		t.Fatalf("err = %v", err)
	}
}

func rsaKeyPEM(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	return k, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func TestGCPServiceAccountJWTBearer(t *testing.T) {
	key, pemKey := rsaKeyPEM(t)
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = r.ParseForm()
		if r.PostForm.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			t.Errorf("grant_type = %q", r.PostForm.Get("grant_type"))
		}
		parts := strings.Split(r.PostForm.Get("assertion"), ".")
		if len(parts) != 3 {
			t.Fatalf("assertion = %q", r.PostForm.Get("assertion"))
		}
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
			t.Errorf("JWT signature invalid: %v", err)
		}
		var claims map[string]any
		cb, _ := base64.RawURLEncoding.DecodeString(parts[1])
		_ = json.Unmarshal(cb, &claims)
		if claims["iss"] != "kryton@proj.iam.gserviceaccount.com" || claims["scope"] != GCPScope || claims["aud"] != "http://"+r.Host+"/token" || int64(claims["iat"].(float64)) != clk.Now().Unix() {
			t.Errorf("claims = %v", claims)
		}
		_, _ = fmt.Fprintf(w, `{"access_token":"ya29.%d","expires_in":3600}`, calls)
	}))
	defer srv.Close()
	srvURL := srv.URL
	file, _ := json.Marshal(map[string]string{"type": "service_account", "client_email": "kryton@proj.iam.gserviceaccount.com", "private_key": pemKey, "token_uri": srvURL + "/token"})
	ts, desc, err := NewGCP(GCPOptions{Clock: clk.Now, Env: envMap(map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": writeFile(t, "sa.json", string(file))})})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(desc, "PRIVATE") {
		t.Fatal("description leaks key")
	}
	tok, err := ts.Token(context.Background())
	if err != nil || tok != "ya29.1" {
		t.Fatalf("token = %q, %v", tok, err)
	}
	_, _ = ts.Token(context.Background())
	if calls != 1 {
		t.Fatalf("not cached (%d calls)", calls)
	}
	clk.Advance(56 * time.Minute)
	if tok, _ := ts.Token(context.Background()); tok != "ya29.2" {
		t.Fatalf("not refreshed: %q", tok)
	}
}

func TestGCPExternalAccountFederatedFile(t *testing.T) {
	var stsForm url.Values
	var impersonated bool
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		stsForm = r.PostForm
		_, _ = fmt.Fprint(w, `{"access_token":"federated-token","expires_in":3600}`)
	})
	mux.HandleFunc("/impersonate", func(w http.ResponseWriter, r *http.Request) {
		impersonated = r.Header.Get("Authorization") == "Bearer federated-token"
		_, _ = fmt.Fprintf(w, `{"accessToken":"sa-token","expireTime":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	subject := writeFile(t, "subject", "the-oidc-jwt\n")
	file, _ := json.Marshal(map[string]any{"type": "external_account", "audience": "//iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/p/providers/x",
		"token_url": srv.URL + "/v1/token", "credential_source": map[string]string{"file": subject}, "service_account_impersonation_url": srv.URL + "/impersonate"})
	ts, _, err := NewGCP(GCPOptions{Env: envMap(map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": writeFile(t, "wif.json", string(file))})})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ts.Token(context.Background())
	if err != nil || tok != "sa-token" || !impersonated {
		t.Fatalf("token=%q err=%v impersonated=%v", tok, err, impersonated)
	}
	if stsForm.Get("subject_token") != "the-oidc-jwt" || stsForm.Get("grant_type") != "urn:ietf:params:oauth:grant-type:token-exchange" || stsForm.Get("scope") != GCPScope {
		t.Fatalf("exchange form = %v", stsForm)
	}
}

func TestGCPStaticAndErrors(t *testing.T) {
	ts, desc, err := NewGCP(GCPOptions{Env: envMap(map[string]string{"GOOGLE_OAUTH_ACCESS_TOKEN": "static"})})
	if tok, _ := ts.Token(context.Background()); err != nil || tok != "static" || !strings.Contains(desc, "not refreshed") {
		t.Fatalf("static: %v %q", err, desc)
	}
	if _, _, err := NewGCP(GCPOptions{Env: envMap(nil)}); err == nil {
		t.Error("no credentials must be an error")
	}
	bad := writeFile(t, "bad.json", `{"type":"authorized_user"}`)
	if _, _, err := NewGCP(GCPOptions{Env: envMap(map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": bad})}); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Errorf("unsupported type: %v", err)
	}
	notJSON := writeFile(t, "x.json", `secret-material`)
	if _, _, err := NewGCP(GCPOptions{Env: envMap(map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": notJSON})}); err == nil || strings.Contains(err.Error(), "secret-material") {
		t.Errorf("parse error leaked content: %v", err)
	}
}

func TestAzureClientSecretAndFederated(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	var forms []url.Values
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		forms = append(forms, r.PostForm)
		paths = append(paths, r.URL.Path)
		_, _ = fmt.Fprintf(w, `{"access_token":"arm-%d","expires_in":3599}`, len(forms))
	}))
	defer srv.Close()
	ts, desc, err := NewAzure(AzureOptions{Clock: clk.Now, Authority: srv.URL, Env: envMap(map[string]string{"AZURE_TENANT_ID": "tenant-1", "AZURE_CLIENT_ID": "client-1", "AZURE_CLIENT_SECRET": "s3cret"})})
	if err != nil || desc != "client secret" {
		t.Fatalf("%v %q", err, desc)
	}
	tok, _ := ts.Token(context.Background())
	if tok != "arm-1" || paths[0] != "/tenant-1/oauth2/v2.0/token" || forms[0].Get("client_secret") != "s3cret" || forms[0].Get("scope") != AzureScope || forms[0].Get("grant_type") != "client_credentials" {
		t.Fatalf("token=%q path=%v form=%v", tok, paths, forms[0])
	}
	assertion := writeFile(t, "fed", "federated-jwt")
	ts, desc, err = NewAzure(AzureOptions{Clock: clk.Now, Authority: srv.URL, Env: envMap(map[string]string{"AZURE_TENANT_ID": "tenant-1", "AZURE_CLIENT_ID": "client-1", "AZURE_FEDERATED_TOKEN_FILE": assertion})})
	if err != nil || desc != "federated token file" {
		t.Fatal(err)
	}
	_, _ = ts.Token(context.Background())
	f := forms[len(forms)-1]
	if f.Get("client_assertion") != "federated-jwt" || f.Get("client_assertion_type") != "urn:ietf:params:oauth:client-assertion-type:jwt-bearer" || f.Get("client_secret") != "" {
		t.Fatalf("federated form = %v", f)
	}
	n := len(forms)
	_, _ = ts.Token(context.Background())
	clk.Advance(56 * time.Minute)
	_, _ = ts.Token(context.Background())
	if len(forms) != n+1 {
		t.Fatalf("expected exactly one refresh, saw %d calls", len(forms)-n)
	}
}

func TestAzureStaticAndMissing(t *testing.T) {
	ts, _, err := NewAzure(AzureOptions{Env: envMap(map[string]string{"AZURE_ACCESS_TOKEN": "tok"})})
	if tok, _ := ts.Token(context.Background()); err != nil || tok != "tok" {
		t.Fatal(err)
	}
	if _, _, err := NewAzure(AzureOptions{Env: envMap(nil)}); err == nil {
		t.Error("no credentials must be an error")
	}
	if _, _, err := NewAzure(AzureOptions{Env: envMap(map[string]string{"AZURE_TENANT_ID": "t", "AZURE_CLIENT_ID": "c"})}); err == nil {
		t.Error("tenant and client without secret or federated file must be an error")
	}
}

func TestTokenErrorsDoNotLeakRequestSecrets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = fmt.Fprint(w, `{"error":"invalid_client"}`)
	}))
	defer srv.Close()
	ts, _, _ := NewAzure(AzureOptions{Authority: srv.URL, Env: envMap(map[string]string{"AZURE_TENANT_ID": "t", "AZURE_CLIENT_ID": "c", "AZURE_CLIENT_SECRET": "topsecret"})})
	_, err := ts.Token(context.Background())
	if err == nil || strings.Contains(err.Error(), "topsecret") || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v", err)
	}
}
