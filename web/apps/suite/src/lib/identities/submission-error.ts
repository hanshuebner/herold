/**
 * Readable text for a refused external-submission request (re #605).
 */

import { ApiError } from '../api/client';
import { t } from '../i18n/i18n.svelte';

const PROBLEM_BASE = 'https://netzhansa.com/problems/';

export function describeSubmissionError(err: unknown): string {
  if (!(err instanceof ApiError) || err.status === 0) {
    return err instanceof Error ? err.message : String(err);
  }
  const problem = err.detail as { type?: string; detail?: string } | null;
  switch (problem?.type) {
    case `${PROBLEM_BASE}password_required`:
      return t('settings.submission.error.passwordRequired');
    case `${PROBLEM_BASE}password_required_server_changed`:
      return t('settings.submission.error.passwordServerChanged');
    case `${PROBLEM_BASE}submission_changed`:
      return t('settings.submission.error.changed');
    default: {
      const detail = problem?.detail || err.message;
      return err.status < 500
        ? t('settings.submission.error.refused', { detail })
        : detail;
    }
  }
}
