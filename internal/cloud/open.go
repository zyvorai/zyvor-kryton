// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cloud

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/zyvorai/kryton/internal/cloud/aws"
	"github.com/zyvorai/kryton/internal/cloud/azure"
	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
	"github.com/zyvorai/kryton/internal/cloud/cred"
	"github.com/zyvorai/kryton/internal/cloud/gcp"
)

// OpenOptions are the inputs Open needs beyond the config.
type OpenOptions struct {
	Env        cred.Env
	Catalog    ImageCatalog
	Log        *slog.Logger
	Projects   []string
	HTTPClient *http.Client
	Clock      func() time.Time
	Sleep      func(context.Context, time.Duration) error
	// STSEndpoint overrides the AWS STS endpoint (tests).
	STSEndpoint string
}

// Open validates cfg, resolves credentials and builds the driver and Provider.
// It makes no network call.
func Open(cfg Config, o OpenOptions) (*Provider, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid cloud config: %w", err)
	}
	h := &cloudapi.HTTP{Client: o.HTTPClient, Sleep: o.Sleep}
	opt := Options{Catalog: o.Catalog, Clock: o.Clock, Log: o.Log, Sleep: o.Sleep, Projects: o.Projects}
	var api cloudapi.API
	switch cfg.Driver {
	case "aws":
		src, err := cred.NewAWS(cred.AWSOptions{Env: o.Env, Clock: o.Clock, HTTPClient: o.HTTPClient, Region: cfg.Region, STSEndpoint: o.STSEndpoint})
		if err != nil {
			return nil, err
		}
		c, err := aws.New(aws.Config{Region: cfg.Region, Endpoint: cfg.Endpoint, Creds: src, HTTP: h, Clock: o.Clock})
		if err != nil {
			return nil, err
		}
		api, opt.CredSource = c, src.Description()
		opt.CredCheck = func(ctx context.Context) error { _, err := src.Retrieve(ctx); return err }
	case "gcp":
		ts, desc, err := cred.NewGCP(cred.GCPOptions{Env: o.Env, Clock: o.Clock, HTTPClient: o.HTTPClient})
		if err != nil {
			return nil, err
		}
		c, err := gcp.New(gcp.Config{Project: cfg.Account, Zone: cfg.Zone, Endpoint: cfg.Endpoint, Tokens: ts, HTTP: h})
		if err != nil {
			return nil, err
		}
		api, opt.CredSource = c, desc
		opt.CredCheck = func(ctx context.Context) error { _, err := ts.Token(ctx); return err }
	case "azure":
		ts, desc, err := cred.NewAzure(cred.AzureOptions{Env: o.Env, Clock: o.Clock, HTTPClient: o.HTTPClient})
		if err != nil {
			return nil, err
		}
		c, err := azure.New(azure.Config{SubscriptionID: cfg.Account, ResourceGroup: cfg.ResourceGroup, Location: cfg.Region, Endpoint: cfg.Endpoint, Tokens: ts, HTTP: h})
		if err != nil {
			return nil, err
		}
		api, opt.CredSource = c, desc
		opt.CredCheck = func(ctx context.Context) error { _, err := ts.Token(ctx); return err }
	}
	return New(cfg, api, opt), nil
}
