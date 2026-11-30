/**
 * HTML mail sanitisation per docs/architecture/04-rendering.md.
 *
 * Layered defence:
 *   1. DOMPurify drops unsafe tags / attributes / URL schemes.
 *   2. Anchors get target="_blank" rel="noopener noreferrer", except
 *      bare in-document fragment links (href="#id") which stay
 *      same-document so they scroll within the message instead of
 *      trying to pop a new tab (issue #293).
 *   3. Images:
 *      - cid: → resolved via the per-message attachment map (blocked
 *        when no map entry exists).
 *      - data:image/<raster>: → passed through (inline raster images
 *        are common for logos / signatures; they issue no network
 *        request so they bypass nothing the external-image gate
 *        protects against). data:image/svg+xml is explicitly excluded
 *        because SVG can carry scripts and external references.
 *      - http(s): when loadImages=false → src removed, alt swapped.
 *      - http(s): when loadImages=true  → rewritten to /proxy/image (REQ-SEC-07).
 *      - Anything else → src removed.
 *      - srcset (on <img> and <source>) → every candidate resolved by the
 *        same rules above; an unresolvable candidate is dropped, and the
 *        whole attribute is removed when nothing survives, so a raw
 *        cid:/blocked URL a high-density display would otherwise pick
 *        over the resolved src never reaches the browser (issue #306).
 *   4. Output wrapped in a minimal HTML document with an inline CSP that
 *      restricts the iframe to img-src 'self' data: (the parent origin
 *      hosts the proxy, and inline-base64 images are common in mail).
 *
 * The iframe's `sandbox="allow-same-origin"` (with NO allow-scripts) is the
 * primary defence — DOMPurify and CSP are defence-in-depth.
 */

import DOMPurify from 'dompurify';

import { t } from '../i18n/i18n.svelte';
import {
  INTERNALIZE_PLACEHOLDER_PREFIX,
  isInternalizePlaceholder,
} from './internalize-placeholder';
import {
  isAttributionLine,
  OUTLOOK_SEPARATOR_LINE_RE,
  SIG_DELIM_RE,
  startsWithOutlookHeaderBlock,
} from './quoted';
import { LINKIFY_RE, isLinkable, linkHref,trimTrailingPunctuation } from './linkify';

export interface SanitizeOptions {
  /** When true, http(s) <img src> rewrites through the image proxy. */
  loadImages: boolean;
  /**
   * Map of cid (with no angle brackets, no `cid:` prefix) → resolved
   * URL. Inline images referenced by Content-ID get rewritten to the
   * matching URL when present. Resolution is unconditional: cid refs
   * point at attachments of the same email so there is no privacy leak.
   * Lookup falls back to a case-insensitive match (issue #306) since a
   * sender's `Content-ID` header and its own `cid:` HTML reference are
   * not always case-consistent.
   */
  cidMap?: Record<string, string>;
  /**
   * Server-supplied intrinsic pixel dimensions keyed by cid (no angle
   * brackets, no `cid:` prefix). When present for a resolved cid image,
   * an `aspect-ratio: W / H` declaration is appended to the img's inline
   * style so the browser can reserve the correct height before the image
   * bytes arrive (issue #47). Absent keys leave the image unchanged.
   * Lookup falls back to a case-insensitive match, same as `cidMap`.
   */
  cidDimensions?: Record<string, { width: number; height: number }>;
  /**
   * True when the server has not finished the background internalize pass
   * for this message (REQ-EXTIMG-BG-INTERNAL-40) -- i.e. `Email/get` sent
   * `InternalizePending = true` and every external <img src> was rewritten
   * to `extimg.PlaceholderDataURI`. Gates the iframe stylesheet's
   * placeholder-sizing rule (see `wrapInIframeDocument`): the rule matches
   * on a bare data-URI byte prefix, which a genuine already-internalized
   * tracking pixel can coincidentally share (issue #160), so the rule must
   * only apply while this specific message is still pending.
   */
  internalizePending?: boolean;
  /**
   * The value the host document's `document.URL` will have once this
   * output is embedded (issue #293). Only meaningful when the caller
   * embeds the result in an iframe via the `srcdoc` attribute, whose
   * document address is always the fixed string `about:srcdoc`
   * regardless of the embedding page's own URL -- relative fragment
   * hrefs (`href="#id"`) resolve against the *embedding page's*
   * address in that case, not `about:srcdoc`, so a plain `<a
   * href="#id">` would try to navigate to the embedding page's own URL
   * with the mail's fragment appended rather than scrolling in place.
   * When set, bare fragment-only anchor hrefs are rewritten to
   * `${fragmentDocumentUrl}#id` so the browser's own same-document
   * fragment-navigation check (which compares against `document.URL`)
   * matches and produces a plain in-page scroll. Left unset, fragment
   * anchors are still stripped of target/rel but the href is left bare
   * -- correct for hosts whose document address already matches its
   * own base URL (e.g. the print popup in `print-message.ts`, which
   * `document.write`s directly rather than using `srcdoc`).
   */
  fragmentDocumentUrl?: string;
}

const ALLOWED_TAGS = [
  'a', 'abbr', 'address', 'b', 'blockquote', 'br', 'caption',
  'cite', 'code', 'col', 'colgroup', 'details', 'div', 'dl', 'dt', 'dd',
  'em', 'figcaption', 'figure', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6',
  'hr', 'i', 'img', 'kbd', 'li', 'mark', 'ol', 'p', 'picture', 'pre', 'q',
  's', 'samp', 'small', 'source', 'span', 'strong', 'sub', 'summary', 'sup', 'table',
  'tbody', 'td', 'tfoot', 'th', 'thead', 'tr', 'u', 'ul', 'var',
];

const FORBID_TAGS = [
  'script', 'style', 'iframe', 'object', 'embed', 'form', 'input',
  'button', 'textarea', 'select', 'option', 'noscript', 'meta',
  'link', 'base',
];

const FORBID_ATTR = [
  'onerror', 'onload', 'onclick', 'onfocus', 'onblur',
  'onmouseover', 'onmouseout', 'onmouseenter', 'onmouseleave',
  'onkeydown', 'onkeyup', 'onsubmit', 'onchange', 'oninput',
  'formaction', 'srcdoc',
];

// Inline raster image data URIs we accept on <img src>. The trailing
// [;,] anchors the mediatype boundary so that data:image/svg+xml or a
// crafted "data:image/png-something-evil" cannot match. Matching is
// case-insensitive because MIME types are case-insensitive per RFC 2045.
const INLINE_IMAGE_DATA_URI =
  /^data:image\/(?:png|jpeg|jpg|gif|webp|bmp|x-icon|vnd\.microsoft\.icon|tiff|avif|apng|heic|heif)[;,]/i;

