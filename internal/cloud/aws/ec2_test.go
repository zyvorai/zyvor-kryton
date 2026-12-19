// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package aws

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zyvorai/kryton/internal/cloud/cloudapi"
	"github.com/zyvorai/kryton/internal/cloud/cred"
)

type fakeInst struct {
	id, state, token, typ string
	tags                  map[string]string
}

type fakeEC2 struct {
	mu       sync.Mutex
	t        *testing.T
	secret   string
	insts    []*fakeInst
	snaps    map[string]map[string]string
	calls    []url.Values
	fail     map[string][]int // action -> statuses to return before succeeding
	errCode  map[string]string
	sigCheck bool
}

func (f *fakeEC2) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	if f.sigCheck {
		// Recompute the signature server-side from the bytes received.
		auth := r.Header.Get("Authorization")
		clone, _ := http.NewRequest(r.Method, "http://"+r.Host+r.URL.RequestURI(), nil)
		clone.Header.Set("Content-Type", r.Header.Get("Content-Type"))
		ts, _ := time.Parse(amzDate, r.Header.Get("X-Amz-Date"))
		Sign(clone, body, cred.AWSCreds{AccessKeyID: "AKIATEST", SecretAccessKey: f.secret, SessionToken: r.Header.Get("X-Amz-Security-Token")}, "eu-west-1", "ec2", ts)
		if clone.Header.Get("Authorization") != auth || !strings.Contains(auth, "Credential=AKIATEST/") {
			w.WriteHeader(403)
			_, _ = fmt.Fprint(w, `<Response><Errors><Error><Code>SignatureDoesNotMatch</Code><Message>bad signature</Message></Error></Errors></Response>`)
			return
		}
	}
	form, _ := url.ParseQuery(string(body))
	action := form.Get("Action")
	f.calls = append(f.calls, form)
	if q := f.fail[action]; len(q) > 0 {
		f.fail[action] = q[1:]
		w.WriteHeader(q[0])
		_, _ = fmt.Fprintf(w, `<Response><Errors><Error><Code>%s</Code><Message>try later</Message></Error></Errors></Response>`, f.errCode[action])
		return
	}
	switch action {
	case "DescribeRegions":
		_, _ = fmt.Fprint(w, `<DescribeRegionsResponse><regionInfo><item><regionName>eu-west-1</regionName></item></regionInfo></DescribeRegionsResponse>`)
	case "DescribeImages":
		_, _ = fmt.Fprint(w, `<DescribeImagesResponse><imagesSet>
<item><imageId>ami-old</imageId><creationDate>2024-01-01T00:00:00.000Z</creationDate><rootDeviceName>/dev/sda1</rootDeviceName></item>
<item><imageId>ami-new</imageId><creationDate>2025-06-01T00:00:00.000Z</creationDate><rootDeviceName>/dev/sda1</rootDeviceName></item></imagesSet></DescribeImagesResponse>`)
	case "RunInstances":
		tok := form.Get("ClientToken")
		for _, in := range f.insts {
			if in.token == tok {
				_, _ = fmt.Fprintf(w, `<RunInstancesResponse><instancesSet>%s</instancesSet></RunInstancesResponse>`, f.instXML(in))
				return
			}
		}
		in := &fakeInst{id: fmt.Sprintf("i-%04d", len(f.insts)+1), state: "pending", token: tok, typ: form.Get("InstanceType"), tags: map[string]string{}}
		for i := 1; form.Get(fmt.Sprintf("TagSpecification.1.Tag.%d.Key", i)) != ""; i++ {
			in.tags[form.Get(fmt.Sprintf("TagSpecification.1.Tag.%d.Key", i))] = form.Get(fmt.Sprintf("TagSpecification.1.Tag.%d.Value", i))
		}
		f.insts = append(f.insts, in)
		_, _ = fmt.Fprintf(w, `<RunInstancesResponse><instancesSet>%s</instancesSet></RunInstancesResponse>`, f.instXML(in))
	case "DescribeInstances":
		var sb strings.Builder
		for _, in := range f.insts {
			if f.matches(form, in) {
				sb.WriteString("<item><instancesSet>" + f.instXML(in) + "</instancesSet></item>")
			}
		}
		_, _ = fmt.Fprintf(w, `<DescribeInstancesResponse><reservationSet>%s</reservationSet></DescribeInstancesResponse>`, sb.String())
	case "StartInstances", "StopInstances", "TerminateInstances":
		for _, in := range f.insts {
			if in.id == form.Get("InstanceId.1") {
				in.state = map[string]string{"StartInstances": "pending", "StopInstances": "stopping", "TerminateInstances": "shutting-down"}[action]
				_, _ = fmt.Fprintf(w, `<%sResponse/>`, action)
				return
			}
		}
		w.WriteHeader(400)
		_, _ = fmt.Fprint(w, `<Response><Errors><Error><Code>InvalidInstanceID.NotFound</Code><Message>no such instance</Message></Error></Errors></Response>`)
	case "CreateSnapshot":
		id := fmt.Sprintf("snap-%04d", len(f.snaps)+1)
		tags := map[string]string{}
		for i := 1; form.Get(fmt.Sprintf("TagSpecification.1.Tag.%d.Key", i)) != ""; i++ {
			tags[form.Get(fmt.Sprintf("TagSpecification.1.Tag.%d.Key", i))] = form.Get(fmt.Sprintf("TagSpecification.1.Tag.%d.Value", i))
		}
		f.snaps[id] = tags
		_, _ = fmt.Fprintf(w, `<CreateSnapshotResponse><snapshotId>%s</snapshotId><status>pending</status><startTime>2026-01-02T03:04:05Z</startTime></CreateSnapshotResponse>`, id)
	case "DescribeSnapshots":
		var sb strings.Builder
		ids := make([]string, 0)
		for id := range f.snaps {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			ok := true
			for i := 1; form.Get(fmt.Sprintf("Filter.%d.Name", i)) != ""; i++ {
				k := strings.TrimPrefix(form.Get(fmt.Sprintf("Filter.%d.Name", i)), "tag:")
				if f.snaps[id][k] != form.Get(fmt.Sprintf("Filter.%d.Value.1", i)) {
					ok = false
				}
			}
			if ok {
				fmt.Fprintf(&sb, "<item><snapshotId>%s</snapshotId><status>completed</status><startTime>2026-01-02T03:04:05Z</startTime><tagSet>%s</tagSet></item>", id, tagXML(f.snaps[id]))
			}
		}
		_, _ = fmt.Fprintf(w, `<DescribeSnapshotsResponse><snapshotSet>%s</snapshotSet></DescribeSnapshotsResponse>`, sb.String())
	case "DeleteSnapshot":
		delete(f.snaps, form.Get("SnapshotId"))
		_, _ = fmt.Fprint(w, `<DeleteSnapshotResponse><return>true</return></DeleteSnapshotResponse>`)
	default:
		w.WriteHeader(400)
		_, _ = fmt.Fprintf(w, `<Response><Errors><Error><Code>InvalidAction</Code><Message>%s</Message></Error></Errors></Response>`, action)
	}
}

