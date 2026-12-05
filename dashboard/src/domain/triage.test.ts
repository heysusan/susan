import type { Run } from './run';
import { triage } from './triage';

const t = (min: number) => new Date(Date.UTC(2026, 9, 28, 9, min, 0));
const now = t(120);
const run = (id: string, over: Partial<Run> = {}): Run => ({
  id, workflow: 'apply', project: 'park', workflowReadable: true, status: 'completed', startedAt: t(0), finishedAt: t(5), steps: [], ...over,
});
const failedStep = { name: 'test', status: 'failed' as const, startedAt: t(1), finishedAt: t(2) };

describe('triage', () => {
  it('has nothing to say when every run is healthy', () => {
    expect(triage([run('a'), run('b', { status: 'running', finishedAt: null, startedAt: t(118) })], now)).toEqual([]);
  });

  it('reports a failed run with the step that failed', () => {
    const [topic] = triage([run('a', { status: 'failed', steps: [failedStep] })], now);
    expect(topic).toMatchObject({ reason: 'failed', step: 'test' });
    expect(topic!.run.id).toBe('a');
  });

  it('drops a failure once a later run of the same workflow and project has succeeded', () => {
    const failed = run('old', { status: 'failed', startedAt: t(10) });
    const fixed = run('new', { startedAt: t(20) });
    expect(triage([fixed, failed], now)).toEqual([]);
    expect(triage([fixed, failed].map((r) => ({ ...r, project: r.id === 'new' ? 'dash' : 'park' })), now)).toHaveLength(1);
  });

  it('reports a running run whose step failed, before plain failures', () => {
    const blocked = run('live', { status: 'running', finishedAt: null, startedAt: t(100), steps: [failedStep] });
    const failed = run('dead', { workflow: 'other', status: 'failed', startedAt: t(110) });
    expect(triage([failed, blocked], now).map((x) => [x.run.id, x.reason])).toEqual([['live', 'step-failed'], ['dead', 'failed']]);
  });

  it('reports a run far slower than the usual duration of its workflow, only with enough history', () => {
    const history = [1, 2, 3].map((i) => run(`h${i}`, { startedAt: t(i * 10), finishedAt: t(i * 10 + 5) }));
    const slow = run('slow', { status: 'running', finishedAt: null, startedAt: t(60) });
    expect(triage([slow, ...history], now).map((x) => x.reason)).toEqual(['slow']);
    expect(triage([slow, history[0]!], now)).toEqual([]);
  });

  it('ignores cancelled runs', () => {
    expect(triage([run('c', { status: 'cancelled' })], now)).toEqual([]);
  });

  it('reports a lost run like a failed one, and drops it once a later run succeeded', () => {
    const lost = run('lost', { status: 'lost', startedAt: t(10), finishedAt: t(12) });
    expect(triage([lost], now).map((x) => [x.reason, x.step])).toEqual([['lost', null]]);
    const later = run('later', { startedAt: t(30), finishedAt: t(35) });
    expect(triage([lost, later], now)).toEqual([]);
  });

  it('does not report a run whose outcome is unknown: a trace cannot say it failed', () => {
    const traced = run('traced', { status: 'unknown', startedAt: t(10), finishedAt: t(12) });
    expect(triage([traced], now)).toEqual([]);
  });

  it('does not report a failed run that waits on an open question', () => {
    const waiting = run('ask', { status: 'failed', request: { id: 'q1', state: 'open' } });
    expect(triage([waiting], now)).toEqual([]);
  });

  it('does not report a failed run whose question was answered', () => {
    const answered = run('ask', { status: 'failed', request: { id: 'q1', state: 'answered' } });
    expect(triage([answered], now)).toEqual([]);
  });

  it('still reports a failed run without a question', () => {
    expect(triage([run('dead', { status: 'failed', request: null })], now).map((x) => x.reason)).toEqual(['failed']);
  });
});