/** Quick check before sanitising — used to decide whether to show the banner. */
export function htmlHasExternalImages(html: string): boolean {
  return /<img\b[^>]*\bsrc\s*=\s*["']?https?:/i.test(html);
}

// Matches an <a ...> opening tag or an </a> closing tag, tolerating '>'
// inside quoted attribute values (e.g. an href with an encoded query
// string) so the tag boundary is found correctly.
const ANCHOR_TAG_RE = /<(\/?)a\b((?:[^>"']|"[^"]*"|'[^']*')*)>/gi;

/**
 * Demote every <a> nested inside another <a> to a <span> in the raw HTML
 * string, before it reaches DOMPurify's own parse (issue #252, "bulletproof
 * button" markup: LinkedIn nests a hidden `<a aria-hidden="true">` inside a
 * visible `<a aria-label="...">`).
 *
 * Nested anchors are invalid per the HTML5 content model. Left alone, the
 * browser's own HTML parser -- which DOMPurify's `RETURN_DOM_FRAGMENT` mode
 * runs on internally, and which the iframe's `srcdoc` load runs on again for
 * the final sanitized output -- implicitly closes the OUTER `<a>` the moment
 * the inner one opens. That relocates the inner `<a>` (and everything inside
 * it) out from under any ancestor `<td>`/`<table>` cell that was carrying a
 * `background-color`/`color` pair, turning it into a sibling instead of a
 * descendant. `sanitizeInlineColorPairs` then sees the caption's own lone
 * `color` declaration with no local `background-color` and strips it as an
 * apparent lone half, even though it was authored to pair against the
 * now-detached ancestor's background -- the caption ends up with no color
 * at all, sitting next to the still-filled, now-empty pill.
 *
 * Renaming the nested tag to `<span>` before the browser ever parses the
 * string sidesteps the implicit close entirely: the DOM keeps its authored
 * nesting, so the caption's `color` naturally inherits down through any
 * intermediate elements from the ancestor `<td>`'s pair via ordinary CSS
 * inheritance -- independent of whatever `sanitizeInlineColorPairs` decides
 * to do with each element's own (now often redundant) inline declaration.
 * `href`/`target`/`rel` are dropped from the demoted tag since a `<span>`
 * cannot act as a navigation target and a dangling `href` would be
 * misleading; every other attribute (style, aria-hidden, class, ...) is
 * kept verbatim.
 *
 * Only literal `<a>`/`</a>` tag boundaries are tracked (a lightweight
 * stack of "was this occurrence renamed"), not general HTML well-
 * formedness -- this only needs to catch the nested-anchor case; any other
 * malformed markup is left to DOMPurify's own parser as before. An
 * unmatched stray `</a>` (stack empty) falls back to emitting `</a>`
 * unchanged, which is exactly what the input already was.
 */
function neutralizeNestedAnchors(raw: string): string {
  const anchorStack: boolean[] = [];
  return raw.replace(ANCHOR_TAG_RE, (match: string, slash: string, attrs: string) => {
    if (slash) {
      const wasRenamed = anchorStack.pop();
      return wasRenamed ? '</span>' : '</a>';
    }
    const nested = anchorStack.length > 0;
    anchorStack.push(nested);
    if (!nested) return match;
    const cleanedAttrs = attrs.replace(
      /\s+(?:href|target|rel)\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)/gi,
      '',
    );
    return `<span data-herold-nested-anchor="1"${cleanedAttrs}>`;
  });
}

export function sanitizeHtml(raw: string, options: SanitizeOptions): string {
  // A sender's <body style="..."> pair never reaches the DOM at all --
  // DOMPurify's RETURN_DOM_FRAGMENT mode returns only body's children,
  // discarding the body tag itself (issue #422). Its color/background-color
  // are captured here, from the raw markup, before DOMPurify ever runs, and
  // carried onto the wrapper div below so the page-level pair still applies.
  const bodyColorStyle = resolvedBodyColorStyle(raw);

  const fragment = DOMPurify.sanitize(neutralizeNestedAnchors(raw), {
    ALLOWED_TAGS,
    FORBID_TAGS,
    FORBID_ATTR,
    ALLOW_DATA_ATTR: false,
    ALLOW_UNKNOWN_PROTOCOLS: false,
    KEEP_CONTENT: true,
    RETURN_DOM_FRAGMENT: true,
  }) as DocumentFragment;

  // Wrap immediately so every subsequent pass -- and, importantly,
  // sanitizeInlineColorPairs's ancestor walk -- can reach the body's
  // carried-over pair as the outermost ancestor.
  const wrap = document.createElement('div');
  if (bodyColorStyle !== null) wrap.setAttribute('style', bodyColorStyle);
  wrap.appendChild(fragment);

  // Auto-link plain-text URLs and mailto addresses in text nodes
  // (issue #103). Runs before the anchor rewrite below so the new
  // <a> elements pick up target/rel in the same pass.
  linkifyTextNodes(wrap);

  // Anchor rewriting: every <a> opens in a new tab with no referrer leak,
  // except bare in-document fragment links (issue #293), which must stay
  // same-document so the browser scrolls the reader instead of trying to
  // pop a new tab at the mail's fragment appended to the host page's URL.
  for (const a of wrap.querySelectorAll('a')) {
    const trimmedHref = a.getAttribute('href')?.trim();
    if (trimmedHref?.startsWith('#')) {
      a.removeAttribute('target');
      a.removeAttribute('rel');
      if (options.fragmentDocumentUrl !== undefined) {
        a.setAttribute('href', options.fragmentDocumentUrl + trimmedHref);
      }
      continue;
    }
    a.setAttribute('target', '_blank');
    a.setAttribute('rel', 'noopener noreferrer');
  }

  // Image rewriting per REQ-SEC-05/07. <source srcset> inside <picture>
  // carries no `src` of its own, so it gets only the srcset pass (issue
  // #306 second round).
  for (const img of wrap.querySelectorAll('img')) {
    rewriteImage(img, options);
  }
  for (const source of wrap.querySelectorAll('source')) {
    rewriteSrcset(source, options);
  }

  // Strip a lone half of an inline color/background-color pair only when it
  // actually collides with its effective inherited counterpart (issue #422;
  // originally issue #231's coarser "strip every lone half" rule). An
  // element that declares only one of the two inherits the other from the
  // nearest ancestor that declares it -- the carried-over body pair above,
  // or ultimately the iframe's own theme -- and only a colliding pair
  // (near-invisible text) is stripped.
  sanitizeInlineColorPairs(wrap);

  // Wrap quoted-history regions (blockquote / gmail_quote / Apple-style
  // attribution divs) in <details>. Only the first quoted region per
  // body is wrapped — nested replies inside a quote stay nested.
  collapseQuotedRegions(wrap);

  // Serialise back to HTML. When the body carried a color pair, keep the
  // wrapper div itself (outerHTML) so that pair reaches the rendered
  // output; otherwise emit the bare content as before (innerHTML).
  const cleanBody = bodyColorStyle !== null ? wrap.outerHTML : wrap.innerHTML;
  return wrapInIframeDocument(cleanBody, options.internalizePending === true);
}

// Tags whose text content is treated as opaque -- we never rewrite
// text inside them. <a> guards against double-linking an existing
// anchor; <code>/<pre>/<kbd>/<samp>/<tt> preserve typewritten text
// verbatim; <script>/<style> are already excluded by the sanitiser
// but we keep them in the list as a defensive measure.
const LINKIFY_SKIP_ANCESTORS = new Set([
  'A',
  'CODE',
  'PRE',
  'KBD',
  'SAMP',
  'TT',
  'SCRIPT',
  'STYLE',
]);

function hasSkippedAncestor(node: Node): boolean {
  for (let p: Node | null = node.parentNode; p; p = p.parentNode) {
    if (p.nodeType === 1 /* ELEMENT_NODE */) {
      if (LINKIFY_SKIP_ANCESTORS.has((p as Element).tagName)) {
        return true;
      }
    }
  }
  return false;
}

function linkifyTextNodes(root: ParentNode): void {
  // Collect text nodes first so the live tree mutation does not
  // confuse the walker. Using TreeWalker rather than recursion
  // because a typed iteration over text nodes is straightforward
  // and matches the DOM stdlib idiom.
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  const targets: Text[] = [];
  let current: Node | null = walker.nextNode();
  while (current) {
    const t = current as Text;
    if (t.nodeValue && LINKIFY_RE.test(t.nodeValue) && !hasSkippedAncestor(t)) {
      targets.push(t);
    }
    LINKIFY_RE.lastIndex = 0;
    current = walker.nextNode();
  }
  for (const node of targets) {
    linkifyOneTextNode(node);
  }
}

function linkifyOneTextNode(node: Text): void {
  const text = node.nodeValue ?? '';
  const frag = document.createDocumentFragment();
  let lastIndex = 0;
  LINKIFY_RE.lastIndex = 0;
  for (;;) {
    const m = LINKIFY_RE.exec(text);
    if (!m) break;
    const start = m.index;
    const raw = m[0];
    const { kept, dropped } = trimTrailingPunctuation(raw);
    // A match reduced to a bare prefix stays text; lastIndex is left
    // in place so the raw match is emitted with the surrounding text.
    if (!isLinkable(kept)) continue;
    if (start > lastIndex) {
      frag.appendChild(document.createTextNode(text.slice(lastIndex, start)));
    }
    const a = document.createElement('a');
    a.setAttribute('href', linkHref(kept));
    a.textContent = kept;
    frag.appendChild(a);
    if (dropped) {
      frag.appendChild(document.createTextNode(dropped));
    }
    lastIndex = start + raw.length;
  }
  if (lastIndex < text.length) {
    frag.appendChild(document.createTextNode(text.slice(lastIndex)));
  }
  node.parentNode?.replaceChild(frag, node);
}

/**
 * Extract a positive pixel value for a CSS property from a raw style
 * string. Returns null when the property is absent, not in px units,
 * or not a positive finite number.
 *
 * The regex matches the property name at a declaration boundary (start
 * of string or after a semicolon) so that a prefix like `max-width`
 * cannot shadow `width`.
 */
function parsePxFromStyle(style: string, prop: string): number | null {
  const re = new RegExp(
    `(?:^|;)\\s*${prop}\\s*:\\s*(\\d+(?:\\.\\d+)?)\\s*px`,
    'i',
  );
  const m = re.exec(style);
  if (!m?.[1]) return null;
  const v = parseFloat(m[1]);
  return isFinite(v) && v > 0 ? Math.round(v) : null;
}

/**
 * Promote pixel dimensions from an <img>'s inline style attribute to
 * HTML width/height attributes so the browser can apply an implicit
 * aspect-ratio and reserve layout space before the image loads (issue
 * #47).
 *
 * Only missing attributes are filled in — existing HTML attributes are
 * never overwritten. Only px values are accepted; relative units
 * (%, em, rem, …) are skipped because they cannot be converted to
 * meaningful absolute attribute values without knowing the containing
 * block.
 *
 * No style content other than the extracted numeric pixel values is
 * forwarded to the attribute, so this cannot smuggle arbitrary CSS
 * through the sanitiser.
 */
function promoteStyleDimensions(img: Element): void {
  const style = img.getAttribute('style');
  if (!style) return;
  if (!img.hasAttribute('width')) {
    const w = parsePxFromStyle(style, 'width');
    if (w !== null) img.setAttribute('width', String(w));
  }
  if (!img.hasAttribute('height')) {
    const h = parsePxFromStyle(style, 'height');
    if (h !== null) img.setAttribute('height', String(h));
  }
}

/**
 * Append `aspect-ratio: W / H` to the img's inline style so the browser
 * can reserve layout space before the image bytes arrive (issue #47).
 *
 * Safety invariants:
 *   - W and H are validated as positive finite numbers; NaN / Infinity /
 *     negative / zero values are silently dropped so nothing executable
 *     can be smuggled into the style declaration.
 *   - An existing `aspect-ratio` declaration is detected and skipped so
 *     this function is idempotent.
 *   - The author's width and height HTML attributes are never touched here;
 *     only the inline style is extended.
 */
function applyAspectRatio(img: Element, w: number, h: number): void {
  if (!Number.isFinite(w) || !Number.isFinite(h) || w <= 0 || h <= 0) return;
  const wi = Math.round(w);
  const hi = Math.round(h);
  // After rounding, values below 0.5 become 0 — skip those too.
  if (wi <= 0 || hi <= 0) return;
  const existing = (img.getAttribute('style') ?? '').trim();
  // Do not duplicate an aspect-ratio that is already present (e.g. authored
  // by the message itself or added by an earlier sanitiser pass).
  if (/(?:^|;)\s*aspect-ratio\s*:/i.test(existing)) return;
  const declaration = `aspect-ratio: ${wi} / ${hi}`;
  const newStyle = existing
    ? existing.endsWith(';')
      ? `${existing} ${declaration}`
      : `${existing}; ${declaration}`
    : declaration;
  img.setAttribute('style', newStyle);
}

/**
 * Normalizes a raw `cid:` URL reference (the part after the `cid:` prefix)
 * the same way the server normalizes the `Content-ID` header it was sent
 * with (`internal/protojmap/mail/email/render.go`'s
 * `strings.Trim(raw, "<> \t")`): strip surrounding whitespace, then one
 * enclosing pair of angle brackets if both are present, then whitespace
 * again (for a value like `< smiley@forum >`). RFC 2392's `cid:` URL
 * syntax never includes angle brackets -- the ASCII msg-id `<...>`
 * delimiters are a `Content-ID` *header* convention -- but some senders
 * copy the header's bracketed form verbatim into their own `cid:`
 * reference (issue #306), and the map this looks up against is keyed by
 * the server's already-unbracketed value.
 */
function normalizeCid(raw: string): string {
  let cid = raw.trim();
  if (cid.length >= 2 && cid.startsWith('<') && cid.endsWith('>')) {
    cid = cid.slice(1, -1).trim();
  }
  return cid;
}

/**
 * Looks up `cid` in `map`, falling back to a case-insensitive scan of the
 * map's keys when the exact-case lookup misses (issue #306). RFC 2392 does
 * not mandate case folding for the Content-ID local part, but real-world
 * mail generators are not always internally consistent between the
 * `Content-ID` header they emit on the MIME part and the `cid:` URL they
 * write into the HTML body -- e.g. an uppercased `Content-ID` referenced by
 * a lowercase `cid:` src. `cidMap` and `cidDimensions` are both keyed by
 * the server's literal (trimmed, un-bracketed) `Content-ID` value, so an
 * exact-case-only lookup left such a part chipped as a working attachment
 * (chip resolution does not go through this map) while its inline `<img>`
 * silently lost its `src` and fell through to the browser's broken-image
 * icon. Callers are expected to pass a cid already run through
 * `normalizeCid()`.
 */
function lookupCid<T>(map: Record<string, T> | undefined, cid: string): T | undefined {
  if (!map) return undefined;
  if (Object.prototype.hasOwnProperty.call(map, cid)) return map[cid];
  const lower = cid.toLowerCase();
  for (const key of Object.keys(map)) {
    if (key.toLowerCase() === lower) return map[key];
  }
  return undefined;
}

/**
 * Rewrites an `<img>`'s `src` and `srcset` attributes. `srcset` gets the
 * same per-candidate resolution as `src` (issue #306 second round): a
 * high-density display picks its own `srcset` candidate over `src`, so a
 * `cid:` (or external) reference left unresolved there reproduces the
 * exact broken-image symptom the `src` handling below already fixed for
 * the 1x case.
 */
function rewriteImage(img: Element, options: SanitizeOptions): void {
  rewriteImageSrc(img, options);
  rewriteSrcset(img, options);
}

function rewriteImageSrc(img: Element, options: SanitizeOptions): void {
  const src = img.getAttribute('src');
  const alt = img.getAttribute('alt') ?? '';
  if (!src) {
    return;
  }
  // cid: inline images — resolve via the per-message attachment map
  // when present; otherwise leave the placeholder data attribute so the
  // user knows the image is missing.
  if (src.startsWith('cid:')) {
    const cid = normalizeCid(src.slice(4));
    const resolved = lookupCid(options.cidMap, cid);
    if (resolved) {
      img.setAttribute('src', resolved);
      img.setAttribute('referrerpolicy', 'no-referrer');
      img.setAttribute('loading', 'lazy');
      // Promote inline-style pixel dimensions to HTML attributes so the
      // browser can compute an implicit aspect-ratio and reserve layout
      // space before the image bytes arrive (issue #47). When both width
      // and height attributes are already present (the common marketing-
      // HTML case) the function is a no-op. The style attribute itself is
      // left untouched — this only adds the missing HTML attributes.
      promoteStyleDimensions(img);
      // Apply server-supplied intrinsic aspect-ratio (issue #47 cid-dimension
      // path). When the JMAP response carries width/height on the body part,
      // inject `aspect-ratio: W / H` into the inline style so the browser
      // can reserve the correct height at the author's display width before
      // the image bytes arrive. The author's width/height attributes are
      // never overwritten — the intrinsic dimensions may be a retina
      // multiple of the author's intended display width.
      const dims = lookupCid(options.cidDimensions, cid);
      if (dims) {
        applyAspectRatio(img, dims.width, dims.height);
      }
      return;
    }
    img.removeAttribute('src');
    img.setAttribute('alt', alt || '[inline image]');
    img.setAttribute('data-herold-blocked', 'cid');
    return;
  }
  // Server-emitted internalize placeholder (REQ-EXTIMG-BG-INTERNAL-40):
  // Email/get rewrites every external <img src> to a self-contained
  // 1x1 transparent GIF data URI when the message row carries
  // InternalizePending = true. Without this pass-through the http(s)-
  // only allowlist below strips the src and the user sees the broken-
  // image icon (the failure mode reported on 2026-05-10 against
  // pending Google-receipt mail). The allowlist is the literal
  // placeholder prefix only, so user-supplied bodies cannot smuggle
  // inline images past the external-fetch gate.
  if (isInternalizePlaceholder(src)) {
    return;
  }
  // Inline raster data URIs are passed through unchanged. They make
  // no network request (so the external-image gate has nothing to
  // gate) and cannot execute script when used as <img src>. Mail
  // commonly uses them for logos and signature graphics — stripping
  // them is what produced the broken-image icon reported on
  // 2026-05-26. SVG is excluded: it can embed <script> and external
  // references, so it does not satisfy the "inert payload" property
  // the rest of the allowlist relies on.
  if (INLINE_IMAGE_DATA_URI.test(src)) {
    return;
  }
  if (!/^https?:/i.test(src)) {
    // Anything other than http(s) — remove.
    img.removeAttribute('src');
    img.setAttribute('alt', alt || '[image]');
    return;
  }
  if (!options.loadImages) {
    img.removeAttribute('src');
    img.setAttribute('alt', alt || '[image blocked]');
    img.setAttribute('data-herold-blocked', 'external');
    return;
  }
  // External + loading enabled — proxy.
  img.setAttribute('src', `/proxy/image?url=${encodeURIComponent(src)}`);
  img.setAttribute('referrerpolicy', 'no-referrer');
  img.setAttribute('loading', 'lazy');
}

/**
 * Resolves a single image URL candidate -- the `src` value, or one URL
 * drawn out of a `srcset` list -- against the same policy `rewriteImageSrc`
 * applies to `src`: `cid:` via `cidMap` (normalised, case-insensitive),
 * the internalize placeholder and inline raster data URIs pass through
 * unchanged, http(s) is proxied when `loadImages` is set, and anything
 * else (including an unresolved `cid:` or a blocked http(s) URL) returns
 * null so the caller drops the candidate rather than emit unusable or
 * unsafe text.
 */
function resolveUrlCandidate(url: string, options: SanitizeOptions): string | null {
  if (url.startsWith('cid:')) {
    return lookupCid(options.cidMap, normalizeCid(url.slice(4))) ?? null;
  }
  if (isInternalizePlaceholder(url)) {
    return url;
  }
  if (INLINE_IMAGE_DATA_URI.test(url)) {
    return url;
  }
  if (!/^https?:/i.test(url)) {
    return null;
  }
  if (!options.loadImages) {
    return null;
  }
  return `/proxy/image?url=${encodeURIComponent(url)}`;
}

const SRCSET_WHITESPACE = new Set([' ', '\t', '\n', '\f', '\r']);

/**
 * Splits an HTML `srcset` attribute value into (url, descriptor) pairs,
 * following the WHATWG "parsing a srcset attribute" microsyntax
 * (https://html.spec.whatwg.org/multipage/images.html#parsing-a-srcset-attribute).
 *
 * A literal comma is legal inside a URL -- e.g. a query string like
 * `?a=1,2` -- and real senders' HTML uses it (issue #306 second-round
 * follow-up). The syntax collects a URL as the run of non-whitespace
 * characters up to the next space, so an internal comma is part of the
 * URL; a comma only separates candidates when it appears after a
 * descriptor (handled by the descriptor tokenizer's own comma branch) or
 * as a bare trailing comma with no descriptor (stripped explicitly
 * below). A naive `split(',')` truncates a comma-bearing URL and loses
 * its descriptor -- this is a real state-machine walk, not a shortcut.
 */
function parseSrcset(value: string): Array<{ url: string; descriptor: string }> {
  const candidates: Array<{ url: string; descriptor: string }> = [];
  const len = value.length;
  let pos = 0;

  while (pos < len) {
    // Splitting loop: skip whitespace and commas between candidates.
    while (pos < len && (SRCSET_WHITESPACE.has(value[pos]!) || value[pos] === ',')) {
      pos++;
    }
    if (pos >= len) break;

    // Collect the URL: everything up to the next whitespace character.
    const urlStart = pos;
    while (pos < len && !SRCSET_WHITESPACE.has(value[pos]!)) {
      pos++;
    }
    let url = value.slice(urlStart, pos);

    let descriptor = '';
    if (url.endsWith(',')) {
      // A trailing comma with no descriptor terminates the candidate --
      // strip it rather than treat it as part of the URL.
      url = url.replace(/,+$/, '');
    } else {
      // Descriptor tokenizer: a small state machine mirroring the spec's
      // "in descriptor" / "in parens" / "after descriptor" states, so a
      // parenthesised descriptor component (e.g. a future `calc()`-like
      // extension) does not have its internal comma/whitespace mistaken
      // for a candidate boundary.
      while (pos < len && SRCSET_WHITESPACE.has(value[pos]!)) pos++;
      const parts: string[] = [];
      let current = '';
      let state: 'in-descriptor' | 'in-parens' | 'after-descriptor' = 'in-descriptor';
      for (;;) {
        const c = pos < len ? value[pos] : undefined;
        if (state === 'in-descriptor') {
          if (c === undefined) {
            if (current !== '') parts.push(current);
            break;
          } else if (SRCSET_WHITESPACE.has(c)) {
            if (current !== '') {
              parts.push(current);
              current = '';
            }
            state = 'after-descriptor';
            pos++;
          } else if (c === ',') {
            pos++;
            if (current !== '') parts.push(current);
            break;
          } else if (c === '(') {
            current += c;
            state = 'in-parens';
            pos++;
          } else {
            current += c;
            pos++;
          }
        } else if (state === 'in-parens') {
          if (c === undefined) {
            parts.push(current);
            break;
          } else if (c === ')') {
            current += c;
            state = 'in-descriptor';
            pos++;
          } else {
            current += c;
            pos++;
          }
        } else {
          // after-descriptor
          if (c === undefined) {
            break;
          } else if (SRCSET_WHITESPACE.has(c)) {
            pos++;
          } else {
            // Reconsume this character in "in descriptor" state.
            state = 'in-descriptor';
          }
        }
      }
      descriptor = parts.join(' ');
    }

    candidates.push({ url, descriptor });
  }

  return candidates;
}

/**
 * Rewrites an element's `srcset` attribute (present on `<img>` and on
 * `<source>` inside `<picture>`) using `resolveUrlCandidate` on every
 * listed candidate. A candidate that cannot be resolved is dropped from
 * the list entirely -- left as raw text, it is exactly the issue #306
 * second-round defect: a high-density display picks the raw `cid:` (or
 * blocked external) URL over an already-resolved `src`. When no
 * candidate survives, the attribute is removed so `src` (or, for a
 * `<source>`, the next candidate in the `<picture>`) wins instead.
 */
function rewriteSrcset(el: Element, options: SanitizeOptions): void {
  const srcset = el.getAttribute('srcset');
  if (!srcset) return;
  const resolved = parseSrcset(srcset)
    .map(({ url, descriptor }) => {
      const resolvedUrl = resolveUrlCandidate(url, options);
      if (resolvedUrl === null) return null;
      return descriptor ? `${resolvedUrl} ${descriptor}` : resolvedUrl;
    })
    .filter((candidate): candidate is string => candidate !== null);
  if (resolved.length === 0) {
    el.removeAttribute('srcset');
  } else {
    el.setAttribute('srcset', resolved.join(', '));
  }
}

/**
 * True when a resolved CSS color value (as read off a
 * CSSStyleDeclaration) represents an actually declared color, as
 * opposed to "nothing was declared here". `''` is the DOM's answer for
 * "property never set"; `background` shorthands that carry no color
 * layer at all (e.g. `url(x) no-repeat`) resolve their `background-color`
 * sub-property to the literal keyword `initial`.
 */
function isDeclaredColor(value: string): boolean {
  const v = value.trim().toLowerCase();
  return v !== '' && v !== 'initial';
}

/**
 * `currentColor` never constitutes an independently declared half of a
 * color pair: as `color`'s own value it is a pass-through to whatever
 * this element would inherit anyway (identical to not declaring `color`
 * at all); as `background-color` (longhand or resolved out of a
 * `background` shorthand) it is *tautologically* identical to this same
 * element's foreground, so it can never provide independent contrast --
 * `color:red; background-color:currentColor` paints solid red on red,
 * whatever `red` ends up being. Detecting the literal keyword is enough;
 * no color math is needed for this rule.
 */
function isCurrentColorKeyword(value: string): boolean {
  return value.trim().toLowerCase() === 'currentcolor';
}

/**
 * Parse a CSS color value into concrete, unpremultiplied sRGBA
 * components in [0, 255] (alpha in [0, 1]), or `null` when the syntax
 * is not one of the finite, well-defined forms this function covers:
 * hex (#rgb/#rgba/#rrggbb/#rrggbbaa), rgb()/rgba(), hsl()/hsla() (both
 * legacy comma and modern space/slash argument syntax), and a modest
 * set of CSS keyword colors.
 *
 * This is used ONLY by `colorsAreIndistinguishable` below, to compare
 * two colors the CSSOM has already told us are independently declared.
 * It never decides "is a color declared at all" -- that question is
 * answered entirely by `isDeclaredColor` against the browser's own
 * `CSSStyleDeclaration`, which handles every CSS color syntax including
 * ones this parser does not (`oklch()`, `lab()`, `color-mix()`, ...).
 * An unresolvable value here simply means "cannot prove these two
 * colors are the same", which safely defaults to leaving the sender's
 * pair untouched -- never to stripping it.
 */
function parseCssColorForComparison(
  value: string,
): [number, number, number, number] | null {
  const v = value.trim().toLowerCase();
  if (v === '') return null;

  const hex = /^#([0-9a-f]{3}|[0-9a-f]{4}|[0-9a-f]{6}|[0-9a-f]{8})$/.exec(v);
  if (hex) {
    const h = hex[1]!;
    const chan = (s: string) => parseInt(s.length === 1 ? s + s : s, 16);
    if (h.length <= 4) {
      const [r, g, b, a] = h.split('');
      return [chan(r!), chan(g!), chan(b!), a !== undefined ? chan(a) / 255 : 1];
    }
    return [
      chan(h.slice(0, 2)),
      chan(h.slice(2, 4)),
      chan(h.slice(4, 6)),
      h.length === 8 ? chan(h.slice(6, 8)) / 255 : 1,
    ];
  }

  const fn = /^(rgba?|hsla?)\(([^)]*)\)$/.exec(v);
  if (fn) {
    const kind = fn[1]!.startsWith('rgb') ? 'rgb' : 'hsl';
    const args = fn[2]!.split(/[\s,/]+/).map((s) => s.trim()).filter(Boolean);
    if (args.length < 3) return null;
    const alpha = parseAlphaComponent(args[3]);
    if (alpha === null) return null;
    if (kind === 'rgb') {
      const r = parseRgbChannel(args[0]);
      const g = parseRgbChannel(args[1]);
      const b = parseRgbChannel(args[2]);
      if (r === null || g === null || b === null) return null;
      return [r, g, b, alpha];
    }
    const h = parseHueComponent(args[0]);
    const s = parsePercentComponent(args[1]);
    const l = parsePercentComponent(args[2]);
    if (h === null || s === null || l === null) return null;
    return [...hslToRgb(h, s, l), alpha];
  }

  const named = NAMED_COLORS_FOR_COMPARISON[v];
  if (named) return [named[0], named[1], named[2], 1];
  return null;
}

function parseRgbChannel(tok: string | undefined): number | null {
  if (tok === undefined) return null;
  if (tok.endsWith('%')) {
    const pct = parseFloat(tok);
    return isFinite(pct) ? clampByte((pct / 100) * 255) : null;
  }
  const n = parseFloat(tok);
  return isFinite(n) ? clampByte(n) : null;
}

function parsePercentComponent(tok: string | undefined): number | null {
  if (tok === undefined || !tok.endsWith('%')) return null;
  const pct = parseFloat(tok);
  return isFinite(pct) ? Math.min(100, Math.max(0, pct)) / 100 : null;
}

function parseHueComponent(tok: string | undefined): number | null {
  if (tok === undefined) return null;
  const n = parseFloat(tok); // deg suffix parses as its numeric prefix
  return isFinite(n) ? ((n % 360) + 360) % 360 : null;
}

function parseAlphaComponent(tok: string | undefined): number | null {
  if (tok === undefined) return 1;
  if (tok.endsWith('%')) {
    const pct = parseFloat(tok);
    return isFinite(pct) ? Math.min(1, Math.max(0, pct / 100)) : null;
  }
  const n = parseFloat(tok);
  return isFinite(n) ? Math.min(1, Math.max(0, n)) : null;
}

function clampByte(n: number): number {
  return Math.round(Math.min(255, Math.max(0, n)));
}

/** Standard HSL -> sRGB conversion (CSS Color Level 3 formula). */
function hslToRgb(h: number, s: number, l: number): [number, number, number] {
  const c = (1 - Math.abs(2 * l - 1)) * s;
  const hp = h / 60;
  const x = c * (1 - Math.abs((hp % 2) - 1));
  let [r1, g1, b1] = [0, 0, 0];
  if (hp < 1) [r1, g1, b1] = [c, x, 0];
  else if (hp < 2) [r1, g1, b1] = [x, c, 0];
  else if (hp < 3) [r1, g1, b1] = [0, c, x];
  else if (hp < 4) [r1, g1, b1] = [0, x, c];
  else if (hp < 5) [r1, g1, b1] = [x, 0, c];
  else [r1, g1, b1] = [c, 0, x];
  const m = l - c / 2;
  return [clampByte((r1 + m) * 255), clampByte((g1 + m) * 255), clampByte((b1 + m) * 255)];
}

// Modest keyword table for the comparison parser above -- CSS1 basic 16
// plus the extended names issue #231 was specifically reported against
// (the old detection-side keyword list this replaced covered only 41 of
// the 148 CSS Color Level 4 names; incompleteness here is safe by
// construction, since it only ever weakens the NEW same-color check
// below toward "cannot prove, so preserve" -- it never weakens whether a
// color is detected as declared at all, which the CSSOM already answers
// completely in `isDeclaredColor`).
const NAMED_COLORS_FOR_COMPARISON: Record<string, [number, number, number]> = {
  black: [0, 0, 0], silver: [192, 192, 192], gray: [128, 128, 128], grey: [128, 128, 128],
  white: [255, 255, 255], maroon: [128, 0, 0], red: [255, 0, 0], purple: [128, 0, 128],
  fuchsia: [255, 0, 255], green: [0, 128, 0], lime: [0, 255, 0], olive: [128, 128, 0],
  yellow: [255, 255, 0], navy: [0, 0, 128], blue: [0, 0, 255], teal: [0, 128, 128],
  aqua: [0, 255, 255], orange: [255, 165, 0],
  midnightblue: [25, 25, 112], darkblue: [0, 0, 139], darkred: [139, 0, 0],
  darkgreen: [0, 100, 0], dimgray: [105, 105, 105], dimgrey: [105, 105, 105],
  darkslategray: [47, 79, 79], darkslategrey: [47, 79, 79], firebrick: [178, 34, 34],
  saddlebrown: [139, 69, 19], indianred: [205, 92, 92], sienna: [160, 82, 45],
};

function relativeLuminanceForComparison([r, g, b]: [number, number, number, number]): number {
  const chan = (c: number) => {
    const s = c / 255;
    return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
  };
  return 0.2126 * chan(r) + 0.7152 * chan(g) + 0.0722 * chan(b);
}

/**
 * Below this WCAG contrast ratio, two independently declared colors are
 * treated as painting the same practical color -- i.e. a "complete pair"
 * that is actually invisible by construction (issue #231 adversarial
 * case: `color:red; background-color:currentColor`, and the equivalent
 * `color:#f00; background-color:#ff0000`). Chosen well below any
 * accessibility compliance threshold (WCAG AA is 3:1 for large text,
 * 4.5:1 for normal text) so this rule only catches colors that are
 * visually the same or nearly so, and never strips a sender's
 * deliberate low-but-legible color choice -- e.g. `#999999` on white is
 * ~2.85:1 and stays untouched; a lone-half true collision like the
 * reported `rgb(26,17,17)` background against the iframe's own default
 * text color measures ~1.02:1, and `currentColor` measures exactly
 * 1:1 -- both are comfortably below this threshold, and nothing a
 * sender would plausibly choose on purpose is this close.
 */
const DEGENERATE_CONTRAST_THRESHOLD = 1.5;

/**
 * WCAG AA's own minimum contrast ratio for normal-weight text. Used, unlike
 * `DEGENERATE_CONTRAST_THRESHOLD` above, only when a lone half's effective
 * counterpart resolves from `readingPaneTheme()` -- i.e. the sender declared
 * NEITHER half on any ancestor NOR on `<body>`, so there is no authored pair
 * anywhere in the message to defer to (issue #231's original scenario: a
 * lone `background-color` on an isolated element, nothing else in the
 * message says what text color goes on it). In that situation the sender
 * expressed no legibility intent for this element at all, so the bar for
 * "leave it as authored" is the same one #231's original fix applied: full
 * WCAG AA, not merely "not the same color". A lone half that pairs with an
 * ancestor's or `<body>`'s own declared counterpart (issue #422) still uses
 * `DEGENERATE_CONTRAST_THRESHOLD` -- the sender DID express an intended
 * pairing there, and only an actual near-invisible collision overrides it.
 */
const WCAG_AA_CONTRAST_THRESHOLD = 4.5;

/**
 * True when `colorValue` and `bgValue` (two independently declared,
 * CSSOM-confirmed colors) fail to clear `threshold`. Colors that either
 * parser cannot resolve, or that carry any transparency (compositing a
 * translucent color against its actual backdrop needs ambient context this
 * detached-fragment pass does not have), are treated as "cannot determine"
 * and never reported as failing -- see `parseCssColorForComparison`'s doc
 * comment on why an unresolvable value must never cause a strip.
 */
function contrastBelowThreshold(colorValue: string, bgValue: string, threshold: number): boolean {
  const c = parseCssColorForComparison(colorValue);
  const b = parseCssColorForComparison(bgValue);
  if (!c || !b) return false;
  if (c[3] < 1 || b[3] < 1) return false;
  const lc = relativeLuminanceForComparison(c);
  const lb = relativeLuminanceForComparison(b);
  const ratio = (Math.max(lc, lb) + 0.05) / (Math.min(lc, lb) + 0.05);
  return ratio < threshold;
}

/**
 * True when `colorValue` and `bgValue` resolve to practically the same
 * paint color -- the degenerate-collision check for a pair (same-element,
 * or lone-half-against-ancestor) the sender DID declare intentionally.
 */
function colorsAreIndistinguishable(colorValue: string, bgValue: string): boolean {
  return contrastBelowThreshold(colorValue, bgValue, DEGENERATE_CONTRAST_THRESHOLD);
}

/**
 * Reading pane's own paired theme colors, mirroring `wrapInIframeDocument`'s
 * light/dark body CSS rule exactly. This is the last-resort fallback
 * background/foreground for an element whose color/background-color pair
 * is incomplete and has no ancestor supplying the missing half either.
 */
const READING_PANE_THEME = {
  light: { color: '#161616', backgroundColor: '#ffffff' },
  dark: { color: '#f4f4f4', backgroundColor: '#161616' },
} as const;

/**
 * Which of `READING_PANE_THEME`'s two rules the reading pane's `<iframe
 * srcdoc>` will actually resolve `@media (prefers-color-scheme)` against.
 *
 * This is NOT the ambient `window.matchMedia('(prefers-color-scheme:
 * dark)')` of the top-level page -- that only reflects the OS/browser
 * preference, but Herold's own dark/light/system theme setting
 * (`settings.svelte.ts`, applied as `<html data-theme>`) sets the
 * `color-scheme` CSS property on `:root` (`tokens.css`), and Chromium
 * resolves an `about:srcdoc` iframe's own `prefers-color-scheme` from its
 * embedding document's USED `color-scheme` whenever the iframe declares no
 * `color-scheme` of its own (which `wrapInIframeDocument`'s output does
 * not). A user on Settings -> Dark with an OS set to light still gets a
 * dark-rendered iframe -- verified live: with `data-theme="dark"`,
 * `getComputedStyle(document.documentElement).colorScheme` reads `"dark"`
 * while the top-level `window.matchMedia('(prefers-color-scheme: dark)')`
 * still reads `false`, and the iframe's OWN `matchMedia` for the same
 * query reads `true`. Reading the resolved `color-scheme` here is what
 * correctly predicts that outcome instead of the OS-level query.
 */
function readingPaneTheme(): typeof READING_PANE_THEME.light | typeof READING_PANE_THEME.dark {
  const scheme =
    typeof document !== 'undefined' && document.documentElement
      ? getComputedStyle(document.documentElement).colorScheme
      : '';
  return scheme.includes('dark') && !scheme.includes('light')
    ? READING_PANE_THEME.dark
    : READING_PANE_THEME.light;
}

/**
 * Resolved `background-color` from the legacy `bgcolor` presentational
 * attribute (valid on `<body>`, `<table>`, `<tr>`, `<td>`, `<th>`, and
 * historically a handful of other elements -- checked here on any element,
 * since the attribute's mere presence is what DOMPurify preserves and what
 * the browser paints, regardless of tag), or `''` when absent or
 * unparseable as a CSS color. Kept by DOMPurify -- it is not in
 * `FORBID_ATTR` -- so the background it describes actually paints even
 * though the ancestor's declared-background resolution, before this fix,
 * never saw it (issue #422 second round, maintainer hand-back on comment
 * 5358: an Icelandair check-in mail's footer cell carried
 * `bgcolor="#001B71"` with no CSS `background-color` at all). Goes through
 * the same CSSOM round-trip as every other color value this file compares,
 * via the `background-color` property specifically (not `background`,
 * since `bgcolor`'s legacy HTML syntax never carries an image/position
 * layer) so a legal CSS color resolves identically to how the style-based
 * paths resolve one; a value the CSS `<color>` parser rejects (e.g. a bare
 * "FF0000" without the leading "#", which legacy quirks-mode HTML color
 * parsing would accept but the CSS property parser will not) safely
 * resolves to "not declared" rather than a guessed value.
 */
function presentationalBackgroundColor(el: Element): string {
  const raw = el.getAttribute('bgcolor');
  if (!raw) return '';
  const probe = document.createElement('div');
  probe.style.backgroundColor = raw.trim();
  return probe.style.backgroundColor;
}

/**
 * Resolved `color` / `background-color` this element declares on its own
 * `style` attribute, with `currentColor` treated as not declared (see
 * `isCurrentColorKeyword`'s doc comment) -- `''` for a half not declared.
 * Goes through the same detached-probe / CSSOM round-trip as
 * `sanitizeInlineColorPairs` itself so shorthand, keyword, and `!important`
 * declarations resolve identically.
 *
 * `background-color` additionally falls back to the legacy `bgcolor`
 * presentational attribute (`presentationalBackgroundColor`) whenever CSS
 * declares none -- a CSS `background-color`, when present, always wins
 * (issue #422 second round). There is no equivalent foreground fallback:
 * `<font color>` never reaches this function at all (`font` is not in
 * `ALLOWED_TAGS`, so DOMPurify drops the element, keeping only its text),
 * and the legacy `<body text=/link=>` attributes are handled separately by
 * `resolvedBodyColorStyle`, not here, and are deliberately NOT treated as a
 * declared foreground in this round (see that function's doc comment).
 */
function declaredColorHalves(el: Element): { color: string; backgroundColor: string } {
  const style = el.getAttribute('style');
  const probe = document.createElement('div');
  if (style) probe.setAttribute('style', style);
  if (isCurrentColorKeyword(probe.style.color)) probe.style.removeProperty('color');
  if (isCurrentColorKeyword(probe.style.backgroundColor)) {
    probe.style.removeProperty('background-color');
    probe.style.removeProperty('background');
  }
  const color = probe.style.color;
  const backgroundColor = isDeclaredColor(probe.style.backgroundColor)
    ? probe.style.backgroundColor
    : presentationalBackgroundColor(el);
  return { color, backgroundColor };
}

/**
 * The background/foreground `el` actually paints against: the nearest
 * ancestor's own declared `background-color`/`color`, from the wrapper div
 * that carries the message body's own color pair (see
 * `resolvedBodyColorStyle`) down, or `null` on either side when no ancestor
 * declares that half at all -- callers fall back to `readingPaneTheme()` in
 * that case.
 *
 * Carried top-down through `sanitizeInlineColorPairs`'s single traversal
 * instead of re-walked from each element up to the wrapper (issue #441): a
 * child's ancestor chain is always its parent's ancestor chain plus the
 * parent itself, so the parent's own already-decided pair -- settled the
 * moment before its children are visited, in the same document-order pass
 * that used to re-walk past it -- is everything a child needs.
 * `resolveDeclaredColorPair` below computes each element's contribution
 * once and returns the pair its children see, so resolution is O(1) per
 * element (O(N) overall) instead of the pre-#441 O(N) walk per element
 * (O(N^2) overall for a chain of N nested elements that each declare a lone
 * half). Ancestors' values already reflect this same pass having
 * potentially stripped their own lone half, exactly as the walk did.
 */
interface InheritedColorPair {
  background: string | null;
  foreground: string | null;
}

/**
 * Every `color` a descendant of `el` declares on its OWN `style`/`bgcolor`
 * halves, that will actually paint directly against `el`'s background --
 * i.e. reachable without crossing a nested element that itself declares a
 * background (issue #422 third round, maintainer hand-back on comment
 * 5358's own reconstruction: a `<td style="background-color:#001B71">`
 * with no color of its own, wrapping an `<a style="color:#FFFFFF">`). A
 * descendant that itself declares a background starts its own paint
 * context -- its subtree is skipped entirely, declared color and all,
 * since that inner background (whatever `sanitizeInlineColorPairs`
 * eventually decides for IT) is what its own text actually paints
 * against, not `el`'s.
 *
 * Read via `declaredColorHalves` on the RAW, not-yet-processed subtree:
 * `sanitizeInlineColorPairs` visits ancestors before descendants (see its
 * own doc comment), so `el`'s collision check runs before any of these
 * descendants have been decided one way or the other. Only presence is
 * asked here, not the resolved production decision.
 */
function collectDescendantOwnColors(el: Element): string[] {
  const colors: string[] = [];
  const visit = (node: Element) => {
    for (const child of Array.from(node.children)) {
      const halves = declaredColorHalves(child);
      if (isDeclaredColor(halves.backgroundColor)) continue; // nested background wins -- its own paint context.
      if (isDeclaredColor(halves.color)) colors.push(halves.color);
      visit(child);
    }
  };
  visit(el);
  return colors;
}

// Matches a raw <body ...> opening tag to pull its style/bgcolor attributes
// before DOMPurify ever runs -- RETURN_DOM_FRAGMENT mode discards the body
// tag itself, so this is the only point at which they are observable.
const BODY_TAG_RE = /<body\b([^>]*)>/i;
const STYLE_ATTR_RE = /\bstyle\s*=\s*(?:"([^"]*)"|'([^']*)')/i;
const BGCOLOR_ATTR_RE = /\bbgcolor\s*=\s*(?:"([^"]*)"|'([^']*)'|(\S+))/i;

