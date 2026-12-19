// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useMemo, useRef, useState } from 'react';
import { api } from '../api';
import { useApp } from '../state';
import { applyImageMinimums, buildCreateBody, OEM_SCRIPT_MAX, validateCreate, type CreateForm } from '../lib/create';
import { defaultImageId, isPublicCloud, pickableImages, suggestName, WINDOWS_ON_CLOUD_NOTE } from '../lib/images';
import Icon from '../components/Icon';
import Overlay from '../components/Overlay';
import { ImageOption } from '../components/ImageCard';
import { Segmented } from '../components/kit';
import type { Machine } from '../types';

type OsFilter = 'all' | 'linux' | 'windows';

const LAST_IMAGE_KEY = 'kryton-last-image';
function readLastImage(): string {
  try {
    return localStorage.getItem(LAST_IMAGE_KEY) || '';
  } catch {
    return '';
  }
}

/** Sizes offered as one-click presets; Windows guests need clearly more than Linux ones. */
const PRESETS: Record<'linux' | 'windows', { label: string; cpu: number; memory: number; disk: number }[]> = {
  linux: [
    { label: 'Small', cpu: 1, memory: 1024, disk: 10 },
    { label: 'Medium', cpu: 2, memory: 2048, disk: 20 },
    { label: 'Large', cpu: 4, memory: 8192, disk: 60 },
  ],
  windows: [
    { label: 'Small', cpu: 2, memory: 4096, disk: 40 },
    { label: 'Medium', cpu: 4, memory: 8192, disk: 64 },
    { label: 'Large', cpu: 8, memory: 16384, disk: 128 },
  ],
};

