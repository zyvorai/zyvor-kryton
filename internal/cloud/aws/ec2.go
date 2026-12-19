// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package aws

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
	"github.com/zyvorai/kryton/internal/cloud/cred"
)

const ec2Version = "2016-11-15"

// Config configures the EC2 client.
type Config struct {
	Region   string
	Endpoint string // default https://ec2.<region>.amazonaws.com/
	Creds    cred.AWSSource
	HTTP     *cloudapi.HTTP
	Clock    func() time.Time
}

// Client implements cloudapi.API over the EC2 Query API.
type Client struct {
	region, endpoint string
	creds            cred.AWSSource
	http             *cloudapi.HTTP
	clock            func() time.Time
}

// New builds a Client; it makes no network calls.
func New(c Config) (*Client, error) {
	if c.Region == "" {
		return nil, errors.New("aws: region is required")
	}
	if c.Creds == nil {
		return nil, cloudapi.ErrNoCredentials
	}
	cl := &Client{region: c.Region, endpoint: c.Endpoint, creds: c.Creds, http: c.HTTP, clock: c.Clock}
	if cl.endpoint == "" {
		cl.endpoint = "https://ec2." + c.Region + ".amazonaws.com/"
	}
	if cl.http == nil {
		cl.http = &cloudapi.HTTP{}
	}
	if cl.clock == nil {
		cl.clock = time.Now
	}
	return cl, nil
}

// Name implements cloudapi.API.
func (c *Client) Name() string { return "aws" }

// call performs one signed EC2 action and returns the XML body.
func (c *Client) call(ctx context.Context, action string, p url.Values) ([]byte, error) {
	p.Set("Action", action)
	p.Set("Version", ec2Version)
	body := []byte(p.Encode())
	_, out, err := c.http.Do(ctx, func() (*http.Request, error) {
		creds, err := c.creds.Retrieve(ctx)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequest(http.MethodPost, c.endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
		Sign(req, body, creds, c.region, "ec2", c.clock())
		return req, nil
	}, classify)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type xError struct {
	Code    string `xml:"Errors>Error>Code"`
	Message string `xml:"Errors>Error>Message"`
}

func classify(status int, body []byte) *cloudapi.Error {
	var x xError
	_ = xml.Unmarshal(body, &x)
	e := &cloudapi.Error{Status: status, Code: x.Code, Message: x.Message}
	if e.Message == "" {
		e.Message = http.StatusText(status)
	}
	switch {
	case strings.HasSuffix(x.Code, ".NotFound") || x.Code == "InvalidInstanceID.Malformed" && status == 404:
		e.Kind = cloudapi.KindNotFound
	case x.Code == "RequestLimitExceeded" || x.Code == "Throttling" || x.Code == "ThrottlingException":
		e.Kind = cloudapi.KindThrottled
	case strings.Contains(x.Code, "LimitExceeded") || strings.HasPrefix(x.Code, "InsufficientInstanceCapacity") || x.Code == "InsufficientCapacity" || x.Code == "VolumeLimitExceeded":
		e.Kind = cloudapi.KindCapacity
	case x.Code == "UnauthorizedOperation" || x.Code == "AuthFailure" || x.Code == "ExpiredToken" || x.Code == "InvalidClientTokenId" || x.Code == "SignatureDoesNotMatch" || x.Code == "OptInRequired" || status == 401 || status == 403:
		e.Kind = cloudapi.KindAuth
	case x.Code == "IdempotentParameterMismatch" || strings.HasSuffix(x.Code, ".Duplicate") || strings.HasSuffix(x.Code, "AlreadyExists"):
		e.Kind = cloudapi.KindConflict
	case status == 429:
		e.Kind = cloudapi.KindThrottled
	case status >= 500:
		e.Kind = cloudapi.KindServer
	case status >= 400:
		e.Kind = cloudapi.KindInvalid
	}
	return e
}

type xTag struct {
	Key   string `xml:"key"`
	Value string `xml:"value"`
}

type xInstance struct {
	ID    string `xml:"instanceId"`
	Image string `xml:"imageId"`
	State struct {
		Name string `xml:"name"`
	} `xml:"instanceState"`
	PrivateIP string `xml:"privateIpAddress"`
	PublicIP  string `xml:"ipAddress"`
	Launch    string `xml:"launchTime"`
	Type      string `xml:"instanceType"`
	Placement struct {
		AZ string `xml:"availabilityZone"`
	} `xml:"placement"`
	RootDevice string `xml:"rootDeviceName"`
	Devices    []struct {
		Name string `xml:"deviceName"`
		Ebs  struct {
			Volume string `xml:"volumeId"`
		} `xml:"ebs"`
	} `xml:"blockDeviceMapping>item"`
	Tags []xTag `xml:"tagSet>item"`
}

func (x xInstance) toInstance() cloudapi.Instance {
	in := cloudapi.Instance{ID: x.ID, Name: x.ID, State: mapState(x.State.Name), PrivateIP: x.PrivateIP, PublicIP: x.PublicIP, Type: x.Type, Zone: x.Placement.AZ, Tags: map[string]string{}}
	in.Launched, _ = time.Parse(time.RFC3339, x.Launch)
	for _, t := range x.Tags {
		in.Tags[t.Key] = t.Value
	}
	for _, d := range x.Devices {
		if d.Name == x.RootDevice {
			in.RootDisk = d.Ebs.Volume
		}
	}
	return in
}

func mapState(s string) cloudapi.State {
	switch s {
	case "pending":
		return cloudapi.StatePending
	case "running":
		return cloudapi.StateRunning
	case "stopping":
		return cloudapi.StateStopping
	case "stopped":
		return cloudapi.StateStopped
	case "shutting-down":
		return cloudapi.StateTerminating
	case "terminated":
		return cloudapi.StateTerminated
	}
	return cloudapi.StateUnknown
}

func addTags(p url.Values, prefix string, tags map[string]string) {
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		p.Set(fmt.Sprintf("%s.Tag.%d.Key", prefix, i+1), k)
		p.Set(fmt.Sprintf("%s.Tag.%d.Value", prefix, i+1), tags[k])
	}
}

func addFilters(p url.Values, tags map[string]string, extra map[string][]string) {
	n := 0
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		n++
		p.Set(fmt.Sprintf("Filter.%d.Name", n), "tag:"+k)
		p.Set(fmt.Sprintf("Filter.%d.Value.1", n), tags[k])
	}
	names := make([]string, 0, len(extra))
	for k := range extra {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		n++
		p.Set(fmt.Sprintf("Filter.%d.Name", n), k)
		for i, v := range extra[k] {
			p.Set(fmt.Sprintf("Filter.%d.Value.%d", n, i+1), v)
		}
	}
}

