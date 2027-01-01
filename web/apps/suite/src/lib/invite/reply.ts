/**
 * iMIP REPLY construction and sending (REQ-CAL-20..22).
 *
 * The REPLY is a complete RFC 5322 message -- `multipart/alternative`
 * with a plain-text summary and a `text/calendar; method=REPLY` part --
 * uploaded as a blob, imported into Drafts with `Email/import`, and
 * submitted with `EmailSubmission/set` addressed to the organizer. Building
 * the whole message client-side keeps the `method` parameter on the
 * calendar part, which a structured `Email/set` body part cannot carry.
 */

import { jmap, strict } from '../jmap/client';
import { Capability, type Invocation } from '../jmap/types';
import { t } from '../i18n/i18n.svelte';
import { submissionRefusalMessage } from '../mail/compose-failure';
import type { Identity } from '../mail/types';
import type { ParsedInvite, Partstat } from './ics';

export type ReplyPartstat = Exclude<Partstat, 'NEEDS-ACTION' | 'DELEGATED'>;

const CRLF = '\r\n';

function icsEscape(s: string): string {
  return s.replace(/\\/g, '\\\\').replace(/;/g, '\\;').replace(/,/g, '\\,').replace(/\r?\n/g, '\\n');
}

/** Folds a content line at 75 octets (RFC 5545 3.1). */
function fold(line: string): string {
  const enc = new TextEncoder();
  if (enc.encode(line).length <= 75) return line;
  const out: string[] = [];
  let cur = '';
  let curBytes = 0;
  let limit = 75;
  for (const ch of line) {
    const b = enc.encode(ch).length;
    if (curBytes + b > limit) {
      out.push(cur);
      cur = '';
      curBytes = 0;
      limit = 74;
    }
    cur += ch;
    curBytes += b;
  }
  out.push(cur);
  return out.join(CRLF + ' ');
}

function utcStamp(d: Date): string {
  return d.toISOString().replace(/[-:]/g, '').replace(/\.\d{3}Z$/, 'Z');
}

function dtstartLine(invite: ParsedInvite): string {
  const compact = invite.startLocal.replace(/[-:]/g, '');
  if (invite.allDay) return `DTSTART;VALUE=DATE:${compact.slice(0, 8)}`;
  if (invite.tzid === 'UTC') return `DTSTART:${utcStamp(invite.start)}`;
  if (invite.tzid) return `DTSTART;TZID=${invite.tzid}:${compact}`;
  return `DTSTART:${compact}`;
}

export interface ReplyInput {
  invite: ParsedInvite;
  partstat: ReplyPartstat;
  /** The attendee address the reply is sent on behalf of. */
  attendeeEmail: string;
  attendeeName: string | null;
  now: Date;
}

/** The `text/calendar; method=REPLY` body (RFC 5546 3.2.3). */
export function buildReplyIcs(input: ReplyInput): string {
  const { invite, partstat, attendeeEmail, attendeeName, now } = input;
  const lines = [
    'BEGIN:VCALENDAR',
    'PRODID:-//herold//Suite//EN',
    'VERSION:2.0',
    'CALSCALE:GREGORIAN',
    'METHOD:REPLY',
    'BEGIN:VEVENT',
    `UID:${invite.uid}`,
    `SEQUENCE:${invite.sequence}`,
    `DTSTAMP:${utcStamp(now)}`,
    dtstartLine(invite),
  ];
  if (invite.recurrenceId) lines.push(`RECURRENCE-ID:${invite.recurrenceId}`);
  if (invite.summary) lines.push(`SUMMARY:${icsEscape(invite.summary)}`);
  if (invite.organizer) {
    const cn = invite.organizer.name ? `;CN="${invite.organizer.name.replace(/"/g, '')}"` : '';
    lines.push(`ORGANIZER${cn}:mailto:${invite.organizer.email}`);
  }
  const cn = attendeeName ? `;CN="${attendeeName.replace(/"/g, '')}"` : '';
  lines.push(`ATTENDEE${cn};PARTSTAT=${partstat}:mailto:${attendeeEmail}`);
  lines.push('END:VEVENT', 'END:VCALENDAR');
  return lines.map(fold).join(CRLF) + CRLF;
}

function bytesToBase64(bytes: Uint8Array): string {
  let bin = '';
  for (let i = 0; i < bytes.length; i += 0x8000) {
    bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  }
  return btoa(bin);
}

function base64Lines(text: string): string {
  const b64 = bytesToBase64(new TextEncoder().encode(text));
  const out: string[] = [];
  for (let i = 0; i < b64.length; i += 76) out.push(b64.slice(i, i + 76));
  return out.join(CRLF);
}

/** RFC 2047 encoded-word for header text that is not plain ASCII. */
export function encodeHeaderText(s: string): string {
  // eslint-disable-next-line no-control-regex
  if (/^[\x20-\x7e]*$/.test(s)) return s;
  // Split on code point boundaries so no encoded-word exceeds 75 chars.
  const words: string[] = [];
  let cur: number[] = [];
  const flush = (): void => {
    if (cur.length) words.push(`=?UTF-8?B?${bytesToBase64(Uint8Array.from(cur))}?=`);
    cur = [];
  };
  const enc = new TextEncoder();
  for (const ch of s) {
    const cb = Array.from(enc.encode(ch));
    if (cur.length + cb.length > 36) flush();
    cur.push(...cb);
  }
  flush();
  return words.join(' ');
}

