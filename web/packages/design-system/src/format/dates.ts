/**
 * The server sends a time that never happened as Go's zero value,
 * `0001-01-01T00:00:00Z`.
 */
export function isZeroDate(iso: string | null | undefined): boolean {
  return !!iso && iso.startsWith('0001-01-01T');
}

/** True for a time that is present and did happen. */
export function hasDate(iso: string | null | undefined): iso is string {
  return !!iso && !isZeroDate(iso);
}
