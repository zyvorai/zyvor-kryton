// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { useApp } from '../state';
import { EmptyArt } from './art';

export default function DoctorBanner() {
  const { doctor, go } = useApp();
  if (!doctor || doctor.healthy) return null;
  const findings = doctor.findings || [];
  const lead = findings.find((f) => f.status === 'fail') || findings.find((f) => f.status === 'warn');
  if (!lead) return null;
  const failed = lead.status === 'fail';
  return (
    <div className={`banner ${failed ? 'banner-bad' : 'banner-warn'}`} role="status">
      {failed && <EmptyArt kind="offline" size="sm" />}
      <div>
        <p className="banner-kicker">Setup check · {lead.check}</p>
        <strong>{lead.message}</strong>
        {lead.hint && <p>{lead.hint}</p>}
      </div>
      <button type="button" className="btn-secondary compact" onClick={() => go('settings')}>
        Review
      </button>
    </div>
  );
}
