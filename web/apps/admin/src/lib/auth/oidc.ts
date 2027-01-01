/** Sign-in at an external OIDC provider from the admin sign-in page. */

import type { SignInOptions, SignInProvider } from '@herold/design-system/signin';
import { ADMIN_SIGNIN_FRAGMENT, noteAdminReturn } from '@herold/design-system/admin-return';
import { apiGet, apiPost } from '../api/client';

/** The offered providers; none on any failure, so the password form stays. */
export async function getSignInOptions(): Promise<SignInOptions> {
  const res = await apiGet<{ items?: SignInProvider[]; auto_redirect?: boolean }>(
    '/api/v1/auth/oidc/providers',
  );
  return {
    providers: res.data?.items ?? [],
    autoRedirect: res.data?.auto_redirect === true,
  };
}

/** Starts a sign-in that comes back to this page, and returns the provider URL. */
export async function beginAdminSignIn(providerId: string): Promise<string> {
  const res = await apiPost<{ auth_url: string }>('/api/v1/auth/oidc/begin', {
    provider_id: providerId,
    return_fragment: ADMIN_SIGNIN_FRAGMENT,
  });
  if (!res.ok || !res.data) throw new Error(res.errorMessage ?? '');
  noteAdminReturn();
  return res.data.auth_url;
}
