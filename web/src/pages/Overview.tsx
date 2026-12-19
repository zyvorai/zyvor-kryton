// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useMemo, useState } from 'react';
import { useApp } from '../state';
import { api } from '../api';
import { fmtMemory, healthPercent, plural } from '../lib/format';
import { Card, ListEmpty, PageHero, StatePill } from '../components/kit';
import { CapacityRing, ConnectingMark, OsGlyph, StatusStrip, fmtMem } from '../components/art';
import { allocation } from '../lib/viz';
import JobConsole from '../components/JobConsole';
import Timeline from '../components/Timeline';
import DoctorBanner from '../components/DoctorBanner';

type QuotaLimits = { maxVCPU?: number; maxMemoryMiB?: number };

// The API reports no host totals, so the rings measure against the project's quota when one is set.
// A viewer or an older server may not be allowed to read it; the rings then show allocation alone.
function useProjectLimits(project: string): QuotaLimits {
  const [limits, setLimits] = useState<QuotaLimits>({});
  useEffect(() => {
    let alive = true;
    if (!project) return;
    api<{ limits?: QuotaLimits }>(`/api/v1/quotas/${encodeURIComponent(project)}`)
      .then((q) => alive && setLimits(q?.limits || {}))
      .catch(() => alive && setLimits({}));
    return () => {
      alive = false;
    };
  }, [project]);
  return limits;
}

export default function Overview() {
  const app = useApp();
  const s = app.summary;
  const provider = app.caps?.provider || s?.provider || '';
  const running = app.jobs.filter((j) => j.state === 'running');
  const alloc = useMemo(() => allocation(app.machines), [app.machines]);
  const limits = useProjectLimits(app.project);
  const health = s ? healthPercent(s.machines, s.running) : 100;
  const title = !s
    ? 'Connecting to Kryton…'
    : s.attention
      ? `${plural(s.attention, 'workload')} ${s.attention === 1 ? 'needs' : 'need'} attention.`
      : s.machines
        ? `${plural(s.running, 'machine')} running smoothly.`
        : 'Ready for the first machine.';
  const lede = s?.machines
    ? `${s.stopped} stopped · ${s.cpu} vCPU · ${fmtMemory(s.memoryMiB)} allocated in ${app.project}.`
    : `Create a Linux or Windows machine in ${app.project || 'this project'} through the ${provider || 'configured'} provider.`;

  return (
    <div className="page">
      <PageHero
        eyebrow={`Overview · ${provider}`}
        title={title}
        lede={lede}
        tint={s?.attention ? 'amber' : undefined}
      />
      <DoctorBanner />
      {s && !s.machines && !app.machines.length && (
        <Card eyebrow="First run" title="Three steps to your first machine." className="onboarding">
          <ol className="onboarding-steps">
            <li>
              <div>
                <strong>Check the host</strong>
                <span>Settings runs the doctor against {provider || 'the provider'} and says what is missing.</span>
              </div>
              <button type="button" className="btn-secondary compact" onClick={() => app.go('settings')}>
                Open Settings
              </button>
            </li>
            <li>
              <div>
                <strong>Choose an image</strong>
                <span>Images lists what is stored here, what downloads on demand, and what needs a build first.</span>
              </div>
              <button type="button" className="btn-secondary compact" onClick={() => app.go('images')}>
                Browse images
              </button>
            </li>
            <li>
              <div>
                <strong>Create the machine</strong>
                <span>Progress streams under Jobs; the machine appears in Machines as soon as it exists.</span>
              </div>
              {app.canOperate ? (
                <button type="button" className="primary compact" onClick={() => app.openCreate()}>
                  New machine
                </button>
              ) : (
                <span className="muted">Needs an operator key</span>
              )}
            </li>
          </ol>
        </Card>
      )}
      <div className="apple-metric-band" aria-label="Estate metrics">
        <div>
          <span>machines</span>
          <b>{s?.machines ?? '—'}</b>
        </div>
        <div>
          <span>running</span>
          <b className={s && s.running ? 'tone-good' : ''}>{s?.running ?? '—'}</b>
        </div>
        <div>
          <span>vCPU allocated</span>
          <b>{s?.cpu ?? '—'}</b>
        </div>
        <div>
          <span>memory allocated</span>
          <b>{s ? fmtMemory(s.memoryMiB) : '—'}</b>
        </div>
        <div>
          <span>healthy</span>
          <b className={health < 100 ? 'tone-warn' : ''}>{s ? `${health}%` : '—'}</b>
        </div>
      </div>

      {!s && <ConnectingMark />}
      {s && app.machines.length > 0 && (
        <Card eyebrow="Estate" title="Capacity and status" lede="Allocated against the project quota when one is set." className="estate-card">
          <div className="estate">
            <CapacityRing label="vCPU" alloc={alloc.cpu} limit={limits.maxVCPU} />
            <CapacityRing label="Memory" alloc={alloc.memoryMiB} limit={limits.maxMemoryMiB} format={fmtMem} />
            <StatusStrip machines={app.machines} />
          </div>
        </Card>
      )}

      {running[0] && (
        <Card
          eyebrow="Active job"
          title={running[0].name}
          lede={running[0].message}
          actions={
            <button type="button" className="btn-secondary compact" onClick={() => app.go('jobs')}>
              All jobs
            </button>
          }
        >
          <JobConsole job={running[0]} project={app.project} />
        </Card>
      )}

      <div className="grid-2">
        <Card
          eyebrow="Machines"
          title="Recent workloads"
          actions={
            <button type="button" className="apple-text-link" onClick={() => app.go('machines')}>
              See all ›
            </button>
          }
        >
          {app.machines.length ? (
            <ul className="mini-list">
              {app.machines.slice(0, 6).map((m) => (
                <li key={m.id}>
                  <button type="button" className="mini-row" onClick={() => app.openDetail(m.id)}>
                    <OsGlyph id={m.spec.image} size={26} />
                    <span className="mini-name">
                      <strong>{m.spec.name}</strong>
                      <span>{m.spec.image}</span>
                    </span>
                    <span className="mini-ip">{m.ipAddresses?.[0] || 'No IP yet'}</span>
                    <StatePill state={m.state} />
                  </button>
                </li>
              ))}
            </ul>
          ) : (
            <ListEmpty
              art="machines"
              title="No machines yet"
              action={
                app.canOperate && (
                  <button type="button" className="btn-secondary" onClick={() => app.openCreate()}>
                    Create machine
                  </button>
                )
              }
            >
              Pick a Linux cloud image or a Windows build and Kryton provisions it through {provider}.
            </ListEmpty>
          )}
        </Card>
        <Card
          eyebrow="Activity"
          title="What just happened"
          actions={
            <button type="button" className="apple-text-link" onClick={() => app.go('activity')}>
              Open activity ›
            </button>
          }
        >
          <Timeline items={app.events.slice(0, 6)} compact />
        </Card>
      </div>

      <Card eyebrow="Integration" title="Built to be consumed." className="integration-card">
        <p>CI systems, portals and other Zyvor products drive the same stable contract this console uses.</p>
        <div className="endpoint-row">
          <code>
            <b>POST</b> /api/v1/machines
          </code>
          <code>
            <b>GET</b> /api/v1/events/stream
          </code>
          <a className="apple-text-link" href="/openapi.yaml" target="_blank" rel="noopener noreferrer">
            OpenAPI spec ›
          </a>
        </div>
      </Card>
    </div>
  );
}
