// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package dockur

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zyvorai/kryton/internal/model"
	"github.com/zyvorai/kryton/internal/provider"
)

// blockingRunner wraps fakeDocker: the compose subcommand named by block
// stays in flight until release is closed, like a slow image pull or a
// graceful Windows shutdown that outlasts the API request.
type blockingRunner struct {
	f       *fakeDocker
	block   string
	err     error // returned by the blocked command once released
	started chan struct{}
	release chan struct{}
	calls   atomic.Int32
	killed  atomic.Bool // the blocked command saw its context cancelled
	once    sync.Once
}

func newBlockingRunner(f *fakeDocker, block string) *blockingRunner {
	return &blockingRunner{f: f, block: block, started: make(chan struct{}), release: make(chan struct{})}
}

func (b *blockingRunner) run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if !slices.Contains(args, b.block) {
		return b.f.run(ctx, dir, name, args...)
	}
	b.calls.Add(1)
	b.once.Do(func() { close(b.started) })
	select {
	case <-b.release:
		return nil, b.err
	case <-ctx.Done():
		b.killed.Store(true)
		return nil, errors.New("signal: killed")
	}
}

func providerWithRunner(t *testing.T, f *fakeDocker, run Runner) *Provider {
	t.Helper()
	p, err := New(Config{
		DataDir: t.TempDir(), PublicHost: "lab.example",
		Hooks: Hooks{
			Run: run, Dial: f.dial, KVMCheck: func() error { return nil },
			PortFree:  func(_ string, port int) bool { return !f.busy[port] },
			PollEvery: 5 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func machineState(t *testing.T, p *Provider, project, id string) model.Machine {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	m, ok := p.machines[project][id]
	if !ok {
		t.Fatalf("machine %s missing", id)
	}
	return m
}

func firstMachineID(p *Provider) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, m := range p.machines["default"] {
		return m.ID
	}
	return ""
}

func TestCreateKeepsPullingWhenRequestIsCancelled(t *testing.T) {
	f := &fakeDocker{busy: map[int]bool{}}
	f.running.Store(true)
	br := newBlockingRunner(f, "up")
	p := providerWithRunner(t, f, br.run)

	ctx, cancel := context.WithCancel(context.Background())
	type result struct {
		m   *model.Machine
		err error
	}
	done := make(chan result, 1)
	go func() {
		m, err := p.Create(ctx, "default", testSpec("slow", nil))
		done <- result{m, err}
	}()
	<-br.started
	// While the pull runs the machine is already visible and other API calls
	// are not blocked behind it.
	id := firstMachineID(p)
	if id == "" {
		t.Fatal("machine not registered during the pull")
	}
	if got, err := p.Get(context.Background(), "default", id); err != nil || got.State != model.StateProvisioning || !strings.Contains(got.Message, "Pulling") {
		t.Fatalf("during pull: %+v %v", got, err)
	}
	cancel() // client timeout / disconnect
	time.Sleep(30 * time.Millisecond)
	if br.killed.Load() {
		t.Fatal("cancelling the request killed the in-flight compose up")
	}
	close(br.release)
	r := <-done
	if r.err != nil || r.m == nil || r.m.GeneratedPassword == "" {
		t.Fatalf("create after release: %+v %v", r.m, r.err)
	}
	m := machineState(t, p, "default", id)
	if m.State != model.StateProvisioning || m.ProgressPercent == nil || *m.ProgressPercent != 10 {
		t.Fatalf("state after pull: %+v", m)
	}
}

func TestCreateFailureAfterClientLeftIsRecorded(t *testing.T) {
	f := &fakeDocker{busy: map[int]bool{}}
	br := newBlockingRunner(f, "up")
	br.err = errors.New("pull access denied")
	p := providerWithRunner(t, f, br.run)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := p.Create(ctx, "default", testSpec("bad", nil)); done <- err }()
	<-br.started
	cancel()
	close(br.release)
	if err := <-done; err == nil {
		t.Fatal("expected the compose error")
	}
	m := machineState(t, p, "default", firstMachineID(p))
	if m.State != model.StateFailed || !strings.Contains(m.Message, "pull access denied") {
		t.Fatalf("failed create must stay visible with its reason: %+v", m)
	}
	// A client that is still there gets the old behaviour: rolled back.
	f2 := &fakeDocker{busy: map[int]bool{}, upErr: errors.New("boom")}
	p2 := providerWithRunner(t, f2, f2.run)
	if _, err := p2.Create(context.Background(), "default", testSpec("x", nil)); err == nil || firstMachineID(p2) != "" {
		t.Fatalf("waiting client: err=%v id=%q", err, firstMachineID(p2))
	}
}

func TestStopSurvivesCancelledRequestAndRecordsResult(t *testing.T) {
	f := &fakeDocker{busy: map[int]bool{}}
	f.running.Store(true)
	br := newBlockingRunner(f, "stop")
	p := providerWithRunner(t, f, br.run)
	m := mustCreate(t, p, "w", nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := p.Stop(ctx, m.Project, m.ID); done <- err }()
	<-br.started
	if got := machineState(t, p, m.Project, m.ID); got.State != model.StateStopping {
		t.Fatalf("state during stop = %s", got.State)
	}
	cancel()
	time.Sleep(30 * time.Millisecond)
	if br.killed.Load() {
		t.Fatal("cancelling the request killed the in-flight compose stop")
	}
	close(br.release)
	if err := <-done; err != nil {
		t.Fatalf("stop: %v", err)
	}
	if got := machineState(t, p, m.Project, m.ID); got.State != model.StateStopped {
		t.Fatalf("state after stop = %s (%s)", got.State, got.Message)
	}
}

func TestStopIsIdempotentAndJoinsInFlight(t *testing.T) {
	f := &fakeDocker{busy: map[int]bool{}}
	f.running.Store(true)
	br := newBlockingRunner(f, "stop")
	p := providerWithRunner(t, f, br.run)
	m := mustCreate(t, p, "w", nil)

	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.Stop(context.Background(), m.Project, m.ID)
			errs <- err
		}()
		if i == 0 {
			<-br.started
		}
	}
	// Starting while a stop is in flight is a conflict, not a second compose call.
	if _, err := p.Start(context.Background(), m.Project, m.ID); !errors.Is(err, errBusy) {
		t.Fatalf("start during stop: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	close(br.release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("stop: %v", err)
		}
	}
	if n := br.calls.Load(); n != 1 {
		t.Fatalf("compose stop ran %d times, want 1", n)
	}
	// Stopping an already stopped machine succeeds.
	if got, err := p.Stop(context.Background(), m.Project, m.ID); err != nil || got.State != model.StateStopped {
		t.Fatalf("second stop: %+v %v", got, err)
	}
}

