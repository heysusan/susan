import {
  addInput, addStep, addTransition, connect, editField, editInput, editMap, editTransition, formatMap, isInLoopBody, parseMap,
  removeInput, removeStep, removeTransition, renameStep, setConversation, StepAlreadyExistsError, TRACK_SESSION,
  UnknownStepError, type Workflow,
} from './workflow';

const base: Workflow = {
  meta: { name: 'demo' },
  inputs: [],
  initial: 'build',
  steps: {
    build: { type: 'parallel', parallel: ['lint', 'test'], on_success: 'loop', on_failure: 'failed' },
    lint: { type: 'step', command: 'echo lint', on_success: 'loop' },
    test: { type: 'step', command: 'echo test' },
    loop: { type: 'for_each', items: '["a"]', body: ['work', 'check'], on_complete: 'review' },
    work: { type: 'step', command: 'echo work', on_success: 'check' },
    check: { type: 'step', command: 'echo ok', transitions: [{ when: 'x', goto: 'work' }, { goto: 'review' }], on_success: 'review' },
    review: { type: 'agent', provider: 'claude', prompt: 'p', conversation: {}, on_success: 'done' },
    next: { type: 'agent', provider: 'claude', conversation: { continue_from: 'review' }, on_success: 'done' },
    done: { type: 'terminal', status: 'success' },
    failed: { type: 'terminal', status: 'failure' },
  },
};

describe('renameStep', () => {
  it('updates every kind of reference and keeps the position', () => {
    const next = renameStep(base, 'work', 'process');
    expect(Object.keys(next.steps).indexOf('process')).toBe(Object.keys(base.steps).indexOf('work'));
    expect(next.steps['work']).toBeUndefined();
    expect(next.steps['loop']?.['body']).toEqual(['process', 'check']);
    expect(next.steps['check']?.['transitions']).toEqual([{ when: 'x', goto: 'process' }, { goto: 'review' }]);
  });

  it('follows the initial step and the resumed session', () => {
    expect(renameStep(base, 'build', 'start').initial).toBe('start');
    expect(renameStep(base, 'review', 'analysis').steps['next']?.['conversation']).toEqual({ continue_from: 'analysis' });
  });

  it('does not modify its input', () => {
    const before = JSON.stringify(base);
    renameStep(base, 'work', 'process');
    expect(JSON.stringify(base)).toBe(before);
  });

  it('refuses a name already taken and an unknown step', () => {
    expect(() => renameStep(base, 'work', 'check')).toThrow(StepAlreadyExistsError);
    expect(() => renameStep(base, 'nope', 'x')).toThrow(UnknownStepError);
  });
});

describe('removeStep', () => {
  it('removes links, list items, resumed sessions and transitions that point to the step', () => {
    const next = removeStep(base, 'work');
    expect(next.steps['work']).toBeUndefined();
    expect(next.steps['loop']?.['body']).toEqual(['check']);
    expect(next.steps['check']?.['transitions']).toEqual([{ goto: 'review' }]);
    expect(removeStep(base, 'review').steps['next']?.['conversation']).toEqual({});
  });

  it('cleans the lists of a step whose own link pointed to the removed step', () => {
    const wf: Workflow = { ...base, steps: { ...base.steps, loop: { ...base.steps['loop']!, on_complete: 'work' } } };
    const loop = removeStep(wf, 'work').steps['loop']!;
    expect(loop['on_complete']).toBeUndefined();
    expect(loop['body']).toEqual(['check']);
  });

  it('drops an emptied transitions list and moves the initial step', () => {
    const wf = removeStep(removeStep(base, 'review'), 'work');
    expect(wf.steps['check']?.['transitions']).toBeUndefined();
    expect(removeStep(base, 'build').initial).toBe('lint');
  });
});

describe('connect', () => {
  it('sets on_success, on_complete for a loop, on_failure on demand', () => {
    expect(connect(base, 'lint', 'done', 'success').steps['lint']?.['on_success']).toBe('done');
    expect(connect(base, 'loop', 'done', 'success').steps['loop']?.['on_complete']).toBe('done');
    expect(connect(base, 'lint', 'failed', 'failure').steps['lint']?.['on_failure']).toBe('failed');
  });

  it('leaves a terminal step alone', () => {
    expect(connect(base, 'done', 'lint', 'success')).toBe(base);
  });
});

