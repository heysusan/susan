import type { AgentRequest } from './agent-request';
import type { Run, Step } from './run';
import { sequenceOf } from './sequence';
import type { Workflow } from './workflow';

const t = (s: number) => new Date(Date.UTC(2026, 10, 16, 17, 0, s));
const step = (name: string, start: number | null, end: number | null, status: Step['status'] = 'completed'): Step => ({
  name, status, startedAt: start === null ? null : t(start), finishedAt: end === null ? null : t(end),
});
const workflow: Workflow = {
  meta: { name: 'apply' }, initial: 'clone',
  inputs: [{ name: 'agent', type: 'string', default: 'claude' }],
  steps: {
    clone: { type: 'step', command: 'git clone x', on_success: 'plan' },
    plan: { type: 'agent', provider: '{{.inputs.agent}}', on_success: 'check', on_failure: 'err' },
    review: { type: 'agent', provider: 'codex', agent: 'reviewer', on_success: 'check' },
    check: { type: 'call_workflow', workflow: 'gate', on_success: 'db', on_failure: 'err' },
    db: { type: 'step', command: 'nexus-exec postgres psql -c "select 1"', on_success: 'gate' },
    gate: { type: 'step', command: 'bash {{.awf.scripts_dir}}/tdd-gate.sh red', on_success: 'ask' },
    ask: { type: 'operation', operation: 'nexus.ask', on_success: 'done', on_failure: 'err' },
    loop: { type: 'for_each', body: ['clone'] },
    done: { type: 'terminal', status: 'success' },
    err: { type: 'terminal', status: 'failure' },
  },
};
const run = (steps: Step[], over: Partial<Run> = {}): Run => ({
  id: 'r1', workflow: 'apply', project: 'local', workflowReadable: true, status: 'failed', startedAt: t(0), finishedAt: t(60), exitCode: 1, steps, ...over,
});
const request = (over: Partial<AgentRequest> = {}): AgentRequest => ({
  id: 'r1/ask', itemId: 'i', runId: 'r1', kind: 'decision', question: 'Quelle option ?', options: ['A', 'B'], recommended: 'A',
  resumeStep: 'check', sequence: 1, state: 'answered', response: 'B', deadline: t(3600), overdue: false, ...over,
});
const shape = (r: Run, requests: readonly AgentRequest[] = [], wf: Workflow | null = workflow) =>
  sequenceOf(r, requests, wf).messages.map((m) => [m.kind, m.from, m.to, m.at]);

