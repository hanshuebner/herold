/**
 * Dashboard state class.
 *
 * Aggregates data from five parallel fetches:
 *   GET /api/v1/queue/stats             -> {counts: {...}} queue counts by state
 *   GET /api/v1/audit                   -> {items:[...], next} recent audit log entries (limit=10)
 *   GET /api/v1/domains                 -> {items:[...], next} local domain list
 *   GET /api/v1/admin/clientlog/stats   -> client-log counters (REQ-ADM-233)
 *   GET /api/v1/server/status           -> push transport configured status (re #200)
 *   GET /api/v1/spam/status             -> spam classification status (Wave 4.1, re #301)
 *
 * The queue-stats, audit and domains endpoints each wrap their payload in
 * an envelope object (see handleQueueStats/handleAuditLog/handleListDomains
 * in internal/protoadmin) rather than returning the bare shape the card
 * renders; each loader below unwraps the matching field (re #215).
 *
 * Uses Promise.allSettled so partial failures show degraded cards rather
 * than nuking the entire page.
 *
 * Refresh on window 'focus' is wired by the DashboardView via a $effect.
 */

import { apiGet } from '../api/client';
import type { ClientlogStats } from '../clientlog/clientlog.svelte';
import { t } from '../i18n/i18n.svelte';

// Read-only push-transport configuration status (re #200). The FCM
// service-account credential and the VAPID private key are system
// config (system.toml, never mutated at runtime); this block reports
// only whether a reference to each is present, never the secret.
export interface PushStatus {
  webpush_configured: boolean;
  fcm_configured: boolean;
}

interface ServerStatusResponse {
  push?: PushStatus;
}

// Spam classification status (Wave 4.1, re #301). Enabled is true only
// when a spam plugin is both configured in system.toml and loaded
// (healthy) in the supervisor; Reason explains why it is off otherwise
// (internal/protoadmin/spam.go handleGetSpamStatus).
export interface SpamStatus {
  enabled: boolean;
  plugin: string;
  reason?: string;
}

export interface QueueStats {
  queued?: number;
  deferred?: number;
  delivered?: number;
  failed?: number;
  held?: number;
  [key: string]: number | undefined;
}

export interface AuditEntry {
  id: string;
  action: string;
  principal_id?: string;
  principal_email?: string;
  target_id?: string;
  detail?: string;
  created_at: string;
}

export interface Domain {
  name: string;
  created_at: string;
}

export type DashboardStatus = 'idle' | 'loading' | 'ready' | 'error';

// Reads of the spam log are audited for the audit page; recent activity
// leaves them out (REQ-ADM-332).
const RECENT_ACTIVITY_URL =
  '/api/v1/audit?limit=10&exclude_action=admin.spam_log.read&exclude_action=admin.spam_stats.read';

class DashboardState {
  status = $state<DashboardStatus>('idle');

  queueStats = $state<QueueStats | null>(null);
  queueError = $state<string | null>(null);

  auditEntries = $state<AuditEntry[]>([]);
  auditError = $state<string | null>(null);

  domains = $state<Domain[]>([]);
  domainsError = $state<string | null>(null);

  clientlogStats = $state<ClientlogStats | null>(null);
  clientlogStatsError = $state<string | null>(null);

  pushStatus = $state<PushStatus | null>(null);
  pushStatusError = $state<string | null>(null);

  spamStatus = $state<SpamStatus | null>(null);
  spamStatusError = $state<string | null>(null);

  /** Total active queue items for the summary card. */
  queueTotal = $derived(
    (this.queueStats?.queued ?? 0) +
    (this.queueStats?.deferred ?? 0) +
    (this.queueStats?.held ?? 0),
  );

