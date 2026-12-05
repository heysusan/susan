import type { AgentRequest } from './agent-request';
import { journalOf } from './journal';
import type { Run } from './run';

const t = (s: number) => new Date(Date.UTC(2026, 10, 16, 17, 0, s));
const base: Run = { id: 'r1', workflow: 'ask', project: 'local', workflowReadable: true, status: 'failed', startedAt: t(0), finishedAt: t(9), steps: [] };
const request = (over: Partial<AgentRequest> = {}): AgentRequest => ({
  id: 'r1/check', itemId: 'item-1', runId: 'r1', kind: 'decision', question: 'Quelle option choisir ?', options: ['A', 'B'], recommended: 'A',
  resumeStep: 'check', sequence: 1, state: 'answered', response: 'B', deadline: t(3600), overdue: false, ...over,
});
const kinds = (run: Run, requests: readonly AgentRequest[] = []) => journalOf(run, requests, t(60)).map((e) => e.kind);

describe('journalOf', () => {
  it('says that the operator sends no steps, between the start and the end of the run', () => {
    const entries = journalOf({ ...base, status: 'completed' }, [], t(60));
    expect(entries.map((e) => e.kind)).toEqual(['started', 'no-steps', 'finished']);
    expect(entries[1]).toMatchObject({ kind: 'no-steps', operator: true, at: null });
    expect(entries[2]).toMatchObject({ at: t(9), status: 'completed', suspended: null });
  });

  it('does not blame the operator for a run that no source names a project for', () => {
    expect(journalOf({ ...base, project: null }, [], t(60))[1]).toMatchObject({ kind: 'no-steps', operator: false });
  });

  it('lists each step in execution order with its duration, and the running one up to now', () => {
    const run: Run = {
      ...base, status: 'running', finishedAt: null,
      steps: [
        { name: 'plan', status: 'completed', startedAt: t(1), finishedAt: t(4) },
        { name: 'build', status: 'running', startedAt: t(4), finishedAt: null },
        { name: 'ship', status: 'pending', startedAt: null, finishedAt: null },
      ],
    };
    const entries = journalOf(run, [], t(10));
    expect(entries.map((e) => e.kind)).toEqual(['started', 'step', 'step', 'step']);
    expect(entries.slice(1)).toMatchObject([
      { at: t(1), durationMs: 3000, step: { name: 'plan' } },
      { at: t(4), durationMs: 6000, step: { name: 'build' } },
      { at: null, durationMs: null, step: { name: 'ship' } },
    ]);
  });

  it('places the questions of a suspended run before its end, by rank, at the time the run stopped', () => {
    const entries = journalOf(base, [request({ id: 'r1/b', sequence: 2 }), request(), request({ id: 'x', runId: 'other' })], t(60));
    expect(entries.map((e) => e.kind)).toEqual(['started', 'no-steps', 'question', 'question', 'finished']);
    expect(entries[2]).toMatchObject({ at: t(9), request: { id: 'r1/check' } });
    expect(entries[3]).toMatchObject({ request: { id: 'r1/b' } });
    expect(entries[4]).toMatchObject({ suspended: 'answered' });
  });

  it('gives no time to a question of a run whose end is unknown', () => {
    expect(journalOf({ ...base, status: 'running', finishedAt: null }, [request({ state: 'open', response: null })], t(60))[2]).toMatchObject({ kind: 'question', at: null });
  });

  it('shows the warnings of the stack at the start and why the run failed before awf', () => {
    const run: Run = { ...base, warnings: [{ service: 'db', feature: 'published_port', reason: 'r' }], failure: { reason: 'WorkspaceCloneFailed', message: 'm' } };
    const entries = journalOf(run, [], t(60));
    expect(entries.map((e) => e.kind)).toEqual(['started', 'warnings', 'failure', 'finished']);
    expect(entries[1]).toMatchObject({ at: t(0) });
    expect(entries[2]).toMatchObject({ at: t(9), failure: { reason: 'WorkspaceCloneFailed' } });
  });

  it('ends with the exit code and the tokens, after the messages the emitters lost', () => {
    const run: Run = { ...base, exitCode: 1, usage: { total: 1200, input: 800, output: 300, cache: 100 }, lostMessages: { agent: 2 } };
    const entries = journalOf(run, [], t(60));
    expect(kinds(run)).toEqual(['started', 'no-steps', 'lost', 'finished']);
    expect(entries[2]).toMatchObject({ lost: { agent: 2 } });
    expect(entries[3]).toMatchObject({ exitCode: 1, usage: { total: 1200, input: 800 } });
  });

  it('has no end while the run is not over', () => {
    expect(kinds({ ...base, status: 'running', finishedAt: null })).toEqual(['started', 'no-steps']);
  });

  it('puts the push after the steps, and shows a failed push there rather than as a failure before awf', () => {
    const run: Run = {
      ...base,
      steps: [{ name: 'init', status: 'failed', startedAt: t(1), finishedAt: t(2), output: 'Invalid input\n' }],
      push: { status: 'rejected', branch: 'feature/y', commit: 'ab12' },
      failure: { reason: 'BranchPushRejected', message: 'La forge a refusé le push de la branche feature/y' },
    };
    const entries = journalOf(run, [], t(60));
    expect(entries.map((e) => e.kind)).toEqual(['started', 'step', 'push', 'finished']);
    expect(entries[2]).toMatchObject({ kind: 'push', at: t(9), push: { branch: 'feature/y' }, failure: { reason: 'BranchPushRejected' } });
  });
});
