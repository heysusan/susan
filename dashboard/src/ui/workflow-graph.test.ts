// @vitest-environment node
import { SAMPLE } from '../application/workflow-editor';
import type { Workflow } from '../domain/workflow';
import { legendDots, toDot } from './workflow-graph';
import { STYLE } from './workflow-editor-style';

const HEX = /#(?:[0-9a-fA-F]{6}|[0-9a-fA-F]{3})\b(?![\w-])/;
const node = (dot: string, name: string): string => dot.split('\n').find((l) => l.startsWith(`"${name}" [`)) ?? '';
const classOf = (line: string): string[] => /class="([^"]*)"/.exec(line)?.[1]?.split(' ') ?? [];

const wf: Workflow = {
  meta: {},
  inputs: [],
  initial: 'build',
  steps: {
    build: { type: 'parallel', parallel: ['lint'], on_success: 'loop', on_failure: 'failed' },
    lint: { type: 'step', transitions: [{ when: 'x == 1', goto: 'done' }, { goto: 'done' }] },
    loop: { type: 'for_each', body: ['lint'], on_complete: 'done' },
    done: { type: 'terminal', status: 'success' },
    failed: { type: 'terminal', status: 'failure' },
  },
};

describe('toDot', () => {
  it('draws one node per step and one edge per link', () => {
    const dot = toDot(SAMPLE, 'start');
    expect(dot).toContain('"start" [shape=box');
    expect(dot).toContain('"done" [shape=oval');
    expect(dot).toContain('"start" -> "done" [color=');
  });

  it('draws each kind of link with its own look and label', () => {
    const dot = toDot(wf, 'lint');
    expect(dot).toContain('"build" -> "lint" [style=dotted');
    expect(dot).toContain('label="branche"');
    expect(dot).toContain('"loop" -> "lint" [style=dotted');
    expect(dot).toContain('label="corps"');
    expect(dot).toContain('"build" -> "failed" [style=dashed');
    expect(dot).toMatch(/"lint" -> "done" \[style=dashed[^\]]*label="x == 1"\]/);
  });

  it('gives every edge the class edge', () => {
    const lines = toDot(wf, 'lint').split('\n').filter((l) => l.includes(' -> '));
    expect(lines.length).toBeGreaterThan(0);
    for (const line of lines) {
      expect(classOf(line)).toContain('edge');
    }
  });

  it('marks the selected step with the class node-selected and gives the failing terminal its own shape', () => {
    const dot = toDot(wf, 'lint');
    expect(classOf(node(dot, 'lint'))).toContain('node-selected');
    expect(classOf(node(dot, 'build'))).not.toContain('node-selected');
    expect(dot).toContain('"failed" [shape=doubleoval');
  });

  it('writes no hexadecimal color in the graph or in the legend', () => {
    expect(toDot(wf, 'lint')).not.toMatch(HEX);
    expect(toDot(wf, 'build', { build: 'completed', lint: 'failed', loop: 'running', done: 'pending' })).not.toMatch(HEX);
    for (const dot of legendDots()) {
      expect(dot).not.toMatch(HEX);
    }
  });

  it('quotes names that carry DOT syntax', () => {
    const dot = toDot({ ...SAMPLE, initial: 'a"b', steps: { 'a"b': { type: 'step', on_success: 'a"b' } } }, 'a"b');
    expect(dot).toContain('"a\\"b" -> "a\\"b"');
  });
});

describe('legendDots', () => {
  it('has one graph for each of the ten roles and four links', () => {
    expect(legendDots()).toHaveLength(14);
  });
});

describe('toDot with the state of the steps of a run', () => {
  const run = { build: 'completed', ship: 'failed' } as const;
  const flow: Workflow = {
    meta: {}, inputs: [], initial: 'build',
    steps: { build: { type: 'step', on_success: 'ship' }, ship: { type: 'step', on_success: 'done' }, done: { type: 'terminal', status: 'success' } },
  };

  it('puts the state in the label of a step, and keeps the name of the step as the id of the node', () => {
    const dot = toDot(flow, 'ship', run);
    expect(dot).toMatch(/"build" \[[^\]]*label="build  ✓"\]/);
    expect(dot).toMatch(/"ship" \[[^\]]*label="ship  ✕"\]/);
    expect(dot).toContain('"build" -> "ship"');
  });

  it('gives each step the class of what became of it in the run', () => {
    const states = { build: 'completed', ship: 'failed', done: 'running' } as const;
    const dot = toDot(flow, '', states);
    expect(classOf(node(dot, 'build'))).toContain('node-ok');
    expect(classOf(node(dot, 'ship'))).toContain('node-err');
    expect(classOf(node(dot, 'done'))).toContain('node-running');
    expect(classOf(node(toDot(flow, '', { build: 'pending' }), 'build'))).toContain('node-pending');
  });

  it('gives no state class nor state label to the steps the run did not reach', () => {
    const line = node(toDot(flow, 'build', run), 'done');
    expect(line).not.toMatch(/label=/);
    for (const cls of ['node-ok', 'node-err', 'node-running', 'node-pending']) {
      expect(classOf(line)).not.toContain(cls);
    }
  });

  it('keeps the selected step marked as selected, next to its state', () => {
    const cls = classOf(node(toDot(flow, 'build', run), 'build'));
    expect(cls).toContain('node-selected');
    expect(cls).toContain('node-ok');
  });

  it('changes nothing for a run that has no step yet, or when there is no run', () => {
    expect(toDot(flow, 'build', {})).toBe(toDot(flow, 'build'));
  });
});

describe('the sheet of the editor', () => {
  it.each(['node-ok', 'node-err', 'node-running', 'node-pending', 'node-selected', 'edge'])('colors the class %s with a --pos-* token', (cls) => {
    expect(STYLE).toMatch(new RegExp(`\\.${cls}(?![\\w-])[^{}]*\\{[^}]*var\\(--pos-`));
  });
});