/**
 * The message's `<body style="...">` color/background-color, resolved and
 * reserialized as a minimal `style` string (e.g. `"color: rgb(58, 58,
 * 61); background-color: rgb(250, 250, 250)"`), or `null` when the raw
 * markup has no `<body>` tag and neither color property resolves to a
 * declared value from either `style` or the legacy `bgcolor` attribute.
 * Only `color` and `background-color` are carried over -- not the body's
 * full style text -- so nothing else authored on `<body>` (fonts, margins,
 * `background-image`, ...) reaches the wrapper div this becomes
 * `sanitizeHtml`'s style on (issue #422).
 *
 * `background-color` falls back to a `bgcolor="..."` presentational
 * attribute on `<body>` when CSS declares none (issue #422 second round,
 * maintainer hand-back on comment 5358) -- a CSS `background-color`, when
 * present, always wins. There is no equivalent fallback for `color`: the
 * legacy `<body text="...">` / `link="..."` presentational attributes are
 * deliberately not treated as a declared foreground here, since neither
 * this ticket's reduced case nor the first round's forum-notification
 * corpus exercises them; adding that without a reproduced defect would be
 * a speculative addition, not a fix.
 *
 * Goes through the same probe/CSSOM round-trip as `declaredColorHalves`,
 * which is what keeps this safe to assign directly to a live element's
 * `style` attribute: only values the browser's own CSS parser resolves as
 * `color` / `background-color` ever survive the round-trip.
 */