  async load(): Promise<void> {
    this.status = 'loading';

    const [
      queueResult,
      auditResult,
      domainsResult,
      clientlogResult,
      serverStatusResult,
      spamStatusResult,
    ] = await Promise.allSettled([
      apiGet<{ counts: QueueStats } | QueueStats>('/api/v1/queue/stats'),
      apiGet<{ items: AuditEntry[]; next: string | null } | AuditEntry[]>(RECENT_ACTIVITY_URL),
      apiGet<{ items: Domain[]; next: string | null } | Domain[]>('/api/v1/domains'),
      apiGet<ClientlogStats>('/api/v1/admin/clientlog/stats'),
      apiGet<ServerStatusResponse>('/api/v1/server/status'),
      apiGet<SpamStatus>('/api/v1/spam/status'),
    ]);

    // Queue stats -- API returns {counts:{...}} (handleQueueStats in
    // internal/protoadmin/queue.go), not the bare per-state map.
    if (queueResult.status === 'fulfilled' && queueResult.value.ok && queueResult.value.data) {
      const raw = queueResult.value.data;
      this.queueStats = (raw as { counts?: QueueStats }).counts ?? (raw as QueueStats);
      this.queueError = null;
    } else {
      this.queueStats = null;
      this.queueError =
        queueResult.status === 'fulfilled'
          ? (queueResult.value.errorMessage ?? t('dashboard.error.queueStats'))
          : t('dashboard.error.queueStatsNetwork');
    }

    // Audit entries -- API returns the paginated envelope {items:[...], next}
    // (handleAuditLog in internal/protoadmin/server_endpoints.go), the same
    // shape as domains, not a bare array.
    if (auditResult.status === 'fulfilled' && auditResult.value.ok && auditResult.value.data) {
      const raw = auditResult.value.data;
      this.auditEntries = Array.isArray(raw) ? raw : (raw as { items: AuditEntry[] }).items ?? [];
      this.auditError = null;
    } else {
      this.auditEntries = [];
      this.auditError =
        auditResult.status === 'fulfilled'
          ? (auditResult.value.errorMessage ?? t('dashboard.error.auditLog'))
          : t('dashboard.error.auditLogNetwork');
    }

    // Domains -- API returns the paginated envelope {items:[...], next}
    // (internal/protoadmin/domains.go handleListDomains), not a bare array.
    if (domainsResult.status === 'fulfilled' && domainsResult.value.ok && domainsResult.value.data) {
      const raw = domainsResult.value.data;
      this.domains = Array.isArray(raw) ? raw : (raw as { items: Domain[] }).items ?? [];
      this.domainsError = null;
    } else {
      this.domains = [];
      this.domainsError =
        domainsResult.status === 'fulfilled'
          ? (domainsResult.value.errorMessage ?? t('dashboard.error.domains'))
          : t('dashboard.error.domainsNetwork');
    }

    // Client-log stats (REQ-ADM-233)
    if (
      clientlogResult.status === 'fulfilled' &&
      clientlogResult.value.ok &&
      clientlogResult.value.data
    ) {
      this.clientlogStats = clientlogResult.value.data;
      this.clientlogStatsError = null;
    } else {
      this.clientlogStats = null;
      this.clientlogStatsError =
        clientlogResult.status === 'fulfilled'
          ? (clientlogResult.value.errorMessage ?? t('dashboard.error.clientlogStats'))
          : t('dashboard.error.clientlogStatsNetwork');
    }

    // Push transport status (re #200)
    if (
      serverStatusResult.status === 'fulfilled' &&
      serverStatusResult.value.ok &&
      serverStatusResult.value.data
    ) {
      this.pushStatus = serverStatusResult.value.data.push ?? null;
      this.pushStatusError = null;
    } else {
      this.pushStatus = null;
      this.pushStatusError =
        serverStatusResult.status === 'fulfilled'
          ? (serverStatusResult.value.errorMessage ?? t('dashboard.error.pushStatus'))
          : t('dashboard.error.pushStatusNetwork');
    }

    // Spam classification status (Wave 4.1, re #301)
    if (
      spamStatusResult.status === 'fulfilled' &&
      spamStatusResult.value.ok &&
      spamStatusResult.value.data
    ) {
      this.spamStatus = spamStatusResult.value.data;
      this.spamStatusError = null;
    } else {
      this.spamStatus = null;
      this.spamStatusError =
        spamStatusResult.status === 'fulfilled'
          ? (spamStatusResult.value.errorMessage ?? t('dashboard.error.spamStatus'))
          : t('dashboard.error.spamStatusNetwork');
    }

    this.status = 'ready';
  }
}

export const dashboard = new DashboardState();
