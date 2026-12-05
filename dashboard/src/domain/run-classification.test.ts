import type { Run, RunStatus } from './run';
import { runCard, runFilter } from './run-classification';

const HOUR = 3_600_000;
const now = new Date(Date.UTC(2026, 10, 24, 12, 0, 0));
const ago = (hours: number) => new Date(now.getTime() - hours * HOUR);
const run = (over: Partial<Run> = {}): Run => ({
  id: 'r1', workflow: 'apply', project: 'park', workflowReadable: true, status: 'completed', startedAt: ago(3), finishedAt: ago(2), steps: [], ...over,
});
const failedStep = { name: 'test', status: 'failed' as const, startedAt: ago(3), finishedAt: ago(2) };

describe('run classification', () => {
  describe('Étape en échec dans un run en cours', () => {
    it('counts a running run with a failed step under « En cours » and keeps it out of « En échec »', () => {
      const live = run({ status: 'running', finishedAt: null, steps: [failedStep] });
      expect(runCard(live, now)).toBe('running');
      expect(runFilter(live)).toBe('running');
    });
  });

  describe('Run perdu', () => {
    it('counts a lost run started three hours ago under « En échec, 24 h » and the « En échec » filter', () => {
      const lost = run({ status: 'lost', startedAt: ago(3) });
      expect(runCard(lost, now)).toBe('failed');
      expect(runFilter(lost)).toBe('failed');
    });
  });

  describe('Run en échec qui porte une demande ouverte', () => {
    it('puts a failed run with an open request under « À répondre » only', () => {
      const asking = run({ status: 'failed', request: { id: 'q1', state: 'open' } });
      expect(runCard(asking, now)).toBe('request');
      expect(runFilter(asking)).toBe('request');
    });
  });

  describe('each row of the table', () => {
    it.each<[RunStatus, 'running' | 'failed' | 'done' | null]>([
      ['pending', 'running'],
      ['running', 'running'],
      ['completed', 'done'],
      ['failed', 'failed'],
      ['lost', 'failed'],
      ['cancelled', null],
      ['unknown', null],
    ])('classifies a %s run without request', (status, expected) => {
      const r = run({ status, finishedAt: status === 'pending' || status === 'running' ? null : ago(2) });
      expect(runCard(r, now)).toBe(expected);
      expect(runFilter(r)).toBe(expected);
    });

    it.each<RunStatus>(['pending', 'running', 'completed', 'failed', 'cancelled', 'lost', 'unknown'])(
      'puts a %s run with an open request under « À répondre »',
      (status) => {
        const r = run({ status, request: { id: 'q1', state: 'open' } });
        expect(runCard(r, now)).toBe('request');
        expect(runFilter(r)).toBe('request');
      },
    );

    it.each<RunStatus>(['pending', 'running', 'completed', 'failed', 'cancelled', 'lost', 'unknown'])(
      'leaves a %s run with an answered request under « Tous » only',
      (status) => {
        const r = run({ status, request: { id: 'q1', state: 'answered' } });
        expect(runCard(r, now)).toBeNull();
        expect(runFilter(r)).toBeNull();
      },
    );

    it('treats a null request as no request', () => {
      expect(runFilter(run({ status: 'failed', request: null }))).toBe('failed');
    });
  });

  describe('the 24 h window of the cards', () => {
    it.each<RunStatus>(['completed', 'failed', 'lost'])('counts a %s run started just inside ]now - 24 h, now]', (status) => {
      expect(runCard(run({ status, startedAt: new Date(now.getTime() - 24 * HOUR + 1) }), now)).not.toBeNull();
      expect(runCard(run({ status, startedAt: now }), now)).not.toBeNull();
    });

    it.each<RunStatus>(['completed', 'failed', 'lost'])('leaves out a %s run started 24 h ago or earlier, but keeps its filter', (status) => {
      const old = run({ status, startedAt: ago(24) });
      expect(runCard(old, now)).toBeNull();
      expect(runFilter(old)).not.toBeNull();
    });

    it('still counts a run started more than 24 h ago that is running', () => {
      expect(runCard(run({ status: 'running', finishedAt: null, startedAt: ago(30) }), now)).toBe('running');
    });
  });
});