function resolvedBodyColorStyle(raw: string): string | null {
  const bodyTag = BODY_TAG_RE.exec(raw);
  if (!bodyTag) return null;
  const attrs = bodyTag[1]!;
  const styleAttr = STYLE_ATTR_RE.exec(attrs);
  const styleText = styleAttr ? styleAttr[1] ?? styleAttr[2] ?? '' : '';

  const probe = document.createElement('div');
  if (styleText.trim() !== '') probe.setAttribute('style', styleText);
  if (isCurrentColorKeyword(probe.style.color)) probe.style.removeProperty('color');
  if (isCurrentColorKeyword(probe.style.backgroundColor)) {
    probe.style.removeProperty('background-color');
    probe.style.removeProperty('background');
  }

  let backgroundColor = probe.style.backgroundColor;
  if (!isDeclaredColor(backgroundColor)) {
    const bgcolorAttr = BGCOLOR_ATTR_RE.exec(attrs);
    const bgcolorValue = bgcolorAttr ? bgcolorAttr[1] ?? bgcolorAttr[2] ?? bgcolorAttr[3] ?? '' : '';
    if (bgcolorValue.trim() !== '') {
      const bgProbe = document.createElement('div');
      bgProbe.style.backgroundColor = bgcolorValue.trim();
      if (isDeclaredColor(bgProbe.style.backgroundColor)) {
        backgroundColor = bgProbe.style.backgroundColor;
      }
    }
  }

  const parts: string[] = [];
  if (isDeclaredColor(probe.style.color)) parts.push(`color: ${probe.style.color}`);
  if (isDeclaredColor(backgroundColor)) parts.push(`background-color: ${backgroundColor}`);
  return parts.length > 0 ? parts.join('; ') : null;
}