func tagXML(tags map[string]string) string {
	var sb strings.Builder
	for k, v := range tags {
		sb.WriteString("<item><key>" + k + "</key><value>" + v + "</value></item>")
	}
	return sb.String()
}

func (f *fakeEC2) instXML(in *fakeInst) string {
	return fmt.Sprintf(`<item><instanceId>%s</instanceId><instanceState><name>%s</name></instanceState><privateIpAddress>10.0.0.5</privateIpAddress><launchTime>2026-01-02T03:04:05.000Z</launchTime><instanceType>%s</instanceType><placement><availabilityZone>eu-west-1a</availabilityZone></placement><rootDeviceName>/dev/sda1</rootDeviceName><blockDeviceMapping><item><deviceName>/dev/sda1</deviceName><ebs><volumeId>vol-%s</volumeId></ebs></item></blockDeviceMapping><tagSet>%s</tagSet></item>`, in.id, in.state, in.typ, in.id, tagXML(in.tags))
}

func (f *fakeEC2) matches(form url.Values, in *fakeInst) bool {
	for i := 1; form.Get(fmt.Sprintf("Filter.%d.Name", i)) != ""; i++ {
		name := form.Get(fmt.Sprintf("Filter.%d.Name", i))
		if name == "instance-state-name" {
			ok := false
			for j := 1; form.Get(fmt.Sprintf("Filter.%d.Value.%d", i, j)) != ""; j++ {
				ok = ok || form.Get(fmt.Sprintf("Filter.%d.Value.%d", i, j)) == in.state
			}
			if !ok {
				return false
			}
			continue
		}
		if in.tags[strings.TrimPrefix(name, "tag:")] != form.Get(fmt.Sprintf("Filter.%d.Value.1", i)) {
			return false
		}
	}
	return true
}