// Probe calls DescribeRegions for the configured region only (read-only).
func (c *Client) Probe(ctx context.Context) error {
	p := url.Values{}
	p.Set("RegionName.1", c.region)
	_, err := c.call(ctx, "DescribeRegions", p)
	return err
}

type xImage struct {
	ID         string `xml:"imageId"`
	Created    string `xml:"creationDate"`
	RootDevice string `xml:"rootDeviceName"`
}

// resolveImage returns the AMI id and its root device name.
func (c *Client) resolveImage(ctx context.Context, ref cloudapi.ImageRef) (string, string, error) {
	p := url.Values{}
	switch {
	case ref.ID != "":
		p.Set("ImageId.1", ref.ID)
	case ref.Owner != "" && ref.NamePattern != "":
		p.Set("Owner.1", ref.Owner)
		addFilters(p, nil, map[string][]string{"name": {ref.NamePattern}, "state": {"available"}, "architecture": {"x86_64"}, "root-device-type": {"ebs"}, "virtualization-type": {"hvm"}})
	default:
		return "", "", &cloudapi.Error{Kind: cloudapi.KindInvalid, Code: "ImageRef", Message: "aws image needs id, or owner with namePattern"}
	}
	b, err := c.call(ctx, "DescribeImages", p)
	if err != nil {
		return "", "", err
	}
	var r struct {
		Images []xImage `xml:"imagesSet>item"`
	}
	if err := xml.Unmarshal(b, &r); err != nil {
		return "", "", fmt.Errorf("parse DescribeImages: %w", err)
	}
	if len(r.Images) == 0 {
		return "", "", &cloudapi.Error{Kind: cloudapi.KindNotFound, Code: "ImageNotFound", Message: "no AWS image matches the mapping"}
	}
	sort.Slice(r.Images, func(i, j int) bool { return r.Images[i].Created > r.Images[j].Created })
	return r.Images[0].ID, r.Images[0].RootDevice, nil
}

