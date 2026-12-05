import { applyToRun, applyToRuns, durationMs, type Run } from './run';

const t = (s: number) => new Date(Date.UTC(2026, 9, 13, 9, 0, s));
const run: Run = { id: 'r1', workflow: 'wf', project: null, workflowReadable: false, status: 'running', startedAt: t(0), finishedAt: null, steps: [] };

describe('applyToRun', () => {
  it('adds a step then updates it, keeping its start', () => {
    const a = applyToRun(run, { type: 'step.changed', runId: 'r1', step: 'build', status: 'running', at: t(1) });
    const b = applyToRun(a, { type: 'step.changed', runId: 'r1', step: 'build', status: 'failed', at: t(5) });
    expect(b.steps).toEqual([{ name: 'build', status: 'failed', startedAt: t(1), finishedAt: t(5) }]);
  });

  it('does not fail the run when a step fails', () => {
    const r = applyToRun(run, { type: 'step.changed', runId: 'r1', step: 's', status: 'failed', at: t(2) });
    expect(r.status).toBe('running');
  });

  it('finishes the run', () => {
    expect(applyToRun(run, { type: 'run.finished', runId: 'r1', status: 'completed', at: t(9) })).toMatchObject({ status: 'completed', finishedAt: t(9) });
  });

  it('ignores events of another run', () => {
    expect(applyToRun(run, { type: 'run.finished', runId: 'other', status: 'failed', at: t(9) })).toBe(run);
  });
});

describe('applyToRuns', () => {
  it('inserts a started run first and ignores a duplicate', () => {
    const started = { type: 'run.started', runId: 'r2', workflow: 'w2', at: t(10) } as const;
    const list = applyToRuns([run], started);
    expect(list.map((r) => r.id)).toEqual(['r2', 'r1']);
    expect(applyToRuns(list, started)).toBe(list);
  });
});

describe('durationMs', () => {
  it('runs until now while unfinished, then until the end', () => {
    expect(durationMs(run, t(7))).toBe(7000);
    expect(durationMs({ ...run, finishedAt: t(3) }, t(7))).toBe(3000);
  });
});

describe('applyToRuns with a project', () => {
  it('creates the run of a started event with its project, or without one', () => {
    const withProject = applyToRuns([], { type: 'run.started', runId: 'a', workflow: 'wf', project: 'park', at: t(1) });
    expect(withProject[0]?.project).toBe('park');
    const without = applyToRuns([], { type: 'run.started', runId: 'b', workflow: 'wf', at: t(1) });
    expect(without[0]?.project).toBeNull();
  });
});
