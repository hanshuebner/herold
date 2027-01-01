/**
 * Principal detail state class.
 *
 * Fetches and manages state for a single principal's detail page, including
 * their profile, API keys, and OIDC links. TOTP status is inferred from the
 * `"totp_enabled"` entry in the principal's `flags` array.
 *
 * Each mutating operation returns {ok, errorMessage} so the view can surface
 * inline errors without navigating away.
 *
 * PrincipalDetail mirrors internal/protoadmin/types.go's principalDTO
 * field-for-field, exactly like PrincipalSummary in ./principals.svelte:
 * `id` is a JSON number, the email field is `canonical_email`, and `flags`
 * is an array of flag-name strings, not a bitmask (re #218). The PATCH
 * body's `flags` field is likewise a string[] -- internal/protoadmin's
 * patchPrincipalRequest declares `Flags *[]string`
 * (internal/protoadmin/principals.go), so sending a number there either
 * fails to decode or, worse, would be silently coerced and drop every
 * flag the caller did not think to resend.
 */

import { apiGet, apiPost, apiPatch, apiPut, apiDelete } from '../api/client';
import { t } from '../i18n/i18n.svelte';

export interface PrincipalDetail {
  id: number;
  canonical_email: string;
  display_name: string;
  flags: string[];
  quota_bytes: number;
  created_at: string;
}

/** One kind of thing an access reset removes from an account. */
export interface RemovedAccess {
  kind: string;
  count: number;
  names?: string[];
}

export interface APIKey {
  id: string;
  principal_id: string;
  name: string;
  scopes: string[];
  created_at: string;
  last_used_at?: string;
}

export interface OIDCLink {
  provider_id: string;
  provider_name?: string;
  subject: string;
  linked_at: string;
}

export interface TOTPStatus {
  enabled: boolean;
  provisioning_uri?: string;
}

export type DetailStatus = 'idle' | 'loading' | 'ready' | 'error';

export interface OpResult {
  ok: boolean;
  errorMessage: string | null;
}

export interface CreateAPIKeyResult extends OpResult {
  plaintext?: string;
  key?: APIKey;
}

export interface TOTPEnrollResult extends OpResult {
  provisioning_uri?: string;
}

class PrincipalDetailState {
  status = $state<DetailStatus>('idle');
  principal = $state<PrincipalDetail | null>(null);
  apiKeys = $state<APIKey[]>([]);
  oidcLinks = $state<OIDCLink[]>([]);
  errorMessage = $state<string | null>(null);

  totpEnabled = $derived(
    this.principal !== null
      ? this.principal.flags.includes('totp_enabled')
      : false,
  );

  async load(id: string): Promise<void> {
    this.status = 'loading';
    this.errorMessage = null;

    const [principalResult, keysResult, oidcResult] = await Promise.allSettled([
      apiGet<PrincipalDetail>(`/api/v1/principals/${id}`),
      apiGet<APIKey[]>(`/api/v1/principals/${id}/api-keys`),
      apiGet<OIDCLink[]>(`/api/v1/principals/${id}/oidc-links`),
    ]);

    if (principalResult.status === 'fulfilled' && principalResult.value.ok) {
      this.principal = principalResult.value.data;
    } else {
      const msg =
        principalResult.status === 'fulfilled'
          ? (principalResult.value.errorMessage ?? t('principalDetail.error.loadFailed'))
          : t('principalDetail.error.networkError');
      this.errorMessage = msg;
      this.status = 'error';
      return;
    }

    if (keysResult.status === 'fulfilled' && keysResult.value.ok && keysResult.value.data) {
      this.apiKeys = keysResult.value.data;
    } else {
      this.apiKeys = [];
    }

    if (oidcResult.status === 'fulfilled' && oidcResult.value.ok && oidcResult.value.data) {
      this.oidcLinks = oidcResult.value.data;
    } else {
      this.oidcLinks = [];
    }

    this.status = 'ready';
  }

  async updateProfile(
    id: string,
    patch: { display_name?: string; quota_bytes?: number; flags?: string[] },
  ): Promise<OpResult & { removes?: RemovedAccess[] }> {
    const result = await apiPatch<PrincipalDetail>(`/api/v1/principals/${id}`, patch);
    if (!result.ok) {
      const type = result.problem?.type;
      if (typeof type === 'string' && type.endsWith('/access_reset_required')) {
        return {
          ok: false,
          errorMessage: t('principalDetail.reset.required'),
          removes: (result.problem?.removes ?? []) as RemovedAccess[],
        };
      }
      return { ok: false, errorMessage: result.errorMessage ?? t('principalDetail.error.updateFailed') };
    }
    if (result.data) {
      this.principal = result.data;
    }
    return { ok: true, errorMessage: null };
  }

