/**
 * Corpus for the Outlook separator-line fold (re #547).
 *
 * Besides OWA / desktop markup, Outlook writes a plain
 * `-----Ursprüngliche Nachricht-----` line (the localized "-----Original
 * Message-----") followed by a Von/Gesendet/An/Cc/Betreff header block. The
 * separator line followed by that header block folds, with everything after
 * it, in HTML and plain-text bodies. A labelled list without the separator,
 * a dashed line with other words, a separator with no header block after it,
 * and a separator inside the sender's prose stay visible.
 *
 * Android parity belongs in the #456 / #432 corpus and is not covered here.
 */
import { describe, it, expect } from 'vitest';
import { sanitizeHtml } from './sanitize';
import { splitQuotedText } from './quoted';

function render(html: string): { folds: number; visible: string; folded: string } {
  const out = sanitizeHtml(html, { loadImages: false });
  const body = out.match(/<body>([\s\S]*?)<\/body>/)?.[1] ?? '';
  const host = document.createElement('div');
  host.innerHTML = body;
  const folds = host.querySelectorAll('details.herold-quoted');
  const folded = folds[0]?.textContent ?? '';
  host.querySelectorAll('details.herold-quoted').forEach((d) => d.remove());
  return { folds: folds.length, visible: host.textContent ?? '', folded };
}

type Loc = { sep: string; rows: string[][] };
const LOCALES: Record<string, Loc> = {
  de: {
    sep: '-----Ursprüngliche Nachricht-----',
    rows: [['Von:', 'Alice Example'], ['Gesendet:', 'Montag, 12. Oktober 2026 09:15'], ['An:', 'Bob Example'], ['Cc:', 'Carol Example'], ['Betreff:', 'Zahlen']],
  },
  en: {
    sep: '-----Original Message-----',
    rows: [['From:', 'Alice Example'], ['Sent:', 'Monday, October 12, 2026 9:15 AM'], ['To:', 'Bob Example'], ['Cc:', 'Carol Example'], ['Subject:', 'Figures']],
  },
  fr: {
    sep: "-----Message d'origine-----",
    rows: [['De :', 'Alice Example'], ['Envoyé :', 'lundi 12 octobre 2026 09:15'], ['À :', 'Bob Example'], ['Objet :', 'Chiffres']],
  },
  es: {
    sep: '-----Mensaje original-----',
    rows: [['De:', 'Alice Example'], ['Enviado:', 'lunes, 12 de octubre de 2026 09:15'], ['Para:', 'Bob Example'], ['Asunto:', 'Cifras']],
  },
  nl: {
    sep: '-----Oorspronkelijk bericht-----',
    rows: [['Van:', 'Alice Example'], ['Verzonden:', 'maandag 12 oktober 2026 09:15'], ['Aan:', 'Bob Example'], ['Onderwerp:', 'Cijfers']],
  },
};

function block(l: Loc): string {
  return l.rows.map(([k, v]) => `<b>${k}</b> ${v}`).join('<br>');
}
/** Separator and header block in one paragraph, as Outlook writes them. */
const oneParagraph = (l: Loc) => `<p>${l.sep}<br>${block(l)}</p><p>ORIGINALBODY line.</p>`;
/** Separator in its own paragraph, header block in the next. */
const twoParagraphs = (l: Loc) => `<p>${l.sep}</p><p>${block(l)}</p><p>ORIGINALBODY line.</p>`;
/** Separator inside the sender's last paragraph, after a <br>. */
const afterBr = (l: Loc) => `<div>Fresh reply.<br>${l.sep}<br>${block(l)}</div><div>ORIGINALBODY line.</div>`;

const BEFORE = '<p>Fresh reply.</p>';
const wrappers: Record<string, (h: string) => string> = {
  plain: (h) => h,
  'extra wrapping div': (h) => `<div class="x">${h}</div>`,
};