describe('sequenceOf', () => {
  it('takes the lifelines from the definition, for the steps the run executed only', () => {
    const seq = sequenceOf(run([step('clone', 1, 2), step('plan', 2, 10), step('gate/lint', 11, 12), step('db', 20, 21), step('gate', 22, 23)]), [], workflow);
    expect(seq.lifelines.map((l) => [l.id, l.kind, l.name])).toEqual([
      ['awf', 'awf', 'awf'],
      ['shell', 'shell', 'shell'],
      ['agent::{{.inputs.agent}}', 'agent', 'claude (entrée agent)'],
      ['workflow:gate', 'workflow', 'gate'],
      ['service:postgres', 'service', 'postgres'],
      ['script:tdd-gate.sh', 'script', 'tdd-gate.sh'],
    ]);
    expect(seq.lifelines[2]!.detail).toBe('entrée agent, défaut claude');
    expect(seq.definitionKnown).toBe(true);
  });

  it('names a named agent and its provider', () => {
    const seq = sequenceOf(run([step('review', 1, 2)]), [], workflow);
    expect(seq.lifelines[1]).toMatchObject({ kind: 'agent', name: 'reviewer (codex)' });
  });

  it('calls the actor of each step at its start and gets its result at its end, with the transition the run took', () => {
    const seq = sequenceOf(run([step('clone', 1, 2), step('plan', 2, 10, 'failed')]), [], workflow);
    expect(seq.messages.map((m) => [m.kind, m.from, m.to, m.at])).toEqual([
      ['start', 'awf', 'awf', t(0)],
      ['call', 'awf', 'shell', t(1)],
      ['return', 'shell', 'awf', t(2)],
      ['call', 'awf', 'agent::{{.inputs.agent}}', t(2)],
      ['return', 'agent::{{.inputs.agent}}', 'awf', t(10)],
      ['end', 'awf', 'awf', t(60)],
    ]);
    // clone mène à plan, que le run a exécuté ; plan en échec mène à err, que le run n'a pas atteint comme étape
    expect(seq.messages.flatMap((m) => (m.kind === 'return' ? [m.next] : []))).toEqual(['plan', null]);
  });

  it('orders the messages by time, the steps of a sub-workflow (named after it) inside the step that calls it', () => {
    const seq = sequenceOf(run([step('check', 10, 30), step('gate/lint', 11, 12)]), [], workflow);
    expect(seq.messages.map((m) => [m.kind, m.to, m.at])).toEqual([
      ['start', 'awf', t(0)],
      ['call', 'workflow:gate', t(10)],
      ['call', 'workflow:gate', t(11)],
      ['return', 'awf', t(12)],
      ['return', 'awf', t(30)],
      ['end', 'awf', t(60)],
    ]);
  });

  it('draws a control step as a message of awf to itself, and no step that never started', () => {
    const msgs = sequenceOf(run([step('loop', 1, 9), step('push', null, null, 'pending')]), [], workflow).messages;
    expect(msgs.filter((m) => m.kind === 'call' || m.kind === 'return').map((m) => [m.kind, m.from, m.to])).toEqual([['call', 'awf', 'awf']]);
  });

  it('puts the question after the operation that deposits it, the answer after the end, then the resumption', () => {
    const r = run([step('ask', 5, 6)], { resumedBy: { run: 'r2', requestedAt: t(300) } });
    const seq = sequenceOf(r, [request()], workflow);
    expect(seq.lifelines.map((l) => l.id)).toEqual(['person', 'awf', 'operation:nexus.ask']);
    expect(seq.messages.map((m) => [m.kind, m.from, m.to, m.at])).toEqual([
      ['start', 'awf', 'awf', t(0)],
      ['call', 'awf', 'operation:nexus.ask', t(5)],
      ['return', 'operation:nexus.ask', 'awf', t(6)],
      ['question', 'operation:nexus.ask', 'person', null],
      ['end', 'awf', 'awf', t(60)],
      ['answer', 'person', 'awf', null],
      ['resume', 'awf', 'awf', t(300)],
    ]);
    expect(seq.messages.at(-1)).toMatchObject({ kind: 'resume', run: 'r2', step: 'check' });
  });

  it('has awf ask the person when the run kept no step, and draws no answer to an open question', () => {
    expect(shape(run([]), [request({ state: 'open', response: null })])).toEqual([
      ['start', 'awf', 'awf', t(0)],
      ['question', 'awf', 'person', null],
      ['end', 'awf', 'awf', t(60)],
    ]);
  });

  it('falls back on the steps alone when the definition cannot be read, and says so', () => {
    const seq = sequenceOf(run([step('clone', 1, 2)]), [], null);
    expect(seq.definitionKnown).toBe(false);
    expect(seq.lifelines.map((l) => [l.id, l.name])).toEqual([['awf', 'awf'], ['steps', 'étapes']]);
    expect(seq.unreached).toEqual([]);
  });

  it('lists the steps of the definition the run did not reach, apart, without the terminal states', () => {
    expect(sequenceOf(run([step('clone', 1, 2), step('plan', 2, 3)]), [], workflow).unreached).toEqual(['review', 'check', 'db', 'gate', 'ask', 'loop']);
    expect(sequenceOf(run([]), [], workflow).unreached).toEqual([]); // sans historique, rien ne dit ce qui n'a pas été atteint
  });

  it('starts a run that resumes another one by saying so', () => {
    expect(sequenceOf(run([], { resumes: { run: 'r0', from: 'check' } }), [], workflow).messages[0]).toMatchObject({ kind: 'start', resumes: { run: 'r0', from: 'check' } });
  });
});