/**
 * Honour a sender's inline foreground/background color declaration
 * whenever it is legible against the background/foreground it actually
 * paints against. Inline HTML mail overwhelmingly declares the two halves
 * on DIFFERENT elements -- a link or span carrying `color`, an ancestor
 * table cell or the `<body>` itself carrying `background-color` -- so a
 * lone half on one element is the common, correctly-authored case, not a
 * defect (issue #422; #231's original "strip every lone half" rule treated
 * it as one, discarding nearly every inline-styled mail's link colors and
 * header/band coloring).
 *
 * Detection goes through the browser's own CSS parser rather than
 * scanning the style string: the declaration is assigned to a detached
 * probe element and the resolved `color` / `background-color` are read
 * back off its `CSSStyleDeclaration`. That is what correctly handles:
 *   - the `background` shorthand (image/position/repeat plus an
 *     optional color layer) -- the parser splits it into its
 *     sub-properties for us;
 *   - all CSS named colors, not a curated subset -- there is no keyword
 *     list to fall short of the full Color Level 4 table;
 *   - `url(data:image/gif;base64,...)` values, which contain a bare
 *     semicolon that broke a naive "split the style string on ;"
 *     approach. That data URI is not a hypothetical: `internal/extimg`'s
 *     server-side internalize/placeholder pass (see
 *     `internal/protojmap/mail/email/get.go`, `render.go`) rewrites
 *     `url(...)` inside inline `style=""` to exactly that shape for
 *     every message still pending background internalize -- the default
 *     state of every freshly received HTML message;
 *   - `!important` and any future CSS color syntax (`color-mix()`,
 *     `oklch()`, ...) -- it IS the parser the page will otherwise use to
 *     render the same declaration.
 *
 * "Background" is recognized from either the `background-color` longhand
 * or a `background` shorthand that carries a color component -- a sender
 * using `background:` instead of `background-color:` gets the same
 * protection. When the lone background half comes from a shorthand that
 * also carries image/position/repeat, the entire shorthand declaration is
 * dropped rather than surgically extracting just the color token: this
 * trades rare loss of an accompanying background-image in that specific
 * mixed, no-`color` case for a simple, unambiguous transformation with no
 * way to leave a residual color behind. A shorthand with NO color
 * component at all (image/repeat/position only) is never touched --
 * `probe.style.backgroundColor` resolves to `initial` for it, so it does
 * not count as "background declared" and cannot trigger stripping of an
 * unrelated lone `color`.
 *
 * An element that declares both halves is left untouched -- its original
 * style attribute text is kept byte-for-byte rather than reserialized
 * through the probe, so formatting/spacing is undisturbed -- UNLESS the
 * two halves resolve to practically the SAME paint color (the degenerate
 * pair check below), which is exactly as broken as a lone half.
 *
 * `sanitizeInlineColorPairs` is called on the wrapper div (`wrap` in
 * `sanitizeHtml`), which may itself carry the message's `<body>` color
 * pair (see `resolvedBodyColorStyle`) and is processed first -- before any
 * descendant -- so a descendant's ancestor resolution (the
 * `InheritedColorPair` `resolveDeclaredColorPair` carries down) always sees
 * the wrapper's *final*, already-decided pair. Elements are otherwise
 * visited in document order (ancestors before descendants) for the same
 * reason: a nested chain of lone halves (a `<td>` declaring only
 * `background-color`, a `<span>` inside it declaring only `color`)
 * resolves correctly in one top-down pass, each descendant consulting its
 * parent's settled pair rather than re-walking every ancestor above it
 * (issue #441).
 *
 * A pair declared on the same element, or a lone half resolved against an
 * ancestor's (or the carried-over `<body>`'s) own declared counterpart, is
 * stripped only when the two resolve to practically the same paint color
 * (WCAG contrast ratio below `DEGENERATE_CONTRAST_THRESHOLD`) -- the actual
 * near-invisible-text defect issue #231 reported, e.g. `color:red;
 * background-color:currentColor`. A lone half with NO ancestor or `<body>`
 * counterpart at all -- nothing anywhere in the message says what the other
 * half should be -- instead falls back to `readingPaneTheme()` and is held
 * to the stricter `WCAG_AA_CONTRAST_THRESHOLD`, e.g. a lone `color:#161616`
 * with no declared background anywhere resolves against the light theme's
 * near-black background and is stripped since it fails WCAG AA, not merely
 * because it is indistinguishable. This split is what keeps issue #422's
 * broadened preservation scoped to lone halves the sender actually paired
 * with something, without reopening #231's original "invisible text with no
 * pairing intent anywhere" defect. The degenerate-collision check is
 * deliberately conservative: an unresolvable color syntax (`oklch()`,
 * `color-mix()`, ...) or any non-opaque alpha never triggers it, so it can
 * under-detect exotic
 * same-color pairs but can never over-strip a sender's legitimate,
 * merely-low-contrast styling. `currentColor` is never counted as an
 * independently declared half (see `isCurrentColorKeyword`) and is
 * stripped unconditionally before classification, so it always falls
 * through to the lone-half (or no-half) branch below.
 *
 * A lone BACKGROUND's collision check is judged against the text that
 * will actually paint on it, not merely against an inherited/ancestor
 * foreground (issue #422 third round, maintainer hand-back on comment
 * 5358's own reconstruction: a `<td style="background-color:#001B71">`
 * with no color of its own wrapping an `<a style="color:#FFFFFF">` --
 * the ancestor-only check resolved the collision against the `<body>`'s
 * unrelated dark-grey text color instead of the anchor's own white,
 * stripped the background as an apparent collision, and then stripped
 * the anchor's now-orphaned white color too). `collectDescendantOwnColors`
 * looks ahead at every descendant color declared in the raw, not-yet-
 * processed subtree (skipping past any nested background, which starts
 * its own paint context): if ANY of them is legible against this
 * background, the background survives -- the descendant that declared it
 * is processed next, in document order, and its own lone-color branch
 * resolves against this now-settled background correctly. A descendant
 * whose own declared color is NOT legible against this background is not
 * grounds to strip the background on its behalf; it is stripped
 * individually when the traversal reaches it (same ancestor-background
 * lookup every other lone color goes through). Only when NO descendant declares
 * a color at all does the check fall back to the inherited ancestor (or
 * `<body>`, or theme) foreground, exactly as before -- e.g. a background
 * whose only text is inherited from a colliding ancestor color is still
 * stripped.
 *
 * Requires `document` (see the file header: `sanitizeHtml` already
 * depends on it via DOMPurify's `RETURN_DOM_FRAGMENT` mode and
 * `document.createTreeWalker`), so this carries no new environment
 * requirement. Verified equivalent between happy-dom (the vitest
 * environment) and a live Chrome instance for every fixture this file's
 * acceptance tests cover.
 */
/**
 * Applies the per-element decision documented on `sanitizeInlineColorPairs`
 * to `el` -- strips a lone half that collides with its resolved
 * counterpart, or a same-element pair that resolves to the same paint
 * color -- mutating `el`'s `style`/`bgcolor` attribute(s) in place exactly
 * as the pre-#441 implementation did. Returns the `InheritedColorPair`
 * `el`'s own children should see.
 *
 * That returned pair is read back from `el` via `declaredColorHalves`
 * AFTER every mutation above has been applied, rather than tracked through
 * local "was this half stripped" flags during the branches above -- a
 * fuzz-found regression (issue #441 follow-up) in an earlier version of
 * this function used such flags and got a same-element degenerate pair
 * wrong: `<td style="color:#4a4a4a;background-color:#4a4a4a"
 * bgcolor="#0000ff">` strips the CSS `background-color` (the SAME-element
 * branch below, via `stripBackground()`) but, per the #422 rule that CSS
 * wins over `bgcolor` only when both are declared, deliberately leaves the
 * `bgcolor` attribute itself untouched -- and that attribute still paints
 * in a real browser. A flag that only remembers "the CSS layer was
 * stripped" cannot express "a different presentational carrier on the
 * same element still paints", so a descendant's lone color was judged
 * against `null` (no background at all) instead of the surviving blue,
 * and a legible color the sender paired against it was wrongly stripped.
 * Re-reading `el`'s post-mutation state through the same
 * `declaredColorHalves` the old ancestor walk used sidesteps the whole
 * class of "which carrier survived" bookkeeping: whatever `declaredColorHalves`
 * would find by walking up to `el` after this pass is exactly what a
 * descendant should inherit, and it already knows to fall back to
 * `bgcolor` when CSS declares no background (see its own doc comment).
 */
function resolveDeclaredColorPair(el: Element, inherited: InheritedColorPair): InheritedColorPair {
  if (!el.hasAttribute('style') && !el.hasAttribute('bgcolor')) return inherited;

  const style = el.getAttribute('style');
  const probe = document.createElement('div');
  if (style) probe.setAttribute('style', style);

  if (isCurrentColorKeyword(probe.style.color)) probe.style.removeProperty('color');
  if (isCurrentColorKeyword(probe.style.backgroundColor)) {
    probe.style.removeProperty('background-color');
    probe.style.removeProperty('background');
  }

  const ownColor = probe.style.color;
  // A CSS background-color on this SAME element always wins over its own
  // `bgcolor` attribute (issue #422 second round); `bgcolor` is consulted
  // only when the element declares no CSS background-color of its own --
  // e.g. the ticket's reduced case, `<td bgcolor="#001B71" style="color:
  // #FFFFFF">`, where the background and the lone color sit on the same
  // element rather than an ancestor/descendant pair.
  const backgroundFromStyle = isDeclaredColor(probe.style.backgroundColor);
  const ownBackground = backgroundFromStyle
    ? probe.style.backgroundColor
    : presentationalBackgroundColor(el);

  const hasColor = isDeclaredColor(ownColor);
  const hasBackground = isDeclaredColor(ownBackground);

  // Removes whichever half actually carries the background: the CSS
  // property when the element declared one, or the presentational
  // `bgcolor` attribute otherwise (DOMPurify keeps `bgcolor` -- it is not
  // in FORBID_ATTR -- so leaving it in place would still paint the
  // stripped-color pair's background).
  const stripBackground = () => {
    if (backgroundFromStyle) {
      probe.style.removeProperty('background-color');
      probe.style.removeProperty('background');
    } else {
      el.removeAttribute('bgcolor');
    }
  };

  if (hasColor && hasBackground && colorsAreIndistinguishable(ownColor, ownBackground)) {
    probe.style.removeProperty('color');
    stripBackground();
  } else if (hasColor && !hasBackground) {
    const ancestorBackground = inherited.background;
    const effectiveBackground = ancestorBackground ?? readingPaneTheme().backgroundColor;
    // An ancestor (or the carried-over <body> pair) declaring the
    // counterpart means the sender expressed an intended pairing for
    // this element -- only a near-invisible collision overrides it
    // (issue #422). No ancestor/body pair at all means the sender
    // expressed no legibility intent here, so the bar is full WCAG AA,
    // matching issue #231's original behaviour for that scenario. The
    // counterpart may be a CSS `background-color` or a `bgcolor`
    // attribute on the ancestor (or on `<body>`, carried onto the
    // wrapper) -- both count as declared (issue #422 second round).
    const threshold = ancestorBackground !== null
      ? DEGENERATE_CONTRAST_THRESHOLD
      : WCAG_AA_CONTRAST_THRESHOLD;
    if (contrastBelowThreshold(ownColor, effectiveBackground, threshold)) {
      probe.style.removeProperty('color');
    }
  } else if (hasBackground && !hasColor) {
    // A background is judged against the text that will actually paint
    // on it (issue #422 third round): if ANY descendant declares its own
    // color that is legible against this background, the background
    // stays -- that descendant's own pass (which runs next, in document
    // order) resolves ITS color against this now-kept background and
    // keeps it too. Only when NO descendant declares a legible color of
    // its own does the check fall back to the inherited/ancestor
    // foreground (or the theme), exactly as before.
    const descendantColors = collectDescendantOwnColors(el);
    const hasLegibleDescendantColor = descendantColors.some(
      (color) => !colorsAreIndistinguishable(color, ownBackground),
    );
    if (!hasLegibleDescendantColor) {
      const ancestorForeground = inherited.foreground;
      const effectiveForeground = ancestorForeground ?? readingPaneTheme().color;
      const threshold = ancestorForeground !== null
        ? DEGENERATE_CONTRAST_THRESHOLD
        : WCAG_AA_CONTRAST_THRESHOLD;
      if (contrastBelowThreshold(effectiveForeground, ownBackground, threshold)) {
        stripBackground();
      }
    }
  }
  // both true and distinguishable (a genuine, legible, complete pair) or
  // both false (nothing declared) -- no further mutation.

  const kept = probe.getAttribute('style');
  if (kept !== style) {
    if (kept) {
      el.setAttribute('style', kept);
    } else if (style !== null) {
      el.removeAttribute('style');
    }
  }

  // Read back what actually survives on `el` -- including a `bgcolor`
  // attribute a stripped CSS background left behind -- rather than the
  // pre-mutation `ownColor`/`ownBackground` above (see this function's
  // doc comment for the fuzz-found regression this sidesteps).
  const survivors = declaredColorHalves(el);
  return {
    background: isDeclaredColor(survivors.backgroundColor) ? survivors.backgroundColor : inherited.background,
    foreground: isDeclaredColor(survivors.color) ? survivors.color : inherited.foreground,
  };
}