describe('re #547: an Outlook separator line with a header block folds', () => {
  const shapes: Record<string, (l: Loc) => string> = {
    'one paragraph': (l) => BEFORE + oneParagraph(l),
    'two paragraphs': (l) => BEFORE + twoParagraphs(l),
    'with a rule above': (l) => BEFORE + '<hr>' + oneParagraph(l),
    'plain-text twin in <pre>': (l) =>
      `<pre>Fresh reply.\n\n${l.sep}\n${l.rows.map(([k, v]) => `${k} ${v}`).join('\n')}\n\nORIGINALBODY line.</pre>`,
  };
  for (const [loc, l] of Object.entries(LOCALES)) {
    for (const [shape, build] of Object.entries(shapes)) {
      for (const [wname, wrap] of Object.entries(wrappers)) {
        it(`HTML ${loc} ${shape} / ${wname}`, () => {
          const r = render(wrap(build(l)));
          expect(r.folds).toBe(1);
          expect(r.visible).toContain('Fresh reply.');
          expect(r.visible).not.toContain('ORIGINALBODY');
          expect(r.visible).not.toContain(l.sep);
          expect(r.folded).toContain(l.sep);
          expect(r.folded).toContain('ORIGINALBODY');
        });
      }
    }
    it(`HTML ${loc} separator after a <br> in the sender's paragraph`, () => {
      const r = render(afterBr(l));
      expect(r.folds).toBe(1);
      expect(r.visible).toBe('Fresh reply.');
      expect(r.folded).toContain('ORIGINALBODY');
    });
    it(`plain text ${loc}`, () => {
      const rows = l.rows.map(([k, v]) => `${k} ${v}`).join('\n');
      const body = `Fresh reply.\n\nBest,\nAlice\n\n${l.sep}\n${rows}\n\nORIGINALBODY line.\n> older`;
      const s = splitQuotedText(body);
      expect(s.head).toBe('Fresh reply.\n\nBest,\nAlice');
      expect(s.collapsed.startsWith(l.sep)).toBe(true);
      expect(s.collapsed).toContain('ORIGINALBODY line.');
      expect(s.collapsed).toContain('> older');
      expect(s.tail).toBe('');
    });
  }
});

describe('re #547: the separator-line rule keeps these visible', () => {
  const de = LOCALES.de!;
  const cases: Record<string, string> = {
    'dashed line with other words': `${BEFORE}<p>-----Mit freundlichen Grüßen-----<br>${block(de)}</p><p>ORIGINALBODY</p>`,
    'separator with no header block after it': `${BEFORE}<p>${de.sep}</p><p>ORIGINALBODY Hallo zusammen, das war es.</p>`,
    'separator followed by a single label': `${BEFORE}<p>${de.sep}<br><b>Von:</b> Alice</p><p>ORIGINALBODY</p>`,
    'separator inside the sender prose': `<p>In Ihrer Mail stand ${de.sep} und dann ${block(de)}</p><p>ORIGINALBODY</p>`,
    'labelled list without the separator': `${BEFORE}<hr><p>${block(de)}</p><p>ORIGINALBODY</p>`,
    'bare forward, nothing before the separator': oneParagraph(de),
  };
  for (const [name, html] of Object.entries(cases)) {
    for (const [wname, wrap] of Object.entries(wrappers)) {
      it(`HTML ${name} / ${wname}`, () => {
        const r = render(wrap(html));
        expect(r.folds).toBe(0);
        expect(r.visible).toContain('ORIGINALBODY');
      });
    }
  }
  const texts: Record<string, string> = {
    'dashed line with other words': `Hallo.\n\n-----Mit freundlichen Grüßen-----\nVon: Alice\nGesendet: heute\nAn: Bob\nBetreff: x\n\nORIGINALBODY`,
    'separator with no header block': `Hallo.\n\n${de.sep}\nDas war es.\n\nORIGINALBODY`,
    'separator inside prose': `Ihre Mail enthielt ${de.sep} und dann\nVon: Alice\nGesendet: heute\nAn: Bob\nBetreff: x\nORIGINALBODY`,
    'labelled list without the separator': `Hallo.\n\nVon: Alice\nGesendet: heute\nAn: Bob\nCc: Carol\nBetreff: x\n\nORIGINALBODY`,
    'bare forward': `${de.sep}\nVon: Alice\nGesendet: heute\nAn: Bob\nBetreff: x\n\nORIGINALBODY`,
  };
  for (const [name, body] of Object.entries(texts)) {
    it(`plain text ${name}`, () => {
      const s = splitQuotedText(body);
      expect(s.collapsed).toBe('');
      expect(s.head).toBe(body);
    });
  }
});