describe('editField', () => {
  it('stores numbers as numbers and lists as lists, and removes an emptied field', () => {
    const wf = editField(editField(editField(base, 'lint', 'timeout', '30'), 'build', 'parallel', 'a, b ,'), 'loop', 'max_iterations', '5');
    expect(wf.steps['lint']?.['timeout']).toBe(30);
    expect(wf.steps['build']?.['parallel']).toEqual(['a', 'b']);
    expect(wf.steps['loop']?.['max_iterations']).toBe(5);
    expect(editField(wf, 'lint', 'timeout', '').steps['lint']).not.toHaveProperty('timeout');
  });

  it('keeps an expression as text', () => {
    expect(editField(base, 'loop', 'max_iterations', '{{.inputs.n}}').steps['loop']?.['max_iterations']).toBe('{{.inputs.n}}');
  });

  it('makes prompt and prompt_file exclusive', () => {
    const withFile = editField({ ...base, steps: { ...base.steps, review: { type: 'agent', prompt_file: 'p.md' } } }, 'review', 'prompt', 'hello');
    expect(withFile.steps['review']).toEqual({ type: 'agent', prompt: 'hello' });
    expect(editField(withFile, 'review', 'prompt_file', 'q.md').steps['review']).toEqual({ type: 'agent', prompt_file: 'q.md' });
  });
});

describe('maps', () => {
  it('gives values their type and keeps templates and malformed JSON as text', () => {
    expect(parseMap('a=1\nb={{.inputs.x}}\nc=true\nd={"k":1}\ne={"bad')).toEqual({ a: 1, b: '{{.inputs.x}}', c: true, d: { k: 1 }, e: '{"bad' });
    expect(parseMap('  \nno equals')).toBeUndefined();
  });

  it('round-trips through formatMap and sets or removes the field', () => {
    const wf = editMap(base, 'review', 'options', 'model=sonnet\ndangerously_skip_permissions=true');
    expect(wf.steps['review']?.['options']).toEqual({ model: 'sonnet', dangerously_skip_permissions: true });
    expect(formatMap({ model: 'sonnet', n: 2 })).toBe('model=sonnet\nn=2');
    expect(editMap(wf, 'review', 'options', '').steps['review']).not.toHaveProperty('options');
  });
});

describe('conversation', () => {
  it('tracks, resumes or clears the session', () => {
    expect(setConversation(base, 'lint', TRACK_SESSION).steps['lint']?.['conversation']).toEqual({});
    expect(setConversation(base, 'lint', 'review').steps['lint']?.['conversation']).toEqual({ continue_from: 'review' });
    expect(setConversation(base, 'review', '').steps['review']).not.toHaveProperty('conversation');
  });
});

describe('transitions', () => {
  it('adds, edits and removes a transition, and drops the empty list', () => {
    let wf = addTransition(base, 'lint');
    expect(wf.steps['lint']?.['transitions']).toEqual([{ goto: 'build' }]);
    wf = editTransition(editTransition(wf, 'lint', 0, 'when', 'x == 1'), 'lint', 0, 'goto', 'done');
    expect(wf.steps['lint']?.['transitions']).toEqual([{ goto: 'done', when: 'x == 1' }]);
    expect(editTransition(wf, 'lint', 0, 'when', '').steps['lint']?.['transitions']).toEqual([{ goto: 'done' }]);
    expect(removeTransition(wf, 'lint', 0).steps['lint']).not.toHaveProperty('transitions');
  });

  it('shows which steps belong to a loop body', () => {
    expect(isInLoopBody(base, 'work')).toBe(true);
    expect(isInLoopBody(base, 'lint')).toBe(false);
  });
});

describe('inputs', () => {
  it('adds, types the default, stores the enum under validation and removes', () => {
    let wf = addInput(addInput(base));
    expect(wf.inputs.map((i) => i.name)).toEqual(['input1', 'input2']);
    wf = editInput(editInput(wf, 0, 'type', 'integer'), 0, 'default', '3');
    expect(wf.inputs[0]?.default).toBe(3);
    wf = editInput(wf, 1, 'enum', 'dev, prod');
    expect(wf.inputs[1]?.['validation']).toEqual({ enum: ['dev', 'prod'] });
    expect(editInput(wf, 1, 'enum', '').inputs[1]).not.toHaveProperty('validation');
    expect(editInput(editInput(wf, 0, 'required', true), 0, 'required', false).inputs[0]).not.toHaveProperty('required');
    expect(removeInput(wf, 0).inputs.map((i) => i.name)).toEqual(['input2']);
  });
});

describe('addStep', () => {
  it('adds a step and refuses a duplicate', () => {
    expect(addStep(base, 'extra').steps['extra']).toEqual({ type: 'step', command: '' });
    expect(() => addStep(base, 'lint')).toThrow(StepAlreadyExistsError);
  });
});