type staticAWS struct{}

func (staticAWS) Retrieve(context.Context) (cred.AWSCreds, error) {
	return cred.AWSCreds{AccessKeyID: "AKIATEST", SecretAccessKey: "secret-key-for-tests", SessionToken: "sess"}, nil
}
func (staticAWS) Description() string { return "test" }

func newTestClient(t *testing.T) (*Client, *fakeEC2, *[]time.Duration) {
	t.Helper()
	f := &fakeEC2{t: t, secret: "secret-key-for-tests", snaps: map[string]map[string]string{}, fail: map[string][]int{}, errCode: map[string]string{}, sigCheck: true}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	var sleeps []time.Duration
	c, err := New(Config{Region: "eu-west-1", Endpoint: srv.URL + "/", Creds: staticAWS{}, Clock: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
		HTTP: &cloudapi.HTTP{Retries: 3, Sleep: func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil }}})
	if err != nil {
		t.Fatal(err)
	}
	return c, f, &sleeps
}

func launchReq() cloudapi.LaunchRequest {
	return cloudapi.LaunchRequest{
		Name: "web-1a2b3c4d", Token: "tok-1", Image: cloudapi.ImageRef{Owner: "099720109477", NamePattern: "ubuntu/images/hvm-ssd/ubuntu-jammy-22.04-amd64-server-*"},
		InstanceType: "t3.medium", DiskGiB: 30, UserData: "#cloud-config\n",
		Network: cloudapi.Network{Subnet: "subnet-1", SecurityGroups: []string{"sg-1", "sg-2"}},
		Tags:    map[string]string{cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: "lab", cloudapi.TagID: "id-1", cloudapi.TagExpires: "2026-01-02T04:04:05Z"},
	}
}

func TestLaunchRequestShapeAndTags(t *testing.T) {
	c, f, _ := newTestClient(t)
	in, err := c.Launch(context.Background(), launchReq())
	if err != nil {
		t.Fatal(err)
	}
	if in.ID != "i-0001" || in.Tags[cloudapi.TagID] != "id-1" || in.RootDisk != "vol-i-0001" || in.State != cloudapi.StatePending {
		t.Fatalf("instance = %+v", in)
	}
	var run url.Values
	for _, call := range f.calls {
		if call.Get("Action") == "DescribeImages" {
			if call.Get("Owner.1") != "099720109477" || call.Get("Filter.1.Name") == "" {
				t.Errorf("image lookup lacks owner/filter: %v", call)
			}
		}
		if call.Get("Action") == "RunInstances" {
			run = call
		}
	}
	want := map[string]string{
		"ImageId": "ami-new", "InstanceType": "t3.medium", "ClientToken": "tok-1", "MinCount": "1", "MaxCount": "1",
		"BlockDeviceMapping.1.DeviceName": "/dev/sda1", "BlockDeviceMapping.1.Ebs.VolumeSize": "30", "BlockDeviceMapping.1.Ebs.DeleteOnTermination": "true",
		"NetworkInterface.1.SubnetId": "subnet-1", "NetworkInterface.1.AssociatePublicIpAddress": "false", "NetworkInterface.1.DeleteOnTermination": "true",
		"NetworkInterface.1.SecurityGroupId.1": "sg-1", "NetworkInterface.1.SecurityGroupId.2": "sg-2",
		"MetadataOptions.HttpTokens": "required", "MetadataOptions.HttpPutResponseHopLimit": "1",
	}
	for k, v := range want {
		if run.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, run.Get(k), v)
		}
	}
	// Tags go on the instance, its volume and its network interface at creation time.
	for i, rt := range []string{"instance", "volume", "network-interface"} {
		pre := fmt.Sprintf("TagSpecification.%d", i+1)
		if run.Get(pre+".ResourceType") != rt {
			t.Fatalf("%s.ResourceType = %q", pre, run.Get(pre+".ResourceType"))
		}
		got := map[string]string{}
		for n := 1; run.Get(fmt.Sprintf("%s.Tag.%d.Key", pre, n)) != ""; n++ {
			got[run.Get(fmt.Sprintf("%s.Tag.%d.Key", pre, n))] = run.Get(fmt.Sprintf("%s.Tag.%d.Value", pre, n))
		}
		for _, k := range []string{cloudapi.TagCreatedBy, cloudapi.TagTenant, cloudapi.TagID, cloudapi.TagExpires, "Name"} {
			if got[k] == "" {
				t.Errorf("%s lacks tag %s: %v", rt, k, got)
			}
		}
		if got[cloudapi.TagCreatedBy] != "kryton" || got[cloudapi.TagExpires] != "2026-01-02T04:04:05Z" {
			t.Errorf("%s tags = %v", rt, got)
		}
	}
	if run.Get("UserData") == "" {
		t.Error("user data not sent")
	}
	if run.Get("NetworkInterface.1.AssociatePublicIpAddress") != "false" {
		t.Error("public IP must default to off")
	}
}