function addrHeader(name: string | null, email: string): string {
  if (!name) return `<${email}>`;
  const enc = encodeHeaderText(name);
  const display = enc === name ? `"${name.replace(/["\\]/g, '')}"` : enc;
  return `${display} <${email}>`;
}

function randomToken(): string {
  const a = new Uint8Array(12);
  crypto.getRandomValues(a);
  return Array.from(a, (b) => b.toString(16).padStart(2, '0')).join('');
}

export interface ReplyMessageInput extends ReplyInput {
  fromEmail: string;
  fromName: string | null;
  toEmail: string;
  toName: string | null;
  /** Message-ID of the invitation message, for threading. */
  inReplyTo: string[] | null;
  references: string[] | null;
}

/** The full RFC 5322 REPLY message. */
export function buildReplyMessage(input: ReplyMessageInput): string {
  const { invite, partstat, now } = input;
  const summary = invite.summary || t('invite.untitled');
  const subject = t(`invite.reply.subject.${partstat}`, { summary });
  const human = t(`invite.reply.body.${partstat}`, {
    name: input.attendeeName || input.attendeeEmail,
    summary,
  });
  const domain = input.fromEmail.split('@')[1] ?? 'localhost';
  const boundary = `=_herold_${randomToken()}`;
  const headers: string[] = [
    `From: ${addrHeader(input.fromName, input.fromEmail)}`,
    `To: ${addrHeader(input.toName, input.toEmail)}`,
    `Subject: ${encodeHeaderText(subject)}`,
    `Date: ${now.toUTCString().replace('GMT', '+0000')}`,
    `Message-ID: <${randomToken()}@${domain}>`,
  ];
  if (input.inReplyTo?.length) {
    headers.push(`In-Reply-To: ${input.inReplyTo.map((m) => `<${m.replace(/^<|>$/g, '')}>`).join(' ')}`);
    const refs = [...(input.references ?? []), ...input.inReplyTo];
    headers.push(`References: ${refs.map((m) => `<${m.replace(/^<|>$/g, '')}>`).join(' ')}`);
  }
  headers.push(
    'MIME-Version: 1.0',
    `Content-Type: multipart/alternative; boundary="${boundary}"`,
  );
  const ics = buildReplyIcs(input);
  const body = [
    `--${boundary}`,
    'Content-Type: text/plain; charset=utf-8',
    'Content-Transfer-Encoding: base64',
    '',
    base64Lines(human + CRLF),
    `--${boundary}`,
    'Content-Type: text/calendar; charset=utf-8; method=REPLY',
    'Content-Transfer-Encoding: base64',
    '',
    base64Lines(ics),
    `--${boundary}--`,
    '',
  ];
  return headers.join(CRLF) + CRLF + CRLF + body.join(CRLF);
}

function args<T>(inv: Invocation | undefined): T {
  return (inv?.[1] ?? {}) as T;
}

export class ReplyError extends Error {}

export interface SendReplyContext {
  accountId: string;
  draftsMailboxId: string;
  sentMailboxId: string | null;
  identity: Identity;
}

/** Imports the REPLY into Drafts and submits it to the organizer. */
export async function sendReply(ctx: SendReplyContext, message: string, toEmail: string): Promise<void> {
  const blob = await jmap.uploadBlob({
    accountId: ctx.accountId,
    body: new Blob([message], { type: 'message/rfc822' }),
    type: 'message/rfc822',
  });
  const imported = await jmap.batch((b) => {
    b.call(
      'Email/import',
      {
        accountId: ctx.accountId,
        emails: {
          reply1: {
            blobId: blob.blobId,
            mailboxIds: { [ctx.draftsMailboxId]: true },
            keywords: { $draft: true, $seen: true },
          },
        },
      },
      [Capability.Mail],
    );
  });
  strict(imported.responses);
  const imp = args<{
    created?: Record<string, { id: string }>;
    notCreated?: Record<string, { description?: string; type?: string }>;
  }>(imported.responses[0]);
  const emailId = imp.created?.reply1?.id;
  if (!emailId) {
    const e = imp.notCreated?.reply1;
    throw new ReplyError(e?.description ?? e?.type ?? 'the reply could not be stored');
  }
  const onSuccessUpdate: Record<string, true | null> = {
    [`mailboxIds/${ctx.draftsMailboxId}`]: null,
    'keywords/$draft': null,
  };
  if (ctx.sentMailboxId) onSuccessUpdate[`mailboxIds/${ctx.sentMailboxId}`] = true;
  const submitted = await jmap.batch((b) => {
    b.call(
      'EmailSubmission/set',
      {
        accountId: ctx.accountId,
        create: {
          sub1: {
            emailId,
            identityId: ctx.identity.id,
            envelope: {
              mailFrom: { email: ctx.identity.email },
              rcptTo: [{ email: toEmail }],
            },
          },
        },
        onSuccessUpdateEmail: { '#sub1': onSuccessUpdate },
      },
      [Capability.Mail, Capability.Submission],
    );
  });
  strict(submitted.responses);
  const sub = args<{ notCreated?: Record<string, { description?: string; type?: string }> }>(
    submitted.responses[0],
  );
  const bad = sub.notCreated?.sub1;
  if (bad) {
    throw new ReplyError(submissionRefusalMessage({ ...bad, type: bad.type ?? 'the submission was refused' }));
  }
}