function sanitizeInlineColorPairs(root: Element): void {
  const visit = (el: Element, inherited: InheritedColorPair): void => {
    const next = resolveDeclaredColorPair(el, inherited);
    for (const child of Array.from(el.children)) {
      visit(child, next);
    }
  };
  visit(root, { background: null, foreground: null });
}

/**
 * Wrap top-level quoted-history regions in <details><summary>...</summary>
 * so the iframe collapses them by default and the user expands them with
 * a single click. The detection rule: first <blockquote> child of <body>,
 * or a <div class*="gmail_quote"|"yahoo_quoted">. Only the *first* such
 * region per body is wrapped — nested replies inside a quote remain
 * inert because they are deeper in the tree.
 *
 * A quoted region is collapsed ONLY when it is trailing: no fresh
 * (non-quoted, non-whitespace) content may follow it (or follow the
 * quote/empty siblings that would be absorbed with it) — UNLESS that
 * content is a trailing signature block, which folds away with the quote
 * instead of blocking the collapse (re #234; see the forward-sweep comment
 * below). Bottom-posted and interleaved replies leave genuine fresh
 * content after the quote — in those cases the quote is left expanded so
 * the context remains readable (issue #49).
 *
 * A citation-introducer paragraph preceding the quote (e.g. compose.svelte.ts's
 * own `<p>On {date}, {sender} wrote:</p><blockquote>`, or the same shape with
 * a newline text node between the tags as real mail clients serialize it) is
 * folded into the collapsed region too (re #234) — see the backward sweep
 * below.
 */
/**
 * True for `<blockquote>` or a `gmail_quote`/`yahoo_quoted`/`moz-cite-prefix`
 * div — the tag/class shapes real mail clients use to mark quoted material.
 */
function isQuoteElementNode(el: Element): boolean {
  if (el.tagName === 'BLOCKQUOTE') return true;
  if (el.tagName === 'DIV') {
    const cls = el.getAttribute('class') ?? '';
    return /gmail_quote|yahoo_quoted|moz-cite-prefix/i.test(cls);
  }
  return false;
}

/** `node`'s own text, for both a `Text` node and an `Element`. */
function nodeText(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) return node.nodeValue ?? '';
  if (node.nodeType === Node.ELEMENT_NODE) return (node as Element).textContent ?? '';
  return '';
}

/** How long the text an attribution line is read from may run (re #448). */
const ATTRIBUTION_SCAN_MAX_CHARS = 512;

/**
 * Where an attribution line spread over several of `children` begins, or -1
 * when the run of children ends in none (re #448).
 *
 * Thunderbird writes the attribution as a text node ("Am ... schrieb"), a
 * `mailto:` link carrying the address, and the colon after it, all three
 * siblings of the reply text above — so no single child reads as an
 * attribution on its own the way `isAttributionNode` tests them one at a
 * time. Read together they are one line. The scan walks back from the end
 * accumulating text while it is still short enough to be one line, and
 * returns the last child whose remaining (accumulated) text reads as an
 * attribution — which keeps the attribution itself out of the sender's
 * visible text even when that text happens to open with the same words.
 */
function attributionStart(children: Node[]): number {
  let tail = '';
  for (let at = children.length - 1; at >= 0; at--) {
    tail = nodeText(children[at]!) + tail;
    if (tail.length > ATTRIBUTION_SCAN_MAX_CHARS) return -1;
    if (at === 0) return -1;
    const text = tail.trim();
    if (text && isAttributionLine(text)) return at;
  }
  return -1;
}

/** Thunderbird's class for the citation-prefix line (re #448). */
const CITATION_PREFIX_CLASS_RE = /moz-cite-prefix/i;

/**
 * True when `element` holds no text of the sender's ahead of the quoted
 * material it carries (re #448).
 *
 * A `<blockquote>` and a `gmail_quote`/`yahoo_quoted` div hold the quoted
 * message by construction — this always returns true for those. Thunderbird's
 * `moz-cite-prefix` div does not: it names the attribution line, and a reply
 * typed above the citation is written into it ahead of that line (see the
 * ticket body of #448). Such a div starts the fold only once its own leading
 * content — up to the first child that itself marks a quote start — is blank
 * or reads as an attribution; otherwise it is left out of the fold and the
 * search continues with the quoted material inside or after it.
 */
function startsAtTheCitation(element: Element): boolean {
  if (element.tagName !== 'DIV' || !CITATION_PREFIX_CLASS_RE.test(element.getAttribute('class') ?? '')) {
    return true;
  }
  let lead = '';
  for (const child of Array.from(element.childNodes)) {
    if (isQuoteStartNode(child)) break;
    lead += nodeText(child);
  }
  const text = lead.trim();
  return text === '' || isAttributionLine(text);
}

/**
 * True for a node that itself marks the start of quoted material: a nested
 * `<blockquote>`, a `gmail_quote`/`yahoo_quoted`/`moz-cite-prefix` div that
 * itself starts at the citation (`startsAtTheCitation`), an
 * attribution/citation-introducer line, or a plain wrapper element whose
 * own first meaningful child is itself one of those markers. Used by
 * `splitLeadingFreshContent` to find where genuinely quoted content begins
 * among a candidate's own children (re #292) — distinct from
 * `isQuoteOrEmptyNode`, which also matches whitespace/`<br>`/`<hr>`
 * separators that carry no marker value of their own.
 *
 * The wrapper case (re #292 follow-up, thread t3366) covers Thunderbird's
 * and Apple Mail's `<div>Am ... schrieb ...:<br><blockquote type="cite">
 * ...</blockquote></div>` shape when that div is itself further wrapped
 * together with the fresh reply text inside one more containing element
 * (e.g. a `moz-forward-container` or an unclassed compose-body div) — the
 * attribution line and the following `<blockquote>` are direct children of
 * an inner `<div>` that carries no recognized class of its own, so neither
 * the `BLOCKQUOTE` tag check nor the classed-`DIV` check above sees them
 * without looking one level inside that inner div.
 */
function isQuoteStartNode(node: Node): boolean {
  if (node.nodeType === Node.ELEMENT_NODE) {
    const el = node as Element;
    if (isQuoteElementNode(el) && startsAtTheCitation(el)) return true;
  }
  if (isAttributionNode(node)) return true;
  return isQuoteWrapperNode(node);
}

/**
 * True when `node` is a plain element (no marker class/tag of its own)
 * whose first meaningful child — skipping only whitespace-only text and
 * `<br>`/`<hr>` separators, never a `<blockquote>` or classed quote div,
 * since those ARE the meaningful content being looked for — is itself a
 * `<blockquote>`, a classed quote div, or an attribution line. One level
 * of unwrapping only: this targets the specific "attribution + blockquote
 * bundled together in one further wrapping div" shape (re #292 follow-up),
 * not an open-ended recursive search that could mistake an ordinary
 * fresh-content wrapper for a quote.
 */
function isQuoteWrapperNode(node: Node): boolean {
  if (node.nodeType !== Node.ELEMENT_NODE) return false;
  const first = firstMeaningfulChild(node as Element);
  if (!first) return false;
  if (first.nodeType === Node.ELEMENT_NODE) {
    const fe = first as Element;
    if (isQuoteElementNode(fe) && startsAtTheCitation(fe)) return true;
  }
  return isAttributionNode(first);
}

/**
 * The first child of `el` that is not a whitespace-only text node and not
 * a `<br>`/`<hr>` separator, or null when `el` has no such child. Used by
 * `isQuoteWrapperNode` to find the node whose own identity decides whether
 * `el` wraps quoted content — unlike `isQuoteOrEmptyNode`, this does NOT
 * skip a `<blockquote>` or a classed quote div, because those are exactly
 * the markers being searched for, not separators to skip past.
 */
function firstMeaningfulChild(el: Element): Node | null {
  for (const c of Array.from(el.childNodes)) {
    if (c.nodeType === Node.TEXT_NODE) {
      if (!(c.nodeValue?.trim())) continue;
      return c;
    }
    if (c.nodeType === Node.ELEMENT_NODE) {
      const ce = c as Element;
      if (ce.tagName === 'BR' || ce.tagName === 'HR') continue;
      return c;
    }
  }
  return null;
}

/**
 * Split fresh (non-quoted) content that some mail clients nest as CHILDREN
 * of the matched quote element itself back out as preceding siblings, so it
 * renders unfolded (re #292).
 *
 * Some Gmail composition paths — when the cursor ends up positioned inside
 * the quoted `<blockquote>` while the user types a top-posted reply — place
 * the new reply text as children of the outer `<blockquote>` ahead of the
 * attribution line and the nested quote, rather than as siblings preceding
 * it. `findFirstQuotedRegion` still matches that outer `<blockquote>` (a tag
 * match short-circuits before any class check), and every guard in
 * `collapseQuotedRegions` — the forward trailing-sibling sweep (#32/#49) and
 * the backward introducer sweep (#234) — inspects only the candidate's
 * SIBLINGS, never its own descendants. Left alone, the entire element,
 * fresh text included, is swept into `<details>` as one opaque block.
 *
 * Scoped to the candidate's direct children only, and only the LEADING run
 * before the first child that is itself an `isQuoteStartNode` marker — this
 * mirrors, one level down, the top-level rule that only a single contiguous
 * trailing quoted region collapses. A plain `<blockquote>text</blockquote>`
 * with no such marker child (the overwhelmingly common shape) has no
 * boundary to find, so it is left untouched and folds atomically exactly as
 * before this function existed.
 *
 * When no single child matches `isQuoteStartNode`, the boundary falls back
 * to `attributionStart` (re #448): Thunderbird spreads its "Am ... schrieb
 * ...:" attribution over a text node, a `mailto:` anchor and the trailing
 * colon, none of which reads as an attribution on its own the way
 * `isQuoteStartNode` tests each child in isolation.
 */
function splitLeadingFreshContent(candidate: Element): void {
  const parent = candidate.parentNode;
  if (!parent) return;
  const children = Array.from(candidate.childNodes);
  let marker = -1;
  for (let i = 0; i < children.length; i++) {
    if (isQuoteStartNode(children[i]!)) {
      marker = i;
      break;
    }
  }
  const boundaryIdx = marker > 0 ? marker : attributionStart(children);
  // No boundary found, or it is already the first child: nothing fresh
  // precedes the quote inside the candidate.
  if (boundaryIdx <= 0) return;
  const leading = children.slice(0, boundaryIdx);
  // Whitespace/<br>/<hr> only ahead of the marker is not fresh content —
  // leave the candidate untouched rather than relocating inert separators.
  if (!leading.some((n) => !isQuoteOrEmptyNode(n))) return;
  for (const n of leading) {
    parent.insertBefore(n, candidate);
  }
}

/** Outlook desktop's reply/forward separator: a paragraph border above the header block. */
const OUTLOOK_RULE_STYLE_RE =
  /border-top\s*:\s*solid\s+#(?:e1e1e1|b5c4df)\s+1(?:\.0+)?pt/i;
/** A bold `Label:` element: the header paragraph's field names. */
const BOLD_LABEL_RE = /^[^\s:][^:]{0,24}:$/;

/** True when `el` is OWA's header container (`divRplyFwdMsg`, by id or class). */
function isOwaHeaderMarker(el: Element): boolean {
  if (el.id.toLowerCase() === 'divrplyfwdmsg') return true;
  return Array.from(el.classList).some((c) => c.toLowerCase() === 'divrplyfwdmsg');
}

/**
 * True when `el` is Outlook desktop's header block: a div drawn with the
 * `border-top:solid #E1E1E1 1.0pt` rule (`#B5C4DF` in older versions) that
 * holds the bold `Label:` header paragraph.
 */
