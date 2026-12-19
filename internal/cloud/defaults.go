// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package cloud

import "github.com/zyvorai/kryton/internal/cloud/cloudapi"

// DefaultSizes are the Small/Medium/Large presets. Instance type names are
// well-known general-purpose types; [verify] availability in your region and
// account quota. No price is built in: set hourlyUsd yourself.
func DefaultSizes(driver string) map[string]Size {
	switch driver {
	case "aws":
		return map[string]Size{
			"small":  {CPU: 2, MemoryMiB: 4096, InstanceType: "t3.medium"},
			"medium": {CPU: 4, MemoryMiB: 16384, InstanceType: "m5.xlarge"},
			"large":  {CPU: 8, MemoryMiB: 32768, InstanceType: "m5.2xlarge"},
		}
	case "gcp":
		return map[string]Size{
			"small":  {CPU: 2, MemoryMiB: 4096, InstanceType: "e2-medium"},
			"medium": {CPU: 4, MemoryMiB: 16384, InstanceType: "e2-standard-4"},
			"large":  {CPU: 8, MemoryMiB: 32768, InstanceType: "e2-standard-8"},
		}
	case "azure":
		return map[string]Size{
			"small":  {CPU: 2, MemoryMiB: 4096, InstanceType: "Standard_B2s"},
			"medium": {CPU: 4, MemoryMiB: 16384, InstanceType: "Standard_D4s_v5"},
			"large":  {CPU: 8, MemoryMiB: 32768, InstanceType: "Standard_D8s_v5"},
		}
	}
	return map[string]Size{}
}

// DefaultImages maps Kryton template ids to the public marketplace images
// the vendors publish. Only Ubuntu LTS and Debian 12 are mapped; every
// entry is marked [verify] in docs/PROVIDERS-CLOUD.md because names and
// owners change. Anything else needs an explicit "images" entry.
func DefaultImages(driver string) map[string]cloudapi.ImageRef {
	switch driver {
	case "aws":
		return map[string]cloudapi.ImageRef{
			// Canonical's AWS account; newest matching image wins.
			"ubuntu-22.04": {Owner: "099720109477", NamePattern: "ubuntu/images/hvm-ssd/ubuntu-jammy-22.04-amd64-server-*"},
			"ubuntu-24.04": {Owner: "099720109477", NamePattern: "ubuntu/images/hvm-ssd-gp3/ubuntu-noble-24.04-amd64-server-*"},
			"debian-12":    {Owner: "136693071363", NamePattern: "debian-12-amd64-*"},
		}
	case "gcp":
		return map[string]cloudapi.ImageRef{
			"ubuntu-22.04": {Family: "projects/ubuntu-os-cloud/global/images/family/ubuntu-2204-lts"},
			"ubuntu-24.04": {Family: "projects/ubuntu-os-cloud/global/images/family/ubuntu-2404-lts-amd64"},
			"debian-12":    {Family: "projects/debian-cloud/global/images/family/debian-12"},
		}
	case "azure":
		return map[string]cloudapi.ImageRef{
			"ubuntu-22.04": {Publisher: "Canonical", Offer: "0001-com-ubuntu-server-jammy", SKU: "22_04-lts-gen2"},
			"ubuntu-24.04": {Publisher: "Canonical", Offer: "ubuntu-24_04-lts", SKU: "server"},
			"debian-12":    {Publisher: "Debian", Offer: "debian-12", SKU: "12-gen2"},
		}
	}
	return map[string]cloudapi.ImageRef{}
}