func TestLaunchIsIdempotentOnToken(t *testing.T) {
	c, f, _ := newTestClient(t)
	a, err := c.Launch(context.Background(), launchReq())
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Launch(context.Background(), launchReq())
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID || len(f.insts) != 1 {
		t.Fatalf("retry created a second instance: %s vs %s (%d instances)", a.ID, b.ID, len(f.insts))
	}
}

func TestListFiltersByTagAndSkipsTerminated(t *testing.T) {
	c, f, _ := newTestClient(t)
	_, _ = c.Launch(context.Background(), launchReq())
	r2 := launchReq()
	r2.Token, r2.Tags = "tok-2", map[string]string{cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: "other", cloudapi.TagID: "id-2"}
	_, _ = c.Launch(context.Background(), r2)
	f.insts[0].state = "running"
	got, err := c.List(context.Background(), map[string]string{cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: "lab"})
	if err != nil || len(got) != 1 || got[0].Tags[cloudapi.TagID] != "id-1" || got[0].State != cloudapi.StateRunning {
		t.Fatalf("list = %+v, %v", got, err)
	}
	f.insts[1].state = "terminated"
	all, _ := c.List(context.Background(), map[string]string{cloudapi.TagCreatedBy: "kryton"})
	if len(all) != 1 {
		t.Fatalf("terminated instance listed: %+v", all)
	}
}

func TestLifecycleCalls(t *testing.T) {
	c, f, _ := newTestClient(t)
	in, _ := c.Launch(context.Background(), launchReq())
	ctx := context.Background()
	if err := c.Stop(ctx, in); err != nil || f.insts[0].state != "stopping" {
		t.Fatalf("stop: %v %s", err, f.insts[0].state)
	}
	if err := c.Start(ctx, in); err != nil || f.insts[0].state != "pending" {
		t.Fatalf("start: %v %s", err, f.insts[0].state)
	}
	if err := c.Terminate(ctx, in); err != nil || f.insts[0].state != "shutting-down" {
		t.Fatalf("terminate: %v %s", err, f.insts[0].state)
	}
	if err := c.Terminate(ctx, cloudapi.Instance{ID: "i-gone"}); err != nil {
		t.Fatalf("terminate of a missing instance must be a no-op, got %v", err)
	}
}