func TestStopErrorConvergesFromContainerStatus(t *testing.T) {
	// compose stop reports an error but the container is down: stopped.
	f := &fakeDocker{busy: map[int]bool{}}
	br := newBlockingRunner(f, "stop")
	br.err = errors.New("context deadline exceeded")
	close(br.release)
	p := providerWithRunner(t, f, br.run)
	f.running.Store(true)
	m := mustCreate(t, p, "w", nil)
	f.running.Store(false)
	if got, err := p.Stop(context.Background(), m.Project, m.ID); err != nil || got.State != model.StateStopped {
		t.Fatalf("stop with down container: %+v %v", got, err)
	}

	// Error and the container is still Up: failed, but Get reconciles once
	// the container's real status is known (never left failed while Up).
	f.running.Store(true)
	if _, err := p.Start(context.Background(), m.Project, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Stop(context.Background(), m.Project, m.ID); err == nil {
		t.Fatal("stop with a container that is still up must report the error")
	}
	if got := machineState(t, p, m.Project, m.ID); got.State != model.StateFailed {
		t.Fatalf("state = %s, want failed", got.State)
	}
	got, err := p.Get(context.Background(), m.Project, m.ID)
	if err != nil || got.State != model.StateStarting {
		t.Fatalf("reconcile with container up: %+v %v", got, err)
	}
	// Container really gone: reconcile reports stopped, not failed.
	p.setState(m.Project, m.ID, func(x *model.Machine) { x.State = model.StateFailed })
	f.running.Store(false)
	if got, _ := p.Get(context.Background(), m.Project, m.ID); got.State != model.StateStopped {
		t.Fatalf("reconcile with container down: %s", got.State)
	}
}

func TestDeleteDoesNotBlockOnRequestAndJoinsRetries(t *testing.T) {
	f := &fakeDocker{busy: map[int]bool{}}
	f.running.Store(true)
	br := newBlockingRunner(f, "down")
	p := providerWithRunner(t, f, br.run)
	m := mustCreate(t, p, "w", nil)

	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { first <- p.Delete(ctx, m.Project, m.ID) }()
	<-br.started
	cancel()
	second := make(chan error, 1)
	go func() { second <- p.Delete(context.Background(), m.Project, m.ID) }()
	time.Sleep(30 * time.Millisecond)
	if br.killed.Load() {
		t.Fatal("cancelled request killed compose down")
	}
	close(br.release)
	if err := <-first; err != nil {
		t.Fatalf("first delete: %v", err)
	}
	if err := <-second; err != nil {
		t.Fatalf("retried delete: %v", err)
	}
	if n := br.calls.Load(); n != 1 {
		t.Fatalf("compose down ran %d times", n)
	}
	if _, err := p.Get(context.Background(), m.Project, m.ID); err == nil {
		t.Fatal("machine still present")
	}
}

func TestRestartJoinsAndSurvivesStopError(t *testing.T) {
	f := &fakeDocker{busy: map[int]bool{}}
	br := newBlockingRunner(f, "stop")
	br.err = errors.New("context deadline exceeded")
	close(br.release)
	p := providerWithRunner(t, f, br.run)
	f.running.Store(true)
	m := mustCreate(t, p, "w", nil)
	f.running.Store(false) // guest is down despite the stop error
	got, _, err := p.Restart(context.Background(), m.Project, m.ID, providerRestart(false))
	if err != nil || got.State != model.StateStarting {
		t.Fatalf("restart: %+v %v", got, err)
	}
	if !f.hasCall(" start") {
		t.Fatal("restart did not start the guest")
	}
}

func TestInstallProgressIsMonotonic(t *testing.T) {
	// Log excerpts from a real Windows Server 2022 install: the tail ended on
	// firmware lines after the install had already reported 70%.
	bds := "windows-1  | BdsDxe: loading Boot0005 \"UEFI QEMU HARDDISK\" from PciRoot(0x0)\nwindows-1  | BdsDxe: starting Boot0005 \"UEFI QEMU HARDDISK\" from PciRoot(0x0)\n"
	got := parseInstallProgress(bds)
	if got.Phase != "installing" || got.Percent != 70 || strings.Contains(got.Message, "BdsDxe") {
		t.Fatalf("firmware lines: %+v", got)
	}
	// A line that parses lower never lowers the figure.
	prev := 70
	low := mergeProgress(&prev, parseInstallProgress("❯ Starting Windows...\n"))
	if low.Percent != 70 || low.Phase != "installing" {
		t.Fatalf("merge: %+v", low)
	}
	prev = 10
	if up := mergeProgress(&prev, parseInstallProgress("❯ Downloading Windows Server 2022: 80%\n")); up.Percent != 37 {
		t.Fatalf("merge up: %+v", up)
	}

	// End to end through Get: 10 -> 70 -> (firmware) stays >= 70.
	p, f := newTestProvider(t)
	f.running.Store(true)
	m := mustCreate(t, p, "w", nil)
	var last int
	for _, logs := range []string{
		"❯ Downloading Windows Server 2022: 50%\n",
		"❯ Windows started successfully, visit http://127.0.0.1:8006/\n",
		bds,
		"❯ Starting Windows for Docker\n",
		"",
	} {
		f.logs = logs
		g, err := p.Get(context.Background(), m.Project, m.ID)
		if err != nil || g.ProgressPercent == nil {
			t.Fatalf("get: %+v %v", g, err)
		}
		if *g.ProgressPercent < last {
			t.Fatalf("progress went backwards: %d -> %d on %q", last, *g.ProgressPercent, logs)
		}
		last = *g.ProgressPercent
		if strings.Contains(g.Message, "BdsDxe") {
			t.Fatalf("message echoes firmware chatter: %q", g.Message)
		}
	}
	if last != 70 {
		t.Fatalf("final progress %d, want 70", last)
	}
	// Readiness reports the same monotonic figure.
	rd, err := p.Ready(context.Background(), m.Project, m.ID)
	if err != nil || rd.Install == nil || rd.Install.Percent != 70 {
		t.Fatalf("ready install: %+v %v", rd, err)
	}
}

var errBusy = provider.ErrConflict

func providerRestart(force bool) provider.RestartOptions {
	return provider.RestartOptions{Force: force}
}