function isDesktopHeaderMarker(el: Element): boolean {
  if (el.tagName !== 'DIV') return false;
  if (!OUTLOOK_RULE_STYLE_RE.test(el.getAttribute('style') ?? '')) return false;
  return Array.from(el.querySelectorAll('b, strong')).some((b) =>
    BOLD_LABEL_RE.test((b.textContent ?? '').replace(/[\s ]+/g, ' ').trim()),
  );
}

/** True when `node` can be skipped when judging what comes first in an element. */
function isIgnorableNode(node: Node): boolean {
  if (node.nodeType === Node.TEXT_NODE) return !node.nodeValue?.trim();
  if (node.nodeType !== Node.ELEMENT_NODE) return true;
  const el = node as Element;
  if (el.tagName === 'BR' || el.tagName === 'HR') return true;
  return !el.textContent?.trim() && !el.querySelector('img');
}

/**
 * The element that opens the quoted original in an Outlook reply, or null
 * (re #547).
 *
 * Only Outlook's own markup counts: OWA's `divRplyFwdMsg` container, and
 * Outlook desktop's bordered header-block div. HTML without those markers and
 * plain text are never folded by this rule, so a sender's own "Von: / Datum:
 * / Betreff:" list stays visible. A marker with no text of the sender's
 * before it (a bare forward) is not folded either, so the message keeps
 * something to read.
 *
 * The returned node is the outermost element that begins with the marker, so
 * the fold takes the marker's wrappers with it.
 */
function findOutlookMarker(root: ParentNode): Element | null {
  if (!root.querySelectorAll) return null;
  let marker: Element | null = null;
  for (const el of Array.from(root.querySelectorAll('div'))) {
    if (isOwaHeaderMarker(el) || isDesktopHeaderMarker(el)) {
      marker = el;
      break;
    }
  }
  if (marker === null) return null;
  let top: Element = marker;
  for (;;) {
    const parent: Element | null = top.parentElement;
    if (parent === null || parent === root) break;
    let alone = true;
    for (let b = top.previousSibling; b !== null; b = b.previousSibling) {
      if (!isIgnorableNode(b)) {
        alone = false;
        break;
      }
    }
    if (!alone) break;
    top = parent;
  }
  const walker = document.createTreeWalker(root as Node, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    if (!(top.compareDocumentPosition(n) & Node.DOCUMENT_POSITION_PRECEDING)) continue;
    if (n.nodeValue?.trim()) return top;
  }
  return null;
}

/**
 * Fold the Outlook marker block `top` and everything after it, to the end of
 * the message, behind the quoted-history chip (re #547). A rule directly
 * above the block opens the quote with it.
 */
function foldFromMarker(top: Node, root: ParentNode): void {
  const owner = top.ownerDocument!;
  const details = owner.createElement('details');
  details.setAttribute('class', 'herold-quoted');
  const summary = owner.createElement('summary');
  summary.setAttribute('aria-label', 'Show trimmed content');
  details.appendChild(summary);

  let start: Node = top;
  for (let prev = top.previousSibling; prev !== null; prev = prev.previousSibling) {
    if (prev.nodeType === Node.TEXT_NODE && !prev.nodeValue?.trim()) continue;
    if (prev.nodeType === Node.ELEMENT_NODE && (prev as Element).tagName === 'HR') {
      start = prev;
      continue;
    }
    break;
  }
  top.parentNode!.insertBefore(details, start);
  let n: Node | null = start;
  while (n !== null && n !== details) {
    const after: Node | null = n.nextSibling;
    details.appendChild(n);
    n = after;
  }
  // Everything after the block, at this level and at every wrapper above it.
  let level: Node | null = details;
  while (level !== null && level !== (root as Node)) {
    let next: Node | null = level.nextSibling;
    while (next !== null) {
      const after: Node | null = next.nextSibling;
      details.appendChild(next);
      next = after;
    }
    level = level.parentNode;
  }
}

/**
 * The node that opens the quoted original in a reply that carries Outlook's
 * plain separator line (`-----Ursprüngliche Nachricht-----` and its
 * localized siblings) followed by a Von/Gesendet/An/Betreff header block, or
 * null (re #547).
 *
 * The separator must be a line of its own (an element's text, or a line of
 * a text node) and the header block must follow it; text of the sender's
 * must precede it. A text node holding the sender's last lines and the
 * separator is split at the separator line.
 */
function findOutlookSeparator(root: ParentNode): Node | null {
  const walker = document.createTreeWalker(root as Node, NodeFilter.SHOW_TEXT);
  let seenText = false;
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    const value = n.nodeValue ?? '';
    let offset = 0;
    for (const line of value.split('\n')) {
      const lineStart = offset;
      offset += line.length + 1;
      if (!OUTLOOK_SEPARATOR_LINE_RE.test(line)) {
        if (line.trim()) seenText = true;
        continue;
      }
      // The header block is read from the text that follows the line.
      let rest = value.slice(offset);
      const probe = document.createTreeWalker(root as Node, NodeFilter.SHOW_TEXT);
      probe.currentNode = n;
      for (let m = probe.nextNode(); m && rest.length < 1500; m = probe.nextNode()) {
        rest += ' ' + (m.nodeValue ?? '');
      }
      if (!seenText || !startsWithOutlookHeaderBlock(rest)) {
        continue;
      }
      let sepNode: Node = n;
      if (lineStart > 0) sepNode = (n as Text).splitText(lineStart);
      let top: Node = sepNode;
      for (;;) {
        const parent: Node | null = top.parentNode;
        if (parent === null || parent === root) break;
        let alone = true;
        for (let b = top.previousSibling; b !== null; b = b.previousSibling) {
          if (!isIgnorableNode(b)) {
            alone = false;
            break;
          }
        }
        if (!alone) break;
        top = parent;
      }
      return top;
    }
  }
  return null;
}

function collapseQuotedRegions(root: ParentNode): void {
  // Outlook's own reply markup opens the quoted original (re #547). It folds
  // when no container-style quote region comes first; a region that holds or
  // precedes the marker is handled by the container logic below.
  const outlookMarker: Node | null = findOutlookMarker(root) ?? findOutlookSeparator(root);
  if (outlookMarker !== null) {
    const firstRegion = findFirstQuotedRegion(root);
    const regionFirst =
      firstRegion !== null &&
      (firstRegion.contains(outlookMarker) ||
        Boolean(firstRegion.compareDocumentPosition(outlookMarker) & Node.DOCUMENT_POSITION_FOLLOWING));
    if (!regionFirst) {
      foldFromMarker(outlookMarker, root);
      return;
    }
  }
  // Find the first quoted region that itself starts at the citation (re
  // #448): a `moz-cite-prefix` div whose own leading content is the
  // sender's text names the attribution line rather than bounding a quote,
  // so it is passed over and the search continues with the next quoted
  // region in document order — typically the `<blockquote>` the div
  // precedes — instead of folding the sender's text away with it.
  //
  // `splitLeadingFreshContent` only ever runs on the DOCUMENT'S first
  // quoted region (re #448 compound-leak follow-up): its "leading children
  // are the sender's fresh text" assumption holds only there. Once a
  // region has been passed over, everything reached afterwards is already
  // inside or past quoted material — a nested reply-before-quote shape
  // (re #292) inside that later candidate is itself historical, not fresh,
  // and must fold with the rest of the candidate rather than being lifted
  // out as if newly written.
  //
  // Being the first-found region is necessary but not sufficient (re #448
  // second follow-up): a region can BE the first quoted element found and
  // still already be inside quoted material, when it sits nested inside an
  // ancestor that is itself introduced by a citation (`<p>reply</p><div><p>
  // Le 15 septembre... a ecrit:</p><blockquote>...` — the candidate here is
  // the blockquote, the first and only match, but the paragraph ahead of it
  // WITHIN THE SAME div is the outer level's attribution, so the
  // blockquote's own children are the correspondent's words, not the
  // sender's).
  //
  // The discriminator is STRUCTURAL, not how much text precedes the
  // candidate somewhere in the document (re #448 third follow-up — an
  // unrelated paragraph placed ahead of the ORIGINAL ticket's own
  // `moz-cite-prefix` div wrongly vetoed that div's own, genuinely fresh,
  // leading text under a whole-document position rule; see
  // `isBeneathACitation`'s doc comment). Failing this check folds the
  // candidate exactly as found, unsplit, with no further pass-over search.
  const passedOver: Element[] = [];
  let atTheFirstRegion = true;
  let candidate: Element | null = findFirstQuotedRegion(root, passedOver);
  while (candidate) {
    const mayHoldTheSendersText = atTheFirstRegion && !isBeneathACitation(candidate);
    atTheFirstRegion = false;
    if (!mayHoldTheSendersText) break;
    splitLeadingFreshContent(candidate);
    if (startsAtTheCitation(candidate)) break;
    passedOver.push(candidate);
    candidate = findFirstQuotedRegion(root, passedOver);
  }
  if (!candidate) return;

  // Guard: only collapse when the quoted region is truly trailing. Walk
  // past the contiguous block of quote-or-empty siblings that would be
  // absorbed with the candidate. Reaching a signature-delimiter node ends
  // the guard successfully: from there to the end of the message is a
  // signature block, which folds away with the quote unconditionally (re
  // #234), mirroring the plain-text contract (quoted.ts splitQuotedText)
  // that a signature block runs to the end of the message. Reaching
  // anything else non-quote-or-empty means genuine fresh content follows
  // and the quote must stay expanded.
  let probe: Node | null = candidate.nextSibling;
  let foundSignature = false;
  while (probe !== null) {
    if (isSignatureDelimiterNode(probe)) {
      foundSignature = true;
      break;
    }
    if (!isQuoteOrEmptyNode(probe)) break;
    probe = probe.nextSibling;
  }
  if (!foundSignature && probe !== null) {
    // Fresh content follows the quoted group — leave it expanded.
    return;
  }

  // The rest of the document above the element the citation sits in counts
  // too (re #448 second follow-up): a client that wraps the citation and
  // its quote in a container of their own (Thunderbird's
  // `moz-forward-container`, for one) leaves a bottom-posted reply OUTSIDE
  // that container, where the sibling walk above -- scoped to the
  // candidate's own parent -- never reaches it. Continue the same walk up
  // the ancestor chain, one level of wrapper at a time, vetoing the fold on
  // readable text found after each wrapper WITHOUT absorbing it: that text
  // sits outside the element the fold is about to move, so it stays where
  // it is if the fold goes ahead.
  let wrapper: Node | null = candidate.parentNode;
  while (wrapper !== null) {
    const above: Node | null = wrapper.parentNode;
    if (above === null) break;
    let next: Node | null = wrapper.nextSibling;
    while (next !== null) {
      if (!foundSignature) {
        if (isSignatureDelimiterNode(next)) {
          foundSignature = true;
        } else if (!isQuoteOrEmptyNode(next)) {
          return;
        }
      }
      next = next.nextSibling;
    }
    wrapper = above;
  }

  const owner = candidate.ownerDocument!;
  const details = owner.createElement('details');
  details.setAttribute('class', 'herold-quoted');
  const summary = owner.createElement('summary');
  // The visible label ("···" / "Hide trimmed content") is supplied by the
  // CSS ::before pseudo-element so that it toggles with the details[open]
  // state without JavaScript. The textContent must be empty; setting it to
  // the label text caused "···Show trimmed content" / "Hide trimmed
  // contentShow trimmed content" to appear (both the pseudo-element text
  // and the node text rendered side-by-side).
  summary.setAttribute('aria-label', 'Show trimmed content');
  details.appendChild(summary);

  // Backward sweep: fold a citation-introducer line preceding the quote
  // into the collapsed region too (re #234). Skips whitespace-only /
  // empty siblings first, using the SAME isQuoteOrEmptyNode predicate the
  // forward sweep above uses -- real mail clients (Thunderbird and
  // essentially every other client) serialize a newline text node between
  // block-level tags ("<p>...wrote:</p>\n<blockquote>..."), unlike
  // compose.svelte.ts's own zero-whitespace output. Without this skip the
  // introducer's immediate previous sibling is that whitespace text node,
  // not the introducer paragraph, and the introducer is missed entirely.
  // At most one non-empty node is inspected, matching the plain-text
  // contract of at most one attribution line per citation.
  let introducer: Node | null = candidate.previousSibling;
  while (introducer !== null && isQuoteOrEmptyNode(introducer)) {
    introducer = introducer.previousSibling;
  }
  if (introducer === null || !isAttributionNode(introducer)) {
    introducer = null;
  }

  candidate.parentNode?.insertBefore(details, introducer ?? candidate);
  if (introducer !== null) {
    // Walk forward from the introducer to the candidate, absorbing it and
    // every node in between (the whitespace/empty siblings the backward
    // skip just walked past) into the collapsed region, in source order.
    let n: Node | null = introducer;
    while (n !== null && n !== candidate) {
      const after: Node | null = n.nextSibling;
      details.appendChild(n);
      n = after;
    }
  }
  details.appendChild(candidate);

  // Absorb trailing siblings: quote-or-empty nodes as before — quoted
  // history sometimes continues outside the first <blockquote> with an
  // attribution div or a <hr>. Once a signature-delimiter node is reached,
  // absorb it and every remaining sibling unconditionally (re #234): the
  // signature block runs to the end of the message regardless of its own
  // content (the addressee's name, postal address, etc. are all real text
  // that would otherwise fail the quote-or-empty check).
  let next = details.nextSibling;
  let inSignature = false;
  while (next) {
    if (!inSignature) {
      if (isSignatureDelimiterNode(next)) {
        inSignature = true;
      } else if (!isQuoteOrEmptyNode(next)) {
        break;
      }
    }
    const after = next.nextSibling;
    details.appendChild(next);
    next = after;
  }
}