// Launch implements cloudapi.API. The request token becomes the EC2
// ClientToken, so a retried Launch returns the original instance.
func (c *Client) Launch(ctx context.Context, req cloudapi.LaunchRequest) (cloudapi.Instance, error) {
	ami, root, err := c.resolveImage(ctx, req.Image)
	if err != nil {
		return cloudapi.Instance{}, err
	}
	if root == "" {
		root = "/dev/sda1"
	}
	p := url.Values{}
	p.Set("ImageId", ami)
	p.Set("InstanceType", req.InstanceType)
	p.Set("MinCount", "1")
	p.Set("MaxCount", "1")
	p.Set("ClientToken", req.Token)
	p.Set("BlockDeviceMapping.1.DeviceName", root)
	p.Set("BlockDeviceMapping.1.Ebs.VolumeSize", strconv.Itoa(req.DiskGiB))
	p.Set("BlockDeviceMapping.1.Ebs.VolumeType", "gp3")
	p.Set("BlockDeviceMapping.1.Ebs.DeleteOnTermination", "true")
	p.Set("NetworkInterface.1.DeviceIndex", "0")
	p.Set("NetworkInterface.1.SubnetId", req.Network.Subnet)
	p.Set("NetworkInterface.1.AssociatePublicIpAddress", strconv.FormatBool(req.Network.PublicIP))
	p.Set("NetworkInterface.1.DeleteOnTermination", "true")
	for i, sg := range req.Network.SecurityGroups {
		p.Set(fmt.Sprintf("NetworkInterface.1.SecurityGroupId.%d", i+1), sg)
	}
	// IMDSv2 only, one hop: guests behind NAT cannot reach host credentials.
	p.Set("MetadataOptions.HttpTokens", "required")
	p.Set("MetadataOptions.HttpPutResponseHopLimit", "1")
	p.Set("InstanceInitiatedShutdownBehavior", "stop")
	for i, rt := range []string{"instance", "volume", "network-interface"} {
		pre := fmt.Sprintf("TagSpecification.%d", i+1)
		p.Set(pre+".ResourceType", rt)
		addTags(p, pre, withName(req.Tags, req.Name))
	}
	if req.UserData != "" {
		p.Set("UserData", base64.StdEncoding.EncodeToString([]byte(req.UserData)))
	}
	b, err := c.call(ctx, "RunInstances", p)
	if err != nil {
		return cloudapi.Instance{}, err
	}
	var r struct {
		Instances []xInstance `xml:"instancesSet>item"`
	}
	if err := xml.Unmarshal(b, &r); err != nil || len(r.Instances) == 0 {
		return cloudapi.Instance{}, errors.New("aws: RunInstances returned no instance")
	}
	return r.Instances[0].toInstance(), nil
}

func withName(tags map[string]string, name string) map[string]string {
	out := make(map[string]string, len(tags)+1)
	for k, v := range tags {
		out[k] = v
	}
	out["Name"] = name
	return out
}

// List implements cloudapi.API.
func (c *Client) List(ctx context.Context, tags map[string]string) ([]cloudapi.Instance, error) {
	var out []cloudapi.Instance
	token := ""
	for page := 0; page < 100; page++ {
		p := url.Values{}
		addFilters(p, tags, map[string][]string{"instance-state-name": {"pending", "running", "stopping", "stopped", "shutting-down"}})
		if token != "" {
			p.Set("NextToken", token)
		}
		b, err := c.call(ctx, "DescribeInstances", p)
		if err != nil {
			return nil, err
		}
		var r struct {
			Instances []xInstance `xml:"reservationSet>item>instancesSet>item"`
			Next      string      `xml:"nextToken"`
		}
		if err := xml.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("parse DescribeInstances: %w", err)
		}
		for _, x := range r.Instances {
			if in := x.toInstance(); in.State.Live() {
				out = append(out, in)
			}
		}
		if r.Next == "" {
			return out, nil
		}
		token = r.Next
	}
	return out, nil
}

