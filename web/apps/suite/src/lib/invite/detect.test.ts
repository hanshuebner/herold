import { describe, it, expect } from 'vitest';
import type { EmailBodyPart } from '../mail/types';
import { candidateParts, detectInvites, isCalendarPart } from './detect';

function part(over: Partial<EmailBodyPart>): EmailBodyPart {
  return {
    partId: '1',
    blobId: 'b1',
    size: 100,
    type: 'text/plain',
    charset: null,
    disposition: null,
    name: null,
    cid: null,
    ...over,
  };
}

const ICS = (method: string, uid = 'u1', seq = 0): string =>
  [
    'BEGIN:VCALENDAR',
    `METHOD:${method}`,
    'BEGIN:VEVENT',
    `UID:${uid}`,
    `SEQUENCE:${seq}`,
    'DTSTART:20261215T130000Z',
    'SUMMARY:Review',
    'END:VEVENT',
    'END:VCALENDAR',
  ].join('\r\n');

describe('isCalendarPart', () => {
  it('matches text/calendar, application/ics and *.ics names', () => {
    expect(isCalendarPart({ type: 'text/calendar', name: null })).toBe(true);
    expect(isCalendarPart({ type: 'application/ics', name: null })).toBe(true);
    expect(isCalendarPart({ type: 'application/octet-stream', name: 'Invite.ICS' })).toBe(true);
    expect(isCalendarPart({ type: 'application/pdf', name: 'a.pdf' })).toBe(false);
  });
});

describe('candidateParts', () => {
  it('collects calendar parts once even when listed in several arrays', () => {
    const cal = part({ partId: '4', blobId: 'b4', type: 'text/calendar' });
    const ics = part({ partId: '5', blobId: 'b5', type: 'application/ics', name: 'invite.ics' });
    const txt = part({ partId: '3', blobId: 'b3' });
    const out = candidateParts({ attachments: [cal, ics], textBody: [txt, cal], htmlBody: [txt] });
    expect(out.map((p) => p.partId)).toEqual(['4', '5']);
  });
});

describe('detectInvites', () => {
  it('collapses the unnamed text/calendar + invite.ics pair into one invitation', async () => {
    const a = part({ partId: '4', blobId: 'b4', type: 'text/calendar' });
    const b = part({ partId: '5', blobId: 'b5', type: 'application/ics', name: 'invite.ics' });
    const r = await detectInvites('a1', [a, b], async () => ICS('REQUEST'));
    expect(r.invites).toHaveLength(1);
    expect(r.invites[0]?.part.partId).toBe('4');
    expect(r.failures).toHaveLength(0);
  });

  it('keeps invitations that differ in sequence or method', async () => {
    const a = part({ partId: '4', blobId: 'b4', type: 'text/calendar' });
    const b = part({ partId: '5', blobId: 'b5', type: 'text/calendar' });
    const texts: Record<string, string> = { b4: ICS('REQUEST', 'u1', 0), b5: ICS('REQUEST', 'u1', 1) };
    const r = await detectInvites('a1', [a, b], async (_acc, p) => texts[p.blobId as string] as string);
    expect(r.invites).toHaveLength(2);
  });

  it('reports unreadable parts once per identical size', async () => {
    const a = part({ partId: '4', blobId: 'b4', type: 'text/calendar', size: 30 });
    const b = part({ partId: '5', blobId: 'b5', type: 'application/ics', name: 'invite.ics', size: 30 });
    const r = await detectInvites('a1', [a, b], async () => 'not an ics');
    expect(r.invites).toHaveLength(0);
    expect(r.failures).toHaveLength(1);
  });

  it('reports a failed download as unreadable', async () => {
    const a = part({ partId: '4', blobId: 'b4', type: 'text/calendar' });
    const r = await detectInvites('a1', [a], async () => {
      throw new Error('HTTP 500');
    });
    expect(r.failures[0]?.reason).toBe('HTTP 500');
  });
});