export default function CreateMachine() {
  const app = useApp();
  const provider = app.caps?.provider;
  const { items, anyReady } = useMemo(() => pickableImages(app.images, provider), [app.images, provider]);
  const hasLinux = items.some((i) => i.os === 'linux');
  const hasWindows = items.some((i) => i.os !== 'linux');
  const remembered = readLastImage();
  const initialImage =
    app.createFor?.imageId && items.some((i) => i.id === app.createFor?.imageId)
      ? app.createFor.imageId
      : remembered && items.some((i) => i.id === remembered && (i.ready || !anyReady))
        ? remembered
        : defaultImageId(app.images, provider);
  const initialImg = items.find((i) => i.id === initialImage);
  const [os, setOs] = useState<OsFilter>('all');
  const [query, setQuery] = useState('');
  const takenNames = useMemo(() => app.machines.map((m) => m.spec.name), [app.machines]);
  // Until the operator types a name, it follows the chosen template.
  const nameEdited = useRef(false);
  const sizeEdited = useRef(false);
  const [form, setForm] = useState<CreateForm>(() =>
    applyImageMinimums(
      {
        name: suggestName(initialImg, takenNames),
        project: app.project,
        image: initialImage,
        cpu: 2,
        memory: 2048,
        disk: 20,
        storageClass: '',
        ttl: isPublicCloud(provider) ? 60 : 0,
        network: '',
        linuxUsername: '',
        linuxSSHKeys: '',
        dockur: { username: 'Docker', password: '' },
      },
      initialImg,
    ),
  );
  const [error, setError] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const img = items.find((i) => i.id === form.image);
  const needle = query.trim().toLowerCase();
  const visible = items
    .filter((i) => os === 'all' || (os === 'linux' ? i.os === 'linux' : i.os !== 'linux'))
    .filter((i) => !needle || `${i.name} ${i.id} ${i.version}`.toLowerCase().includes(needle));
  const family = img && img.os !== 'linux' ? 'windows' : 'linux';
  const nameTaken = form.name.trim() !== '' && takenNames.includes(form.name.trim());
  const applyPreset = (p: { cpu: number; memory: number; disk: number }) => {
    sizeEdited.current = true;
    setForm((f) => ({ ...f, cpu: p.cpu, memory: p.memory, disk: Math.max(p.disk, img?.defaultDiskGiB || 0) }));
  };
  const storageClasses = (app.storage?.storageClasses || []).filter((c) => c.backend !== 'local-path');
  const activeSC = app.storage?.config?.storageClass || '';

  const set = <K extends keyof CreateForm>(k: K, v: CreateForm[K]) => {
    setForm((f) => ({ ...f, [k]: v }));
    if (error) setError('');
  };
  const setDockur = (k: string, v: string | boolean) => setForm((f) => ({ ...f, dockur: { ...f.dockur, [k]: v } }));
  const loadScript = async (file?: File) => {
    if (!file) return;
    if (file.size > OEM_SCRIPT_MAX) return setError('The install script is larger than 64 KiB.');
    setDockur('oemScript', await file.text());
    if (error) setError('');
  };
  const selectImage = (id: string) => {
    const next = items.find((i) => i.id === id);
    if (next && !next.ready && anyReady) return;
    setForm((f) => {
      const win = next && next.os !== 'linux';
      // Windows guests need more than the Linux defaults; follow the template until the operator picks a size.
      const size = win && !sizeEdited.current ? { cpu: PRESETS.windows[0].cpu, memory: PRESETS.windows[0].memory } : {};
      return applyImageMinimums({ ...f, ...size, image: id, name: nameEdited.current ? f.name : suggestName(next, takenNames) }, next);
    });
  };

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const problem = validateCreate(form, img, provider);
    if (problem) {
      setError(problem);
      return;
    }
    setSubmitting(true);
    try {
      const m = await api<Machine>('/api/v1/machines', { method: 'POST', body: JSON.stringify(buildCreateBody(form, img, provider)) });
      try {
        localStorage.setItem(LAST_IMAGE_KEY, form.image);
      } catch {
        /* private mode: nothing to remember */
      }
      app.toast(`${m.spec.name} is being provisioned`);
      app.closeCreate();
      if (m.generatedPassword) {
        // Shown once: the API never returns it again. Not awaited, so navigation continues behind the dialog.
        void app.confirm({
          title: `Save the password for ${m.spec.name}`,
          message: `No password was set, so Kryton generated one for ${m.spec.dockur?.username || m.rdpUsername || 'Docker'}.`,
          secret: { label: 'Generated password', value: m.generatedPassword },
          confirmLabel: 'I have saved it',
        });
      }
      if (form.project !== app.project) app.setProject(form.project);
      else await app.refreshProject();
      await app.loadJobs();
      app.openDetail(m.id);
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Overlay kind="sheet" label="Create machine" onClose={app.closeCreate}>
      <form className="create-form" onSubmit={submit} noValidate>
        <p className="eyebrow">New machine · {provider}</p>
        <h2>Create a machine</h2>
        <p className="sheet-lede">Kryton provisions it through {provider || 'the configured provider'} and keeps the API contract the same everywhere.</p>

        <div className="create-section">
          <div className="create-section-head">
            <h3>Operating system</h3>
            {hasLinux && hasWindows && (
              <Segmented<OsFilter>
                label="OS filter"
                value={os}
                onChange={setOs}
                options={[
                  { value: 'all', label: 'All' },
                  { value: 'linux', label: 'Linux' },
                  { value: 'windows', label: 'Windows' },
                ]}
              />
            )}
          </div>
          {items.length > 6 && (
            <div className="search-field create-search">
              <Icon name="search" size={14} />
              <input
                className="input-field"
                type="search"
                name="os-search"
                placeholder="Search templates (ubuntu, tiny11, server 2022…)"
                aria-label="Search operating system templates"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>
          )}
          {visible.length ? (
            <div className="image-picker" role="radiogroup" aria-label="Operating system image">
              {visible.map((i) => (
                <ImageOption key={i.id} img={i} selected={i.id === form.image} disabled={!i.ready && anyReady} provider={provider} onSelect={selectImage} />
              ))}
            </div>
          ) : (
            <p className="muted">{items.length ? `No template matches “${query}”.` : `No images are available for ${provider}.`}</p>
          )}
          {isPublicCloud(provider) && <p className="muted">{WINDOWS_ON_CLOUD_NOTE}</p>}
          {!anyReady && (
            <p className="hint-warn">
              No image is ready on this host yet.{' '}
              {provider === 'libvirt' ? (
                <>
                  Fetch one first, e.g. <code>kryton-image fetch -image ubuntu-24.04 -sha256 …</code>.
                </>
              ) : provider === 'kubevirt' ? (
                'Build a golden image or run scripts/bootstrap-kubevirt-images.sh.'
              ) : (
                'Prepare an image before deploying.'
              )}
            </p>
          )}
        </div>

        <div className="create-section">
          <h3>Machine</h3>
          {family === 'windows' && (
            <p className="create-notice" role="note">
              <strong>Windows takes a while the first time.</strong> Expect roughly 20 to 40 minutes while the installer runs
              {img?.availability === 'on-demand' ? ' and the ISO downloads' : ''}; later starts take a minute or two. Progress streams under Jobs.
            </p>
          )}
          <div className="preset-row" role="group" aria-label="Size presets">
            <span className="muted">Size</span>
            {PRESETS[family].map((p) => {
              const on = form.cpu === p.cpu && form.memory === p.memory;
              return (
                <button key={p.label} type="button" className={`chip-btn${on ? ' on' : ''}`} aria-pressed={on} onClick={() => applyPreset(p)}>
                  {p.label}
                  <small>
                    {p.cpu} vCPU · {p.memory / 1024} GiB
                  </small>
                </button>
              );
            })}
          </div>
          <div className="form-grid">
            <label className="field wide">
              <span>Name</span>
              <input className="input-field" name="name" value={form.name} onChange={(e) => {
                  nameEdited.current = true;
                  set('name', e.target.value);
                }} required autoComplete="off" data-autofocus aria-invalid={nameTaken || undefined} aria-describedby={nameTaken ? 'name-taken' : undefined} />
              {nameTaken && (
                <span className="field-warn" id="name-taken">
                  A machine named {form.name.trim()} already exists in this project. Pick another name or Kryton will refuse it.
                </span>
              )}
            </label>
            {app.projects.length > 1 && (
              <label className="field">
                <span>Project</span>
                <select className="input-field" name="project" value={form.project} onChange={(e) => set('project', e.target.value)}>
                  {app.projects.map((p) => (
                    <option key={p}>{p}</option>
                  ))}
                </select>
              </label>
            )}
            <label className="field">
              <span>vCPU</span>
              <input className="input-field" name="cpu" type="number" min={1} max={256} value={form.cpu} onChange={(e) => {
                  sizeEdited.current = true;
                  set('cpu', Number(e.target.value));
                }} />
            </label>
            <label className="field">
              <span>Memory (MiB)</span>
              <input className="input-field" name="memory" type="number" min={512} step={512} value={form.memory} onChange={(e) => {
                  sizeEdited.current = true;
                  set('memory', Number(e.target.value));
                }} />
            </label>
            <label className="field">
              <span>Boot disk (GiB)</span>
              <input className="input-field" name="disk" type="number" min={1} value={form.disk} onChange={(e) => set('disk', Number(e.target.value))} />
            </label>
            {app.caps?.ttl && (
              <label className="field">
                <span>
                  TTL (minutes) <em>{isPublicCloud(provider) ? 'required' : '0 = keep'}</em>
                </span>
                <input className="input-field" name="ttl" type="number" min={isPublicCloud(provider) ? 1 : 0} value={form.ttl} onChange={(e) => set('ttl', Number(e.target.value))} />
              </label>
            )}
            {storageClasses.length > 0 && (
              <label className="field">
                <span>
                  Storage class <em>optional</em>
                </span>
                <select className="input-field" name="storageClass" value={form.storageClass} onChange={(e) => set('storageClass', e.target.value)}>
                  <option value="">{activeSC ? `Default (${activeSC})` : 'Default'}</option>
                  {storageClasses.map((c) => (
                    <option key={c.name} value={c.name}>
                      {[c.name, c.backend, c.snapshotCapable ? 'snapshots' : ''].filter(Boolean).join(' · ')}
                    </option>
                  ))}
                </select>
              </label>
            )}
            {app.caps?.networks && (
              <label className="field wide">
                <span>
                  Network <em>optional</em>
                </span>
                <input
                  className="input-field"
                  name="network"
                  value={form.network}
                  placeholder={provider === 'kubevirt' ? 'namespace/network-attachment-definition' : 'Provider default'}
                  onChange={(e) => set('network', e.target.value)}
                />
              </label>
            )}
          </div>
        </div>

        {img?.os === 'linux' && (
          <div className="create-section">
            <h3>Linux access</h3>
            <p className="muted">Password login is disabled. Add a public key to SSH in once the guest has an IP.</p>
            <div className="form-grid">
              <label className="field">
                <span>
                  Username <em>default {img.defaultUser || 'image user'}</em>
                </span>
                <input
                  className="input-field"
                  name="linuxUsername"
                  value={form.linuxUsername}
                  placeholder={img.defaultUser || ''}
                  onChange={(e) => set('linuxUsername', e.target.value)}
                  autoComplete="off"
                />
              </label>
              <label className="field wide">
                <span>SSH public keys · one per line</span>
                <textarea
                  className="input-field"
                  name="sshAuthorizedKeys"
                  rows={3}
                  value={form.linuxSSHKeys}
                  placeholder="ssh-ed25519 AAAA… you@laptop"
                  onChange={(e) => set('linuxSSHKeys', e.target.value)}
                />
              </label>
            </div>
          </div>
        )}

        {provider === 'dockur' && (
          <details className="create-section create-advanced">
            <summary>
              <h3>dockur options</h3>
              <span className="muted">Password is generated if left empty</span>
            </summary>
            <div className="form-grid">
              {(
                [
                  ['username', 'Username'],
                  ['hostname', 'Hostname'],
                  ['language', 'Language'],
                  ['region', 'Region'],
                  ['keyboard', 'Keyboard'],
                  ['edition', 'Edition'],
                  ['domain', 'Domain'],
                  ['domainOu', 'Domain OU'],
                ] as const
              ).map(([k, label]) => (
                <label key={k} className="field">
                  <span>{label}</span>
                  <input className="input-field" name={`dockur-${k}`} value={String(form.dockur[k] || '')} onChange={(e) => setDockur(k, e.target.value)} />
                </label>
              ))}
              <label className="field">
                <span>Password</span>
                <input
                  className="input-field"
                  name="dockur-password"
                  type="password"
                  value={form.dockur.password || ''}
                  autoComplete="new-password"
                  aria-describedby="dockur-password-help"
                  placeholder="Generated"
                  onChange={(e) => setDockur('password', e.target.value)}
                />
                <span id="dockur-password-help" className="muted">
                  Optional. Leave empty and Kryton generates a strong one and shows it once after create.
                </span>
              </label>
              <label className="field">
                <span>Extra disks (GiB)</span>
                <input className="input-field" name="dockur-extraDisks" value={form.dockur.extraDisks || ''} placeholder="32,64" onChange={(e) => setDockur('extraDisks', e.target.value)} />
              </label>
              {(
                [
                  ['productKey', 'Product key'],
                  ['command', 'Post-install command'],
                  ['customIso', 'Custom ISO URL or path'],
                ] as const
              ).map(([k, label]) => (
                <label key={k} className="field wide">
                  <span>{label}</span>
                  <input className="input-field" name={`dockur-${k}`} value={String(form.dockur[k] || '')} onChange={(e) => setDockur(k, e.target.value)} />
                </label>
              ))}
              <label className="field">
                <span>
                  RDP port <em>optional</em>
                </span>
                <input className="input-field" name="dockur-rdpPort" inputMode="numeric" value={form.dockur.rdpPort || ''} placeholder="Automatic" onChange={(e) => setDockur('rdpPort', e.target.value)} />
              </label>
              <label className="field">
                <span>
                  Console port <em>optional</em>
                </span>
                <input className="input-field" name="dockur-consolePort" inputMode="numeric" value={form.dockur.consolePort || ''} placeholder="Automatic" onChange={(e) => setDockur('consolePort', e.target.value)} />
              </label>
              <label className="field wide">
                <span>
                  Install script <em>install.bat, runs once at first boot</em>
                </span>
                <textarea
                  className="input-field"
                  name="dockur-oemScript"
                  rows={4}
                  value={form.dockur.oemScript || ''}
                  placeholder={'@echo off\r\nREM runs as the last step of the first install'}
                  onChange={(e) => setDockur('oemScript', e.target.value)}
                />
                <input type="file" name="dockur-oemScriptFile" accept=".bat,.cmd,.txt" aria-label="Load the install script from a file" onChange={(e) => loadScript(e.target.files?.[0])} />
              </label>
              <label className="wide">
                <input type="checkbox" name="dockur-shared" checked={!!form.dockur.shared || !!form.dockur.jobAgent} disabled={!!form.dockur.jobAgent} onChange={(e) => setDockur('shared', e.target.checked)} /> Shared folder (host-managed, drive Z: in the guest)
              </label>
              <label className="wide">
                <input type="checkbox" name="dockur-jobAgent" checked={!!form.dockur.jobAgent} onChange={(e) => setDockur('jobAgent', e.target.checked)} /> Job agent: run commands in the guest from Kryton (includes the shared folder)
              </label>
              <label className="wide">
                <input type="checkbox" name="dockur-publicBind" checked={!!form.dockur.publicBind} aria-describedby="publicbind-warn" onChange={(e) => setDockur('publicBind', e.target.checked)} /> Expose on all network interfaces
              </label>
              {form.dockur.publicBind && (
                <p id="publicbind-warn" className="hint-warn inline wide" role="note">
                  This publishes RDP and the web viewer on 0.0.0.0, so anyone who can reach the host can try to sign in. Leave it off to keep them on the host's loopback.
                </p>
              )}
              <label className="wide">
                <input type="checkbox" checked={!!form.dockur.audio} onChange={(e) => setDockur('audio', e.target.checked)} /> Web viewer audio
              </label>
              <label className="wide">
                <input type="checkbox" checked={!!form.dockur.secureBoot} onChange={(e) => setDockur('secureBoot', e.target.checked)} /> Secure boot + TPM
              </label>
              <label className="wide">
                <input type="checkbox" checked={!!form.dockur.noAutologin} onChange={(e) => setDockur('noAutologin', e.target.checked)} /> Require the login screen
              </label>
            </div>
          </details>
        )}

        {error && (
          <p className="login-error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-footer">
          <button type="button" className="btn-secondary" onClick={app.closeCreate}>
            Cancel
          </button>
          <button type="submit" className="primary" disabled={submitting || !app.canOperate || !img?.ready}>
            {submitting ? 'Creating…' : 'Create machine'}
          </button>
        </div>
      </form>
    </Overlay>
  );
}
