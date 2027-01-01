/**
 * Wording of the admin app (re #625): what an operator reads says
 * "account" / "Konto". "principal" is an identifier only (API paths, field
 * names, routes, CLI commands).
 *
 * Three sources of visible text are checked: the two text tables, literals
 * written directly into components and modules, and the admin manual shown
 * on the help pages.
 */
import { describe, it, expect } from 'vitest';
import { parse } from 'svelte/compiler';
import { en } from './en';
import { de } from './de';

const WORD = /principal/i;

const sources = import.meta.glob(['../../**/*.svelte', '../../**/*.ts', '!../../**/*.test.ts'], {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>;

const manual = import.meta.glob('../../../../../../docs/manual/admin/*.mdoc', {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>;

const VISIBLE_ATTRIBUTES = new Set([
  'alt',
  'aria-description',
  'aria-label',
  'aria-placeholder',
  'aria-roledescription',
  'aria-valuetext',
  'label',
  'placeholder',
  'title',
]);

/** A literal is prose when it has a space or starts with a capital "P". */
function isProse(value: string): boolean {
  return WORD.test(value) && (/\s/.test(value.trim()) || /^Principal/.test(value.trim()));
}

/** Visible texts of one file that contain the word. */
function hardCoded(path: string, source: string): string[] {
  // Parsing every source takes seconds; a file without the word has no match.
  if (!WORD.test(source)) return [];
  const component = path.endsWith('.svelte') ? source : `<script lang="ts">${source}</script>`;
  const found: string[] = [];

  function walk(node: unknown): void {
    if (Array.isArray(node)) {
      node.forEach(walk);
      return;
    }
    if (typeof node !== 'object' || node === null) return;
    const n = node as Record<string, unknown>;
    if (n.type === 'StyleSheet') return;
    if (n.type === 'Attribute') {
      const value = [n.value].flat() as Array<Record<string, unknown>>;
      for (const part of value) {
        if (part?.type !== 'Text') walk(part);
        else if (VISIBLE_ATTRIBUTES.has(String(n.name)) && WORD.test(String(part.data))) {
          found.push(String(part.data));
        }
      }
      return;
    }
    if (n.type === 'Text' && WORD.test(String(n.data))) found.push(String(n.data).trim());
    if (n.type === 'Literal' && typeof n.value === 'string' && isProse(n.value)) {
      found.push(n.value);
    }
    if (n.type === 'TemplateElement') {
      const cooked = (n.value as { cooked?: string }).cooked ?? '';
      if (isProse(cooked)) found.push(cooked);
    }
    Object.values(n).forEach(walk);
  }

  walk(parse(component, { modern: true }));
  return found;
}

/** Manual prose: code blocks, code spans, link targets and tags removed. */
function prose(mdoc: string): string[] {
  return mdoc
    .replace(/^[ \t]*```[\s\S]*?^[ \t]*```/gm, '')
    .replace(/`[^`]*`/g, '')
    .replace(/\]\([^)]*\)/g, ']')
    .replace(/\{%[\s\S]*?%\}/g, '')
    .split('\n')
    .filter((line) => WORD.test(line));
}

describe('admin app wording: account, not principal', () => {
  for (const [locale, table] of Object.entries({ en, de })) {
    it(`the ${locale} text table`, () => {
      const offending = Object.entries(table).filter(([, text]) => WORD.test(text));
      expect(offending).toEqual([]);
    });
  }

  it('the alias target choice reads "Konto" and "Externe Adresse"', () => {
    expect(de['domainDetail.alias.modePrincipal']).toBe('Konto');
    expect(de['domainDetail.alias.modeExternal']).toBe('Externe Adresse');
    expect(en['domainDetail.alias.modePrincipal']).toBe('Account');
    expect(en['domainDetail.alias.modeExternal']).toBe('External address');
  });

  it('texts written directly into components and modules', () => {
    // The text tables are checked above; their keys are identifiers.
    const files = Object.entries(sources).filter(([path]) => !/(^|\/)(en|de)\.ts$/.test(path));
    expect(files.length).toBeGreaterThan(50);
    const offending = files.flatMap(([path, source]) =>
      hardCoded(path, source).map((text) => `${path}: ${text}`),
    );
    expect(offending).toEqual([]);
    // Hang guard only: parsing takes several times longer on a loaded host.
  }, 60_000);

  it('the admin manual on the help pages', () => {
    expect(Object.keys(manual).length).toBeGreaterThan(5);
    const offending = Object.entries(manual).flatMap(([path, source]) =>
      prose(source).map((line) => `${path}: ${line.trim()}`),
    );
    expect(offending).toEqual([]);
  });
});