  async changePassword(id: string, payload: { current_password?: string; new_password: string }): Promise<OpResult> {
    const result = await apiPut<unknown>(`/api/v1/principals/${id}/password`, payload);
    if (!result.ok) {
      return { ok: false, errorMessage: result.errorMessage ?? t('principalDetail.error.passwordChangeFailed') };
    }
    return { ok: true, errorMessage: null };
  }

  async enrollTOTP(id: string): Promise<TOTPEnrollResult> {
    const result = await apiPost<{ provisioning_uri: string; secret?: string }>(`/api/v1/principals/${id}/totp/enroll`);
    if (!result.ok || !result.data) {
      return { ok: false, errorMessage: result.errorMessage ?? t('principalDetail.error.totpEnrollFailed') };
    }
    return { ok: true, errorMessage: null, provisioning_uri: result.data.provisioning_uri };
  }

  async confirmTOTP(id: string, code: string): Promise<OpResult> {
    const result = await apiPost<unknown>(`/api/v1/principals/${id}/totp/confirm`, { code });
    if (!result.ok) {
      return { ok: false, errorMessage: result.errorMessage ?? t('principalDetail.error.totpConfirmFailed') };
    }
    // Refresh principal to update flags.
    await this.load(id);
    return { ok: true, errorMessage: null };
  }

  async disableTOTP(id: string, current_password: string): Promise<OpResult> {
    const result = await apiDelete<unknown>(`/api/v1/principals/${id}/totp`, { current_password });
    if (!result.ok) {
      return { ok: false, errorMessage: result.errorMessage ?? t('principalDetail.error.totpDisableFailed') };
    }
    // Refresh principal to update flags.
    await this.load(id);
    return { ok: true, errorMessage: null };
  }

  async createAPIKey(id: string, payload: { label: string; scopes: string[] }): Promise<CreateAPIKeyResult> {
    const result = await apiPost<{ id: string; key: string; name: string; scopes: string[]; created_at: string }>(`/api/v1/principals/${id}/api-keys`, {
      name: payload.label,
      scopes: payload.scopes,
    });
    if (!result.ok || !result.data) {
      return { ok: false, errorMessage: result.errorMessage ?? t('principalDetail.error.keyCreationFailed') };
    }
    // Refresh keys list.
    const keysResult = await apiGet<APIKey[]>(`/api/v1/principals/${id}/api-keys`);
    if (keysResult.ok && keysResult.data) {
      this.apiKeys = keysResult.data;
    }
    return {
      ok: true,
      errorMessage: null,
      plaintext: result.data.key,
      key: {
        id: result.data.id,
        principal_id: id,
        name: result.data.name,
        scopes: result.data.scopes ?? [],
        created_at: result.data.created_at,
      },
    };
  }

  async revokeAPIKey(principalId: string, keyId: string): Promise<OpResult> {
    const result = await apiDelete<unknown>(`/api/v1/api-keys/${keyId}`);
    if (!result.ok) {
      return { ok: false, errorMessage: result.errorMessage ?? t('principalDetail.error.revokeFailed') };
    }
    this.apiKeys = this.apiKeys.filter((k) => k.id !== keyId);
    return { ok: true, errorMessage: null };
  }

  async beginOIDCLink(id: string, providerId: string): Promise<{ ok: boolean; auth_url?: string; errorMessage: string | null }> {
    const result = await apiPost<{ auth_url: string; state: string }>(`/api/v1/principals/${id}/oidc-links/begin`, { provider_id: providerId });
    if (!result.ok || !result.data) {
      return { ok: false, errorMessage: result.errorMessage ?? t('principalDetail.error.oidcLinkBeginFailed') };
    }
    return { ok: true, auth_url: result.data.auth_url, errorMessage: null };
  }

  async unlinkOIDC(id: string, provider: string): Promise<OpResult> {
    const result = await apiDelete<unknown>(`/api/v1/principals/${id}/oidc-links/${provider}`);
    if (!result.ok) {
      return { ok: false, errorMessage: result.errorMessage ?? t('principalDetail.error.unlinkFailed') };
    }
    this.oidcLinks = this.oidcLinks.filter((l) => l.provider_id !== provider);
    return { ok: true, errorMessage: null };
  }

  async deletePrincipal(id: string): Promise<OpResult> {
    const result = await apiDelete<unknown>(`/api/v1/principals/${id}`);
    if (!result.ok) {
      return { ok: false, errorMessage: result.errorMessage ?? t('principalDetail.error.deleteFailed') };
    }
    return { ok: true, errorMessage: null };
  }
}

export const principalDetail = new PrincipalDetailState();
