// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useEffect, useState } from 'react';
import { useApp } from '../state';
import { jobConsoleEmbed, jobConsoleOpen } from '../lib/console';
import { Card, ListEmpty, PageHero, Segmented, StatePill } from '../components/kit';
import JobConsole from '../components/JobConsole';
import { InstallStepper } from '../components/art';
import { isInstallJob, stepHint } from '../lib/viz';
import Icon from '../components/Icon';
import { useTicketedConsole } from '../lib/useTicketedConsole';
import type { Job } from '../types';

type JobView = 'all' | 'running' | 'failed';
const JOBS_PAGE = 10;

function jobInView(j: Job, v: JobView): boolean {
  return v === 'all' || j.state === v;
}

export default function Jobs() {
  const app = useApp();
  useEffect(() => {
    app.loadJobs();
  }, []);
  const [view, setView] = useState<JobView>('all');
  const [limit, setLimit] = useState(JOBS_PAGE);
  const running = app.jobs.filter((j) => j.state === 'running');
  const rest = app.jobs.filter((j) => j.state !== 'running');
  const ordered = [...running, ...rest].filter((j) => jobInView(j, view));
  // Every card renders a live log, so older jobs load in pages.
  const shown = ordered.slice(0, limit);
  const failed = app.jobs.filter((j) => j.state === 'failed').length;

  return (
    <div className="page">
      <PageHero
        eyebrow="Jobs"
        title="What Kryton is doing right now."
        lede="Live steps and log output for machine provisioning, image builds and storage setup."
        actions={
          <button type="button" className="btn-refresh" onClick={() => app.loadJobs()}>
            <Icon name="refresh" size={14} />
            Refresh
          </button>
        }
      />
      {app.jobsError && (
        <p className="hint-warn" role="alert">
          Could not refresh jobs: {app.jobsError}
          {app.jobs.length > 0 && ' Showing the last list received.'}
        </p>
      )}
      {!app.jobsLoaded && !app.jobs.length && <div className="skeleton skeleton-card" aria-busy="true" aria-label="Loading jobs" />}
      {app.jobs.length > 0 && (
        <div className="toolbar-pill">
          <Segmented<JobView>
            label="Job state"
            value={view}
            onChange={(v) => {
              setView(v);
              setLimit(JOBS_PAGE);
            }}
            options={[
              { value: 'all', label: 'All', count: app.jobs.length },
              { value: 'running', label: 'Running', count: running.length },
              { value: 'failed', label: 'Failed', count: failed },
            ]}
          />
        </div>
      )}
      {app.jobs.length > 0 && !ordered.length && (
        <ListEmpty art="jobs" title={view === 'running' ? 'Nothing is running' : 'No failed jobs'}>
          {view === 'running' ? 'Every job has finished. Switch to All to review their logs.' : 'Every job in the list succeeded.'}
        </ListEmpty>
      )}
      {app.jobsLoaded && !app.jobs.length && !app.jobsError && (
        <ListEmpty
          art="jobs"
          title="No jobs yet"
          action={
            app.canOperate && (
              <button type="button" className="btn-secondary" onClick={() => app.openCreate()}>
                Create machine
              </button>
            )
          }
        >
          Create a machine and its provisioning steps stream here live.
        </ListEmpty>
      )}
      <div className="stack">
        {shown.map((job) => (
          <Card
            key={job.id}
            eyebrow={`${job.kind} job`}
            title={job.name}
            lede={job.message}
            actions={<StatePill state={job.state === 'running' ? 'provisioning' : job.state} />}
          >
            {isInstallJob(job) && (
              <InstallStepper
                steps={(job.steps || []).map((s) => ({
                  label: s.label,
                  state: s.state === 'done' || s.state === 'active' || s.state === 'failed' ? s.state : 'pending',
                  hint: stepHint(s.label),
                }))}
              />
            )}
            <JobConsole job={job} project={app.project} />
            {job.state === 'running' && <JobViewer job={job} project={app.project} />}
          </Card>
        ))}
      </div>
      {ordered.length > shown.length && (
        <div className="show-more">
          <span className="muted" role="status">
            Showing {shown.length} of {ordered.length} jobs
          </span>
          <button type="button" className="btn-secondary compact" onClick={() => setLimit((n) => n + JOBS_PAGE)}>
            Show older jobs
          </button>
        </div>
      )}
    </div>
  );
}

function JobViewer({ job, project }: { job: Job; project: string }) {
  const embed = useTicketedConsole(jobConsoleEmbed(job, project)).embed;
  const open = useTicketedConsole(jobConsoleOpen(job, project)).open;
  if (!embed) return null;
  return (
    <div className="console-frame">
      <div className="console-frame-head">
        <span>Live install viewer</span>
        <a href={open || embed} target="_blank" rel="noopener noreferrer">
          Full screen
        </a>
      </div>
      <iframe src={embed} title="Install console" />
    </div>
  );
}