func idParams(inst cloudapi.Instance) url.Values {
	p := url.Values{}
	p.Set("InstanceId.1", inst.ID)
	return p
}

// Start implements cloudapi.API.
func (c *Client) Start(ctx context.Context, inst cloudapi.Instance) error {
	_, err := c.call(ctx, "StartInstances", idParams(inst))
	return err
}

// Stop implements cloudapi.API.
func (c *Client) Stop(ctx context.Context, inst cloudapi.Instance) error {
	_, err := c.call(ctx, "StopInstances", idParams(inst))
	return err
}

// Terminate implements cloudapi.API. Root volumes and the ENI were created
// with DeleteOnTermination, so terminating removes everything Launch made.
func (c *Client) Terminate(ctx context.Context, inst cloudapi.Instance) error {
	_, err := c.call(ctx, "TerminateInstances", idParams(inst))
	if cloudapi.IsKind(err, cloudapi.KindNotFound) {
		return nil
	}
	return err
}

type xSnapshot struct {
	ID     string `xml:"snapshotId"`
	Status string `xml:"status"`
	Start  string `xml:"startTime"`
	Tags   []xTag `xml:"tagSet>item"`
}

func (x xSnapshot) toSnapshot() cloudapi.Snapshot {
	s := cloudapi.Snapshot{ID: x.ID, Tags: map[string]string{}}
	switch x.Status {
	case "completed":
		s.State = "ready"
	case "error":
		s.State = "error"
	default:
		s.State = "pending"
	}
	s.Created, _ = time.Parse(time.RFC3339, x.Start)
	for _, t := range x.Tags {
		s.Tags[t.Key] = t.Value
	}
	s.Name = s.Tags["Name"]
	return s
}

// CreateSnapshot snapshots the instance's root EBS volume (not an AMI).
func (c *Client) CreateSnapshot(ctx context.Context, inst cloudapi.Instance, name string, tags map[string]string) (cloudapi.Snapshot, error) {
	if inst.RootDisk == "" {
		return cloudapi.Snapshot{}, &cloudapi.Error{Kind: cloudapi.KindInvalid, Code: "NoRootVolume", Message: "instance reports no root EBS volume"}
	}
	p := url.Values{}
	p.Set("VolumeId", inst.RootDisk)
	p.Set("Description", "kryton snapshot "+name)
	p.Set("TagSpecification.1.ResourceType", "snapshot")
	addTags(p, "TagSpecification.1", withName(tags, name))
	b, err := c.call(ctx, "CreateSnapshot", p)
	if err != nil {
		return cloudapi.Snapshot{}, err
	}
	var x xSnapshot
	if err := xml.Unmarshal(b, &x); err != nil || x.ID == "" {
		return cloudapi.Snapshot{}, errors.New("aws: CreateSnapshot returned no snapshot")
	}
	s := x.toSnapshot()
	s.Name = name
	return s, nil
}

// ListSnapshots implements cloudapi.API (own snapshots only).
func (c *Client) ListSnapshots(ctx context.Context, tags map[string]string) ([]cloudapi.Snapshot, error) {
	var out []cloudapi.Snapshot
	token := ""
	for page := 0; page < 100; page++ {
		p := url.Values{}
		p.Set("Owner.1", "self")
		addFilters(p, tags, nil)
		if token != "" {
			p.Set("NextToken", token)
		}
		b, err := c.call(ctx, "DescribeSnapshots", p)
		if err != nil {
			return nil, err
		}
		var r struct {
			Snaps []xSnapshot `xml:"snapshotSet>item"`
			Next  string      `xml:"nextToken"`
		}
		if err := xml.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("parse DescribeSnapshots: %w", err)
		}
		for _, s := range r.Snaps {
			out = append(out, s.toSnapshot())
		}
		if r.Next == "" {
			break
		}
		token = r.Next
	}
	return out, nil
}

// DeleteSnapshot implements cloudapi.API.
func (c *Client) DeleteSnapshot(ctx context.Context, s cloudapi.Snapshot) error {
	p := url.Values{}
	p.Set("SnapshotId", s.ID)
	_, err := c.call(ctx, "DeleteSnapshot", p)
	if cloudapi.IsKind(err, cloudapi.KindNotFound) {
		return nil
	}
	return err
}

var _ cloudapi.API = (*Client)(nil)