/**
 * Returns true for nodes that should be swept into the collapsed
 * <details> region alongside the first quoted block:
 *  - whitespace-only text nodes
 *  - <br> and <hr> elements (separators with no text content)
 *  - additional quoted blocks (<blockquote>, gmail_quote-class divs) that
 *    themselves start at the citation (`startsAtTheCitation`, re #448) — a
 *    `moz-cite-prefix` div carrying the sender's own leading text is NOT
 *    quote-or-empty, so it is never silently swept in as a sibling
 *  - structurally empty elements (no visible text content)
 *
 * Returns false for elements with substantive non-quoted text so
 * that fresh reply content (e.g. a bottom-posted reply after a
 * blockquote as Apple Mail emits) remains visible outside the
 * collapsed region.
 */
function isQuoteOrEmptyNode(node: Node): boolean {
  if (node.nodeType === Node.TEXT_NODE) {
    return !(node.nodeValue?.trim());
  }
  if (node.nodeType !== Node.ELEMENT_NODE) return false;
  const el = node as Element;
  if (el.tagName === 'BR' || el.tagName === 'HR') return true;
  if (isQuoteElementNode(el)) return startsAtTheCitation(el);
  // An element whose visible text is entirely whitespace is empty.
  return !(el.textContent?.trim());
}

/**
 * True when `node`'s full text content, trimmed, is exactly the RFC 3676
 * signature delimiter ("-- " or "--") — e.g. compose.svelte.ts's own
 * `<p>-- </p>`. Marks the start of a trailing signature block, which folds
 * into the collapsed quoted region (re #234).
 */
function isSignatureDelimiterNode(node: Node): boolean {
  if (node.nodeType === Node.TEXT_NODE) {
    return SIG_DELIM_RE.test((node.nodeValue ?? '').trim());
  }
  if (node.nodeType !== Node.ELEMENT_NODE) return false;
  return SIG_DELIM_RE.test(((node as Element).textContent ?? '').trim());
}

/**
 * True when `node`'s full text content, trimmed, is an auto-generated
 * citation-introducer line (re #234) rather than genuine new text. Shared
 * with the plain-text heuristic in quoted.ts so both render paths fold the
 * same set of introducer shapes.
 */
function isAttributionNode(node: Node): boolean {
  if (node.nodeType === Node.TEXT_NODE) {
    return isAttributionLine((node.nodeValue ?? '').trim());
  }
  if (node.nodeType !== Node.ELEMENT_NODE) return false;
  return isAttributionLine(((node as Element).textContent ?? '').trim());
}

/**
 * True when `candidate` is already beneath a citation somewhere up its own
 * ancestor chain (re #448 third follow-up).
 *
 * A citation-prefix div (`moz-cite-prefix`) is exempt from this check
 * outright (re #451): such a div NAMES the attribution line for the quote
 * that follows it — a label — rather than being a container a preceding
 * citation can HOLD the way a `<blockquote>` or a `gmail_quote`/
 * `yahoo_quoted` div can. Reading an ordinary preceding paragraph as
 * disqualifying such a div's own leading content is exactly the false
 * positive this ticket reports: "On the anniversary, my grandmother always
 * wrote:" ahead of a genuine `moz-cite-prefix` div folded the whole div,
 * sender's text included, because the walk treated the div as contained by
 * that unrelated paragraph — and the same false fold happens when the
 * paragraph is itself a genuine attribution the SENDER wrote, e.g. "Am
 * 19.09.26 um 09:00 schrieb Bob:", ahead of the sender's own later,
 * unrelated citation div: that paragraph does not introduce THIS div
 * either. A citation-prefix div's own leading content is still
 * independently checked by `startsAtTheCitation`/
 * `splitLeadingFreshContent` — this exemption only removes an EXTERNAL
 * paragraph's ability to veto that check before it runs.
 *
 * For every other candidate (`<blockquote>`, `gmail_quote`/`yahoo_quoted`
 * divs — genuine quote CONTAINERS), the test walks from `candidate` up
 * through its ancestors; at each level, it scans EVERY preceding sibling
 * (not just the nearest non-empty one) for an `isQuoteStartNode` match (re
 * #451 second finding): a real fresh paragraph the sender interleaved
 * between a citation and the quote it introduces must not shield the quote
 * from being recognised as beneath that citation — `<p>On Mon, Alice
 * wrote:</p><p>Prose of my own in between.</p><blockquote><p>What Alice
 * wrote above her own quote.</p><div class="moz-cite-prefix">...
 * schrieb...:</div><blockquote>The oldest message.</blockquote></blockquote>`
 * has the OUTER `<blockquote>` as the sole top-level candidate; checking
 * only its nearest preceding sibling ("Prose of my own in between.", which
 * is not an attribution) missed the real "On Mon, Alice wrote:" one
 * sibling further back, and let "What Alice wrote above her own quote." —
 * itself the correspondent's own words, not the current sender's — leak
 * out ahead of the fold via `splitLeadingFreshContent`'s ordinary lift.
 * Scanning the whole sibling run at each level closes this without
 * touching the `moz-cite-prefix` exemption above or the shared
 * `isAttributionLine` regex. If ANY sibling at any level qualifies, it is
 * the citation introducing the level `candidate` sits inside, and
 * everything `candidate` carries — however deeply nested — is treated as
 * the correspondent's own words: `<p>reply</p><div><p>Le 15 septembre...
 * a ecrit:</p><blockquote><p>Q5i</p>...` has the inner `<blockquote>` as
 * the sole candidate `findFirstQuotedRegion` matches, but the paragraph
 * immediately ahead of it INSIDE THE SAME `<div>` is the outer level's
 * attribution, so `splitLeadingFreshContent` must not treat the
 * blockquote's own children as fresh.
 *
 * This walks ANCESTRY, not document position: an unrelated paragraph that
 * merely happens to sit earlier in the document, outside anything that
 * introduces `candidate`, does not disqualify `candidate`'s own leading
 * children (re #448 fourth follow-up: a whole-document "does anything
 * precede candidate" predecessor of this function failed exactly this
 * case) — though for a `moz-cite-prefix` candidate the exemption above
 * already makes that moot. Scanning every sibling at a level still stops
 * at that level's own start (the loop only rises to the PARENT once the
 * sibling chain is exhausted); it never crosses into a different level's
 * siblings by itself.
 */
function isBeneathACitation(candidate: Element): boolean {
  if (
    candidate.tagName === 'DIV' &&
    CITATION_PREFIX_CLASS_RE.test(candidate.getAttribute('class') ?? '')
  ) {
    return false;
  }
  let cur: Node = candidate;
  for (;;) {
    const parent: Node | null = cur.parentNode;
    if (parent === null) return false;
    let back: Node | null = cur.previousSibling;
    while (back !== null) {
      if (!isQuoteOrEmptyNode(back) && isQuoteStartNode(back)) return true;
      back = back.previousSibling;
    }
    cur = parent;
  }
}

/**
 * The first quoted region in document order, `passedOver` elements aside
 * (re #448) — `collapseQuotedRegions` passes over a candidate whose own
 * leading content fails `startsAtTheCitation` and asks for the next one.
 */
function findFirstQuotedRegion(root: ParentNode, passedOver: Element[] = []): Element | null {
  // Walk in document order; the first match wins.
  const walker = root.querySelectorAll
    ? root.querySelectorAll('blockquote, div, hr')
    : null;
  if (!walker) return null;
  for (const el of walker) {
    if (passedOver.includes(el)) continue;
    if (isQuoteElementNode(el)) return el;
  }
  return null;
}

/**
 * Server-emitted internalize placeholder (REQ-EXTIMG-BG-INTERNAL-41).
 * The selector matches the literal prefix of extimg.PlaceholderDataURI
 * only -- never a generic data: selector -- so user-supplied bodies
 * cannot leverage this style for their own data URIs. Sized to a
 * visible gray box so the user opening an image-heavy email sees
 * *where* the images will land while the worker drains, instead of
 * the 1x1 transparent GIF collapsing the layout and orphaning the
 * "Bilder werden verarbeitet" banner.
 *
 * Only injected into the iframe stylesheet when the caller confirms this
 * specific message is still `InternalizePending` (see `wrapInIframeDocument`).
 * A prefix-only `img[src^=...]` selector cannot tell "herold's own pending
 * placeholder" from "a real, already-internalized image that happens to
 * start with the same bytes" (a minimal transparent tracking-pixel GIF is a
 * near-universal byte pattern many ESPs reuse verbatim), so gating on the
 * message's own state is what keeps genuine tracking pixels from being
 * forced into 96px-tall gray blocks after internalizing finishes (issue #160).
 */
const INTERNALIZE_PLACEHOLDER_CSS = `img[src^="${INTERNALIZE_PLACEHOLDER_PREFIX}"] {
    display: block;
    min-height: 6em;
    width: 100%;
    max-width: 100%;
    background: #f4f4f4;
  }`;

/**
 * Wrap the sanitised body in a minimal HTML document with an inline CSP
 * and base styles. The iframe sandbox + same-origin parent combination
 * means `'self'` in the CSP refers to the suite origin where the image
 * proxy lives.
 */
function wrapInIframeDocument(body: string, internalizePending: boolean): string {
  const csp =
    "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; font-src 'self';";
  // The "Hide trimmed content" label is supplied by the iframe's CSS
  // ::before pseudo-element rather than a JS-rendered string, so we
  // interpolate the translation here at sanitize-time. CSS string
  // values escape with backslash-hex; this label is plain ASCII once
  // the translation is fetched, so we just pass the raw text in
  // double quotes after JSON-escaping any embedded quote characters.
  const hideLabel = JSON.stringify(t('mail.trimmed.hide'));
  return `<!doctype html>
<html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="${csp}"><style>
  html, body { margin: 0; padding: 0; }
  body {
    font-family: 'IBM Plex Sans', system-ui, -apple-system, 'Segoe UI', sans-serif;
    font-size: 16px;
    line-height: 1.5;
    color: #161616;
    background: #ffffff;
    word-wrap: break-word;
    /* Establishes a block formatting context so the bottom margin of the
       last body child (e.g. a trailing <p>'s default UA margin) stays
       inside body's own border box instead of collapsing through it.
       Without this, body.scrollHeight under-reports the true content
       height by the collapsed margin and the parent HtmlBody.svelte
       iframe is sized too short, clipping the last line (issue #158). */
    display: flow-root;
  }
  @media (prefers-color-scheme: dark) {
    body { color: #f4f4f4; background: #161616; }
  }
  a { color: #0f62fe; }
  img { max-width: 100%; height: auto; }
  ${internalizePending ? INTERNALIZE_PLACEHOLDER_CSS : ''}
  blockquote {
    border-left: 3px solid #c6c6c6;
    margin: 0 0 0 8px;
    padding: 0 0 0 12px;
    color: #525252;
  }
  pre { white-space: pre-wrap; word-break: break-word; }
  /* A concatenated text/plain part promoted into htmlBody (re #258 —
     e.g. a forwarder's own note ahead of a forwarded HTML original) is
     wrapped in this class by emailHtmlBody so it reads in the same
     proportional font as the rest of the message body. A bare <pre>
     (or <code>) genuinely authored in real HTML content — an actual
     code sample — is intentionally left out of this rule and stays
     monospace via the browser/UA default, per the maintainer's rule
     that fixed-width only applies where explicitly requested. */
  pre.herold-plain-part {
    font-family: inherit;
    white-space: pre-wrap;
    word-break: break-word;
  }
  table { border-collapse: collapse; max-width: 100%; }
  details.herold-quoted { margin-top: 8px; }
  details.herold-quoted > summary {
    cursor: pointer;
    list-style: none;
    display: inline-block;
    padding: 2px 12px;
    margin-bottom: 8px;
    background: #f4f4f4;
    color: #525252;
    border-radius: 16px;
    font-size: 14px;
  }
  details.herold-quoted > summary::-webkit-details-marker { display: none; }
  details.herold-quoted > summary::before { content: "···"; letter-spacing: 1px; }
  details.herold-quoted[open] > summary { background: #e0e0e0; }
  details.herold-quoted[open] > summary::before { content: ${hideLabel}; letter-spacing: normal; }
  @media (prefers-color-scheme: dark) {
    details.herold-quoted > summary { background: #393939; color: #c6c6c6; }
    details.herold-quoted[open] > summary { background: #525252; }
  }
  /* Divider between concatenated top-level htmlBody parts (re #258
     follow-up): a labeled rule so a forwarder's note and the forwarded
     original no longer read as one continuous message. Injected as
     trusted markup by emailHtmlBody (types.ts), never derived from
     message content. */
  .herold-part-separator {
    display: flex;
    align-items: center;
    gap: 12px;
    margin: 20px 0;
    color: #525252;
    font-size: 13px;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.05em;
  }
  .herold-part-separator::before,
  .herold-part-separator::after {
    content: "";
    flex: 1;
    height: 1px;
    background: #c6c6c6;
  }
  @media (prefers-color-scheme: dark) {
    .herold-part-separator { color: #c6c6c6; }
    .herold-part-separator::before,
    .herold-part-separator::after { background: #525252; }
  }
</style></head><body>${body}</body></html>`;
}
