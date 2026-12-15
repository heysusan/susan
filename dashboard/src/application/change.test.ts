import { of, throwError, type Observable } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import type { ReviewRecord } from '../domain/review';
import type { Waiver, WaiverForm } from '../domain/waiver';
import type { ChangeGateway } from './change';
import { GatewayRejectedError } from './errors';

// No assertion of this file compares a text formatted by Intl: dates are YYYY-MM-DD strings of the server.

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./change');
beforeEach(async () => {
  M = await import('./change');
});

const RECORD: ReviewRecord = {
  run: 'egm-20261210-1',
  commit: '3f2a9c1d',
  status: 'revise',
  counts: { blocking: 1, nonBlocking: 0, nitpick: 0 },
  findings: [
    {
      reviewer: 'design',
      label: 'issue (blocking)',
      scope: 'design.md',
      finding: 'The CSV format is not given.',
      recommendation: 'Name the separator and the encoding.',
      rawSeverity: '',
      severity: 'blocking',
    },
  ],
};

/** Mirrors the server: 30 days at most, granted on 2026-12-15 (UTC). */
class InMemoryChangeGateway implements ChangeGateway {
  readonly reviews = new Map<string, ReviewRecord>([['item-1', RECORD]]);
  readonly unreadable = new Set<string>();
  readonly registry = new Map<string, Waiver[]>();

  review = (itemId: string): Observable<ReviewRecord> => {
    if (this.unreadable.has(itemId)) {
      return throwError(() => new GatewayRejectedError(422, 'review_unreadable'));
    }
    const found = this.reviews.get(itemId);
    return found === undefined ? throwError(() => new GatewayRejectedError(404, 'review_not_found')) : of(found);
  };

  waivers = (itemId: string): Observable<readonly Waiver[]> => of([...(this.registry.get(itemId) ?? [])]);

  grant = (itemId: string, form: WaiverForm): Observable<Waiver> => {
    if (form.days > 30) {
      return throwError(() => new GatewayRejectedError(400, 'invalid_waiver', null, { field: 'days' }));
    }
    const waiver: Waiver = {
      gate: form.gate,
      reason: form.reason,
      author: form.author,
      granted: '2026-12-15',
      expires: '2027-01-14',
      valid: true,
    };
    this.registry.set(itemId, [...(this.registry.get(itemId) ?? []), waiver]);
    return of(waiver);
  };
}

const FORM: WaiverForm = { gate: 'scope', reason: 'The scope check flags the generated client.', author: 'Grégory', days: 30 };

describe('ChangeBoard', () => {
  it('records a waiver, then lists it among the waivers of the change (Waiver recorded)', async () => {
    const gateway = new InMemoryChangeGateway();
    const board = new M.ChangeBoard(gateway);

    const granted = await board.grant('item-1', FORM);
    const listed = await board.waivers('item-1');

    expect(granted).toEqual({
      kind: 'granted',
      waiver: {
        gate: 'scope',
        reason: FORM.reason,
        author: 'Grégory',
        granted: '2026-12-15',
        expires: '2027-01-14',
        valid: true,
      },
    });
    expect(listed).toEqual([
      {
        gate: 'scope',
        reason: FORM.reason,
        author: 'Grégory',
        granted: '2026-12-15',
        expires: '2027-01-14',
        valid: true,
      },
    ]);
  });

  it('maps a 400 invalid_waiver to the refused field and records nothing (Duration refused)', async () => {
    const gateway = new InMemoryChangeGateway();
    const board = new M.ChangeBoard(gateway);

    const outcome = await board.grant('item-1', { ...FORM, days: 31 });

    expect(outcome).toEqual({ kind: 'refused', field: 'days' });
    expect(await board.waivers('item-1')).toEqual([]);
  });

  it('reads the review record of the item (Findings shown)', async () => {
    const board = new M.ChangeBoard(new InMemoryChangeGateway());

    expect(await board.review('item-1')).toEqual({ kind: 'loaded', record: RECORD });
  });

  it('gives none when the review is not found (No review)', async () => {
    const board = new M.ChangeBoard(new InMemoryChangeGateway());

    expect(await board.review('item-2')).toEqual({ kind: 'none' });
  });

  it('gives unreadable, not none, when the review record cannot be read (Unreadable review)', async () => {
    const gateway = new InMemoryChangeGateway();
    gateway.unreadable.add('item-1');
    const board = new M.ChangeBoard(gateway);

    expect(await board.review('item-1')).toEqual({ kind: 'unreadable' });
  });
});
