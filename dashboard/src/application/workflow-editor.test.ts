import { addStep, StepAlreadyExistsError, type Workflow } from '../domain/workflow';
import { NotAWorkflowError } from './errors';
import { SAMPLE, WorkflowEditor } from './workflow-editor';
import type { DraftStore, WorkflowCodec } from './workflow-ports';

/** Codec de test : le « YAML » est le JSON du modèle, ce qui suffit pour vérifier que l'éditeur le tient à jour. */
const codec: WorkflowCodec = {
  parse: (text) => {
    if (text === 'not a workflow') {
      throw new NotAWorkflowError('no-states');
    }
    return JSON.parse(text) as Workflow;
  },
  dump: (workflow) => JSON.stringify(workflow),
};

describe('WorkflowEditor', () => {
  it('starts on the initial step with the YAML of the sample', () => {
    const editor = new WorkflowEditor(codec);
    expect(editor.current.selected).toBe('start');
    expect(editor.current.yaml).toBe(JSON.stringify(SAMPLE));
  });

  it('emits the new state after an edit and after a selection', () => {
    const editor = new WorkflowEditor(codec);
    const seen: string[] = [];
    editor.state$().subscribe((s) => seen.push(s.selected));
    editor.edit((w) => addStep(w, 'extra'));
    editor.select('extra');
    expect(seen).toEqual(['start', 'start', 'extra']);
    expect(editor.current.yaml).toContain('"extra"');
  });

  it('ignores the selection of an unknown step', () => {
    const editor = new WorkflowEditor(codec);
    editor.select('nope');
    expect(editor.current.selected).toBe('start');
  });

  it('falls back to the initial step when the selected one disappears', () => {
    const editor = new WorkflowEditor(codec);
    editor.edit((w) => addStep(w, 'extra'));
    editor.select('extra');
    editor.edit((w) => ({ ...w, steps: Object.fromEntries(Object.entries(w.steps).filter(([n]) => n !== 'extra')) }));
    expect(editor.current.selected).toBe('start');
  });

  it('leaves the state untouched when an edit throws', () => {
    const editor = new WorkflowEditor(codec);
    const before = editor.current;
    expect(() => editor.edit((w) => addStep(w, 'start'))).toThrow(StepAlreadyExistsError);
    expect(editor.current).toBe(before);
  });

  it('loads a workflow, and leaves the state untouched when the text is refused', () => {
    const editor = new WorkflowEditor(codec);
    editor.load(JSON.stringify({ ...SAMPLE, initial: 'done' }));
    expect(editor.current.selected).toBe('done');
    const before = editor.current;
    expect(() => editor.load('not a workflow')).toThrow(NotAWorkflowError);
    expect(editor.current).toBe(before);
  });
});

describe('history', () => {
  it('undoes and redoes edits, and tells whether it can', () => {
    const editor = new WorkflowEditor(codec);
    expect([editor.current.canUndo, editor.current.canRedo]).toEqual([false, false]);
    editor.edit((w) => addStep(w, 'one'));
    editor.edit((w) => addStep(w, 'two'));
    expect(Object.keys(editor.current.workflow.steps)).toEqual(['start', 'done', 'one', 'two']);
    editor.undo();
    expect(Object.keys(editor.current.workflow.steps)).toEqual(['start', 'done', 'one']);
    expect([editor.current.canUndo, editor.current.canRedo]).toEqual([true, true]);
    editor.redo();
    expect(Object.keys(editor.current.workflow.steps)).toEqual(['start', 'done', 'one', 'two']);
    expect(editor.current.canRedo).toBe(false);
  });

  it('forgets what could be redone after a new edit', () => {
    const editor = new WorkflowEditor(codec);
    editor.edit((w) => addStep(w, 'one'));
    editor.undo();
    editor.edit((w) => addStep(w, 'other'));
    expect(editor.current.canRedo).toBe(false);
  });

  it('does nothing to undo or redo with an empty history', () => {
    const editor = new WorkflowEditor(codec);
    const before = editor.current;
    editor.undo();
    editor.redo();
    expect(editor.current).toBe(before);
  });

  it('keeps the selection through undo, and falls back to the initial step if it vanished', () => {
    const editor = new WorkflowEditor(codec);
    editor.edit((w) => addStep(w, 'extra'));
    editor.select('extra');
    editor.undo();
    expect(editor.current.selected).toBe('start');
  });

  it('can undo a load and a reset', () => {
    const editor = new WorkflowEditor(codec);
    editor.edit((w) => addStep(w, 'extra'));
    editor.reset();
    expect(Object.keys(editor.current.workflow.steps)).toEqual(['start', 'done']);
    editor.undo();
    expect(Object.keys(editor.current.workflow.steps)).toContain('extra');
  });

  it('keeps at most 100 steps of history', () => {
    const editor = new WorkflowEditor(codec);
    for (let i = 0; i < 120; i++) {
      editor.edit((w) => addStep(w, `s${i}`));
    }
    let undone = 0;
    while (editor.current.canUndo) {
      editor.undo();
      undone++;
    }
    expect(undone).toBe(100);
  });
});

class MemoryDraft implements DraftStore {
  saved: string[] = [];
  constructor(private text: string | null = null) {}
  load(): string | null {
    return this.text;
  }
  save(yaml: string): void {
    this.text = yaml;
    this.saved.push(yaml);
  }
}

describe('draft', () => {
  it('saves the YAML after each change, undo included', () => {
    const drafts = new MemoryDraft();
    const editor = new WorkflowEditor(codec, SAMPLE, drafts);
    editor.edit((w) => addStep(w, 'extra'));
    editor.undo();
    expect(drafts.saved).toHaveLength(2);
    expect(drafts.load()).toBe(JSON.stringify(SAMPLE));
  });

  it('starts from the saved draft, and says so once', () => {
    const draft = JSON.stringify({ ...SAMPLE, initial: 'done' });
    const editor = new WorkflowEditor(codec, SAMPLE, new MemoryDraft(draft));
    expect(editor.current.selected).toBe('done');
    expect(editor.takeRestored()).toBe(true);
    expect(editor.takeRestored()).toBe(false);
  });

  it('starts from the sample when there is no draft', () => {
    const editor = new WorkflowEditor(codec, SAMPLE, new MemoryDraft());
    expect(editor.takeRestored()).toBe(false);
    expect(editor.current.selected).toBe('start');
  });

  it('ignores a draft that no longer reads as a workflow', () => {
    const editor = new WorkflowEditor(codec, SAMPLE, new MemoryDraft('not a workflow'));
    expect(editor.takeRestored()).toBe(false);
    expect(editor.current.workflow).toBe(SAMPLE);
  });

  it('lets an unexpected error through', () => {
    const broken: WorkflowCodec = { parse: () => { throw new RangeError('bug'); }, dump: codec.dump };
    expect(() => new WorkflowEditor(broken, SAMPLE, new MemoryDraft('x'))).toThrow(RangeError);
  });
});