func TestSnapshotsTaggedAndListable(t *testing.T) {
	c, f, _ := newTestClient(t)
	ctx := context.Background()
	in, _ := c.Launch(ctx, launchReq())
	tags := map[string]string{cloudapi.TagCreatedBy: "kryton", cloudapi.TagTenant: "lab", cloudapi.TagID: "id-1"}
	s, err := c.CreateSnapshot(ctx, in, "before-upgrade", tags)
	if err != nil || s.ID != "snap-0001" || s.Name != "before-upgrade" {
		t.Fatalf("snapshot = %+v, %v", s, err)
	}
	var create url.Values
	for _, call := range f.calls {
		if call.Get("Action") == "CreateSnapshot" {
			create = call
		}
	}
	if create.Get("VolumeId") != "vol-i-0001" || create.Get("TagSpecification.1.ResourceType") != "snapshot" {
		t.Fatalf("create snapshot call = %v", create)
	}
	list, err := c.ListSnapshots(ctx, tags)
	if err != nil || len(list) != 1 || list[0].State != "ready" || list[0].Name != "before-upgrade" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if err := c.DeleteSnapshot(ctx, list[0]); err != nil || len(f.snaps) != 0 {
		t.Fatalf("delete: %v %v", err, f.snaps)
	}
	if _, err := c.CreateSnapshot(ctx, cloudapi.Instance{ID: "i-x"}, "x", tags); !cloudapi.IsKind(err, cloudapi.KindInvalid) {
		t.Fatalf("snapshot without a root volume: %v", err)
	}
}

func TestRetriesThrottlingWithBackoff(t *testing.T) {
	c, f, sleeps := newTestClient(t)
	f.fail["DescribeRegions"] = []int{503, 503}
	f.errCode["DescribeRegions"] = "RequestLimitExceeded"
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe should succeed after retries: %v", err)
	}
	n := 0
	for _, call := range f.calls {
		if call.Get("Action") == "DescribeRegions" {
			n++
		}
	}
	if n != 3 || len(*sleeps) != 2 {
		t.Fatalf("calls=%d sleeps=%v", n, *sleeps)
	}
	if (*sleeps)[1] < (*sleeps)[0] {
		t.Errorf("backoff did not grow: %v", *sleeps)
	}
}

func TestRetriesGiveUpAndClassify(t *testing.T) {
	c, f, sleeps := newTestClient(t)
	f.fail["DescribeRegions"] = []int{503, 503, 503, 503, 503}
	f.errCode["DescribeRegions"] = "RequestLimitExceeded"
	err := c.Probe(context.Background())
	if !cloudapi.IsKind(err, cloudapi.KindThrottled) || len(*sleeps) != 3 {
		t.Fatalf("err=%v sleeps=%d", err, len(*sleeps))
	}
}

func TestErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		kind   cloudapi.Kind
	}{
		{400, "InvalidInstanceID.NotFound", cloudapi.KindNotFound},
		{400, "InstanceLimitExceeded", cloudapi.KindCapacity},
		{500, "InsufficientInstanceCapacity", cloudapi.KindCapacity},
		{403, "UnauthorizedOperation", cloudapi.KindAuth},
		{401, "AuthFailure", cloudapi.KindAuth},
		{400, "IdempotentParameterMismatch", cloudapi.KindConflict},
		{400, "InvalidParameterValue", cloudapi.KindInvalid},
		{503, "ServiceUnavailable", cloudapi.KindServer},
	} {
		e := classify(tc.status, []byte(fmt.Sprintf(`<Response><Errors><Error><Code>%s</Code><Message>m</Message></Error></Errors></Response>`, tc.code)))
		if e.Kind != tc.kind {
			t.Errorf("%d %s: kind %d, want %d", tc.status, tc.code, e.Kind, tc.kind)
		}
	}
}

func TestBadSignatureIsAuthError(t *testing.T) {
	c, f, _ := newTestClient(t)
	f.secret = "different-secret"
	err := c.Probe(context.Background())
	if !cloudapi.IsKind(err, cloudapi.KindAuth) {
		t.Fatalf("err = %v", err)
	}
}

func TestNewValidates(t *testing.T) {
	if _, err := New(Config{Creds: staticAWS{}}); err == nil {
		t.Error("region must be required")
	}
	if _, err := New(Config{Region: "x"}); err == nil {
		t.Error("credentials must be required")
	}
}

func TestResolveImageErrors(t *testing.T) {
	c, _, _ := newTestClient(t)
	if _, _, err := c.resolveImage(context.Background(), cloudapi.ImageRef{}); !cloudapi.IsKind(err, cloudapi.KindInvalid) {
		t.Fatalf("empty image ref: %v", err)
	}
}
