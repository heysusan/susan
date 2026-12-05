import { BehaviorSubject, type Observable } from 'rxjs';
import type { Workflow } from '../domain/workflow';
import { NotAWorkflowError, WorkflowSyntaxError } from './errors';
import type { DraftStore, WorkflowCodec } from './workflow-ports';

export interface EditorState {
  readonly workflow: Workflow;
  /** L'étape que le formulaire édite. */
  readonly selected: string;
  readonly yaml: string;
  readonly canUndo: boolean;
  readonly canRedo: boolean;
}

/** Workflow de départ : une étape qui mène à un terminal en succès. */
export const SAMPLE: Workflow = {
  meta: { name: 'mon-workflow', version: '1.0.0' },
  inputs: [],
  initial: 'start',
  steps: { start: { type: 'step', command: 'echo hello', on_success: 'done' }, done: { type: 'terminal', status: 'success' } },
};

const HISTORY_LIMIT = 100;

/**
 * Tient le workflow en cours d'édition, l'étape sélectionnée, le YAML qui en résulte et l'historique des modifications.
 * Une modification qui échoue (nom déjà pris, YAML illisible) lève et laisse l'état intact.
 * Le brouillon est enregistré à chaque modification et repris à la création, quand un `DraftStore` est fourni.
 */
export class WorkflowEditor {
  private past: Workflow[] = [];
  private future: Workflow[] = [];
  private readonly subject: BehaviorSubject<EditorState>;
  private draftRestored = false;

  constructor(private readonly codec: WorkflowCodec, workflow: Workflow = SAMPLE, private readonly drafts?: DraftStore) {
    const restored = this.restore();
    this.draftRestored = restored !== null;
    const start = restored ?? workflow;
    this.subject = new BehaviorSubject(this.stateOf(start, start.initial));
  }

  state$(): Observable<EditorState> {
    return this.subject.asObservable();
  }

  get current(): EditorState {
    return this.subject.value;
  }

  /** Vrai une seule fois, si le workflow affiché vient du brouillon enregistré par une session précédente. */
  takeRestored(): boolean {
    const restored = this.draftRestored;
    this.draftRestored = false;
    return restored;
  }

  select(name: string): void {
    if (this.current.workflow.steps[name] !== undefined) {
      this.subject.next(this.stateOf(this.current.workflow, name));
    }
  }

  edit(change: (workflow: Workflow) => Workflow): void {
    this.replace(change(this.current.workflow));
  }

  /** Remplace le workflow par celui du texte. Lève `WorkflowSyntaxError` ou `NotAWorkflowError`, sans rien changer. */
  load(yaml: string): void {
    this.replace(this.codec.parse(yaml), true);
  }

  /** Repart du workflow d'exemple. Cette modification s'annule comme les autres. */
  reset(): void {
    this.replace(SAMPLE, true);
  }

  undo(): void {
    const previous = this.past.pop();
    if (previous !== undefined) {
      this.future.push(this.current.workflow);
      this.show(previous);
    }
  }

  redo(): void {
    const next = this.future.pop();
    if (next !== undefined) {
      this.past.push(this.current.workflow);
      this.show(next);
    }
  }

  private replace(workflow: Workflow, selectInitial = false): void {
    const { workflow: before, selected } = this.current;
    this.past.push(before);
    if (this.past.length > HISTORY_LIMIT) {
      this.past.shift();
    }
    this.future = [];
    this.show(workflow, selectInitial ? workflow.initial : selected);
  }

  private show(workflow: Workflow, selected = this.current.selected): void {
    const state = this.stateOf(workflow, selected);
    this.drafts?.save(state.yaml);
    this.subject.next(state);
  }

  /** Le brouillon enregistré, ou `null` s'il manque ou ne se lit plus comme un workflow. */
  private restore(): Workflow | null {
    const text = this.drafts?.load() ?? null;
    if (text === null) {
      return null;
    }
    try {
      return this.codec.parse(text);
    } catch (error) {
      if (error instanceof WorkflowSyntaxError || error instanceof NotAWorkflowError) {
        return null; // un brouillon abîmé ne bloque pas l'ouverture : on repart de l'exemple
      }
      throw error;
    }
  }

  private stateOf(workflow: Workflow, selected: string): EditorState {
    return {
      workflow,
      selected: workflow.steps[selected] === undefined ? workflow.initial : selected,
      yaml: this.codec.dump(workflow),
      canUndo: this.past.length > 0,
      canRedo: this.future.length > 0,
    };
  }
}
