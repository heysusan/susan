import { flameOf } from './flame';
import type { Run, Step } from './run';

const t = (s: number) => new Date(Date.UTC(2026, 10, 16, 17, 0, s));
const step = (name: string, start: number | null, end: number | null, status: Step['status'] = 'completed'): Step => ({
  name, status, startedAt: start === null ? null : t(start), finishedAt: end === null ? null : t(end),
});
const run = (steps: Step[], over: Partial<Run> = {}): Run => ({
  id: 'r1', workflow: 'ask', project: 'local', workflowReadable: true, status: 'completed', startedAt: t(0), finishedAt: t(30), steps, ...over,
});

describe('flameOf', () => {
  it('spans the real time of the run, with the run on row 0 and its steps below', () => {
    const flame = flameOf(run([step('plan', 1, 5), step('build', 5, 20)]), t(60));
    expect(flame.start).toEqual(t(0));
    expect(flame.end).toEqual(t(30));
    expect(flame.rows).toBe(2);
    expect(flame.bars.map((b) => [b.step.name, b.row, b.depth])).toEqual([['plan', 1, 1], ['build', 1, 1]]);
  });

  it('puts the steps of a sub-workflow one row below the steps of the workflow', () => {
    const flame = flameOf(run([step('call', 1, 20), step('check/lint', 2, 8), step('check/test', 8, 19), step('ship', 21, 25)]), t(60));
    expect(flame.bars.map((b) => [b.step.name, b.row])).toEqual([['call', 1], ['check/lint', 2], ['check/test', 2], ['ship', 1]]);
    expect(flame.rows).toBe(3);
  });

  it('gives two overlapping steps of one level two rows, and moves the deeper levels down', () => {
    const flame = flameOf(run([step('a', 1, 10), step('b', 5, 12), step('c', 11, 15), step('sub/x', 2, 3)]), t(60));
    expect(flame.bars.map((b) => [b.step.name, b.row])).toEqual([['a', 1], ['b', 2], ['c', 1], ['sub/x', 3]]);
    expect(flame.rows).toBe(4);
  });

  it('draws a running step up to now, and a step left open by a finished run up to its end', () => {
    expect(flameOf(run([step('build', 5, null, 'running')], { status: 'running', finishedAt: null }), t(40)).bars[0]).toMatchObject({ end: t(40), open: true });
    expect(flameOf(run([step('build', 5, null, 'running')]), t(40)).bars[0]).toMatchObject({ end: t(30), open: true });
  });

  it('draws no step without a start, and lists it apart', () => {
    const flame = flameOf(run([step('plan', 1, 5), step('ship', null, null, 'pending')]), t(60));
    expect(flame.bars.map((b) => b.step.name)).toEqual(['plan']);
    expect(flame.untimed.map((s) => s.name)).toEqual(['ship']);
  });

  it('widens the span to a step outside the times of the run', () => {
    const flame = flameOf(run([step('late', 25, 40)]), t(60));
    expect(flame.end).toEqual(t(40));
  });
});
