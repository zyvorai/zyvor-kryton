// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cred

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// AzureScope is the Azure Resource Manager audience.
const AzureScope = "https://management.azure.com/.default"

// AzureOptions configures NewAzure.
type AzureOptions struct {
	Env        Env
	Clock      Clock
	HTTPClient *http.Client
	// Authority overrides AZURE_AUTHORITY_HOST (default https://login.microsoftonline.com).
	Authority string
}

// NewAzure picks AZURE_ACCESS_TOKEN (static), or AZURE_TENANT_ID with
// AZURE_CLIENT_ID plus either AZURE_FEDERATED_TOKEN_FILE (workload identity,
// client assertion) or AZURE_CLIENT_SECRET.
func NewAzure(o AzureOptions) (TokenSource, string, error) {
	env := o.Env
	if env == nil {
		env = OSEnv
	}
	if t := env("AZURE_ACCESS_TOKEN"); t != "" {
		return StaticToken(t), "static access token (not refreshed)", nil
	}
	tenant, client := env("AZURE_TENANT_ID"), env("AZURE_CLIENT_ID")
	if tenant == "" || client == "" {
		return nil, "", errors.New("no Azure credentials: set AZURE_TENANT_ID and AZURE_CLIENT_ID with AZURE_FEDERATED_TOKEN_FILE or AZURE_CLIENT_SECRET, or AZURE_ACCESS_TOKEN")
	}
	authority := o.Authority
	if authority == "" {
		authority = env("AZURE_AUTHORITY_HOST")
	}
	if authority == "" {
		authority = "https://login.microsoftonline.com"
	}
	endpoint := strings.TrimRight(authority, "/") + "/" + url.PathEscape(tenant) + "/oauth2/v2.0/token"
	clock := o.Clock
	if clock == nil {
		clock = time.Now
	}
	tokenFile, secret := env("AZURE_FEDERATED_TOKEN_FILE"), env("AZURE_CLIENT_SECRET")
	if tokenFile == "" && secret == "" {
		return nil, "", errors.New("the Azure client needs AZURE_FEDERATED_TOKEN_FILE or AZURE_CLIENT_SECRET")
	}
	c := &Cached[string]{Clock: o.Clock}
	desc := "client secret"
	if tokenFile != "" {
		desc = "federated token file"
	}
	c.Fetch = func(ctx context.Context) (string, time.Time, error) {
		form := url.Values{"grant_type": {"client_credentials"}, "client_id": {client}, "scope": {AzureScope}}
		if tokenFile != "" {
			assertion, err := readSecretFile(tokenFile)
			if err != nil {
				return "", time.Time{}, err
			}
			form.Set("client_assertion_type", "urn:ietf:params:oauth:client-assertion-type:jwt-bearer")
			form.Set("client_assertion", assertion)
		} else {
			form.Set("client_secret", secret)
		}
		return oauthToken(ctx, o.HTTPClient, endpoint, form.Encode(), clock, nil)
	}
	return cachedToken{c}, desc, nil
}
