/**
 * Un workflow AWF tel que l'éditeur le modifie. Le modèle ne connaît que les champs qu'il sait éditer ;
 * tout le reste (champs d'agent, `outputs`, clés de premier niveau) est conservé tel quel et réécrit à l'identique.
 * Toutes les opérations renvoient un nouveau workflow : l'ancien n'est jamais modifié.
 */
export interface Step {
  type?: string;
  [field: string]: unknown;
}

export interface Input {
  name: string;
  type?: string;
  [field: string]: unknown;
}

export interface Workflow {
  /** Clés de premier niveau que l'éditeur ne traite pas (name, version, description…), dans l'ordre d'origine. */
  readonly meta: Readonly<Record<string, unknown>>;
  readonly inputs: readonly Input[];
  readonly initial: string;
  readonly steps: Readonly<Record<string, Step>>;
}

export class StepAlreadyExistsError extends Error {
  constructor(readonly step: string, options?: { cause?: unknown }) {
    super('A step already has this name.', options);
    this.name = 'StepAlreadyExistsError';
  }
}

export class UnknownStepError extends Error {
  constructor(readonly step: string, options?: { cause?: unknown }) {
    super('No step has this name.', options);
    this.name = 'UnknownStepError';
  }
}

export const STEP_TYPES = ['step', 'terminal', 'parallel', 'for_each', 'while', 'operation', 'call_workflow', 'agent'] as const;

/** Valeur choisie dans le champ « Session » d'une étape d'agent pour suivre sa session sans la reprendre d'une autre étape. */
export const TRACK_SESSION = '__track';

const LINKS = ['on_success', 'on_failure', 'on_complete'] as const;
const STEP_LISTS = ['body', 'parallel'] as const;
const LIST_FIELDS: ReadonlySet<string> = new Set(['body', 'parallel']);
const NUMBER_FIELDS: ReadonlySet<string> = new Set(['timeout', 'max_concurrent']);

export const typeOf = (step: Step): string => step.type ?? 'step';
export const isTerminal = (step: Step): boolean => typeOf(step) === 'terminal';
export const isLoop = (step: Step): boolean => typeOf(step) === 'for_each' || typeOf(step) === 'while';

export function text(step: Step, field: string): string | undefined {
  const value = step[field];
  return typeof value === 'string' ? value : undefined;
}

export function list(step: Step, field: string): readonly string[] {
  const value = step[field];
  return Array.isArray(value) ? value.filter((v): v is string => typeof v === 'string') : [];
}

export function record(step: Step, field: string): Readonly<Record<string, unknown>> {
  const value = step[field];
  return typeof value === 'object' && value !== null && !Array.isArray(value) ? (value as Record<string, unknown>) : {};
}

export const stepNames = (workflow: Workflow): string[] => Object.keys(workflow.steps);

export const isInLoopBody = (workflow: Workflow, name: string): boolean =>
  Object.values(workflow.steps).some((step) => list(step, 'body').includes(name));

function stepOf(workflow: Workflow, name: string): Step {
  const step = workflow.steps[name];
  if (step === undefined) {
    throw new UnknownStepError(name);
  }
  return step;
}

function withStep(workflow: Workflow, name: string, change: (step: Step) => Step): Workflow {
  return { ...workflow, steps: { ...workflow.steps, [name]: change(stepOf(workflow, name)) } };
}

function without(step: Step, field: string): Step {
  const { [field]: _removed, ...rest } = step;
  return rest;
}

function withField(step: Step, field: string, value: unknown): Step {
  return value === undefined ? without(step, field) : { ...step, [field]: value };
}

export function setName(workflow: Workflow, name: string): Workflow {
  return { ...workflow, meta: { ...workflow.meta, name } };
}

export function setInitial(workflow: Workflow, name: string): Workflow {
  stepOf(workflow, name);
  return { ...workflow, initial: name };
}

export function addStep(workflow: Workflow, name: string): Workflow {
  if (workflow.steps[name] !== undefined) {
    throw new StepAlreadyExistsError(name);
  }
  return { ...workflow, steps: { ...workflow.steps, [name]: { type: 'step', command: '' } } };
}

/** Applique `change` à chaque référence vers une étape : liens, listes, session reprise, transitions. */
function mapReferences(step: Step, change: (name: string) => string | undefined): Step {
  let next = step;
  for (const link of LINKS) {
    const target = text(next, link);
    if (target !== undefined) {
      next = withField(next, link, change(target));
    }
  }
  for (const field of STEP_LISTS) {
    if (Array.isArray(next[field])) {
      const names = list(next, field).flatMap((n) => change(n) ?? []);
      next = { ...next, [field]: names };
    }
  }
  const resumed = text(record(next, 'conversation') as Step, 'continue_from');
  if (resumed !== undefined) {
    const to = change(resumed);
    next = { ...next, conversation: to === undefined ? {} : { ...record(next, 'conversation'), continue_from: to } };
  }
  if (Array.isArray(next['transitions'])) {
    const kept = (next['transitions'] as Step[]).flatMap((t) => {
      const to = change(text(t, 'goto') ?? '');
      return to === undefined ? [] : [{ ...t, goto: to }];
    });
    next = withField(next, 'transitions', kept.length === 0 ? undefined : kept);
  }
  return next;
}

export function renameStep(workflow: Workflow, from: string, to: string): Workflow {
  stepOf(workflow, from);
  if (from !== to && workflow.steps[to] !== undefined) {
    throw new StepAlreadyExistsError(to);
  }
  const rename = (n: string): string => (n === from ? to : n);
  const steps = Object.fromEntries(Object.entries(workflow.steps).map(([n, s]) => [rename(n), mapReferences(s, rename)]));
  return { ...workflow, initial: rename(workflow.initial), steps };
}

/** Retire l'étape et tout ce qui y mène : liens, éléments de liste, session reprise, transitions. */
export function removeStep(workflow: Workflow, name: string): Workflow {
  stepOf(workflow, name);
  const keep = (n: string): string | undefined => (n === name ? undefined : n);
  const steps = Object.fromEntries(Object.entries(workflow.steps).filter(([n]) => n !== name).map(([n, s]) => [n, mapReferences(s, keep)]));
  const initial = workflow.initial === name ? (Object.keys(steps)[0] ?? '') : workflow.initial;
  return { ...workflow, initial, steps };
}

/** `connect` ne fait rien sur une étape terminale, qui n'a pas de suite. */
export function connect(workflow: Workflow, from: string, to: string, kind: 'success' | 'failure'): Workflow {
  const step = stepOf(workflow, from);
  if (isTerminal(step)) {
    return workflow;
  }
  const field = kind === 'failure' ? 'on_failure' : isLoop(step) ? 'on_complete' : 'on_success';
  return withStep(workflow, from, (s) => ({ ...s, [field]: to }));
}

function parseField(field: string, raw: string): unknown {
  if (raw === '') {
    return undefined;
  }
  if (LIST_FIELDS.has(field)) {
    const names = splitList(raw);
    return names.length === 0 ? undefined : names;
  }
  if (NUMBER_FIELDS.has(field) || (field === 'max_iterations' && /^\d+$/.test(raw))) {
    return Number(raw);
  }
  return raw;
}

/** Modifie un champ d'une étape à partir du texte saisi. `prompt` et `prompt_file` s'excluent. */
export function editField(workflow: Workflow, name: string, field: string, raw: string): Workflow {
  return withStep(workflow, name, (step) => {
    let next = withField(step, field, parseField(field, raw));
    if (raw !== '' && field === 'prompt') {
      next = without(next, 'prompt_file');
    } else if (raw !== '' && field === 'prompt_file') {
      next = without(next, 'prompt');
    }
    return next;
  });
}

/** Champ `inputs`, `outputs` ou `options` d'une étape, saisi à raison d'une paire clé=valeur par ligne. */
export function editMap(workflow: Workflow, name: string, field: string, raw: string): Workflow {
  return withStep(workflow, name, (step) => withField(step, field, parseMap(raw)));
}

/** `choice` vaut `''` (aucune), `TRACK_SESSION` (suivre la session) ou le nom de l'étape dont on reprend la session. */
export function setConversation(workflow: Workflow, name: string, choice: string): Workflow {
  const value = choice === '' ? undefined : choice === TRACK_SESSION ? {} : { continue_from: choice };
  return withStep(workflow, name, (step) => withField(step, 'conversation', value));
}

export function addTransition(workflow: Workflow, name: string): Workflow {
  const first = stepNames(workflow)[0] ?? '';
  return withStep(workflow, name, (step) => ({ ...step, transitions: [...transitionsOf(step), { goto: first }] }));
}

export function removeTransition(workflow: Workflow, name: string, index: number): Workflow {
  return withStep(workflow, name, (step) => {
    const kept = transitionsOf(step).filter((_, i) => i !== index);
    return withField(step, 'transitions', kept.length === 0 ? undefined : kept);
  });
}

export function editTransition(workflow: Workflow, name: string, index: number, field: 'when' | 'goto', raw: string): Workflow {
  return withStep(workflow, name, (step) => ({
    ...step,
    transitions: transitionsOf(step).map((t, i) => (i === index ? withField(t, field, raw === '' ? undefined : raw) : t)),
  }));
}

export const transitionsOf = (step: Step): readonly Step[] =>
  Array.isArray(step['transitions']) ? (step['transitions'] as Step[]) : [];

export function addInput(workflow: Workflow): Workflow {
  return { ...workflow, inputs: [...workflow.inputs, { name: `input${workflow.inputs.length + 1}`, type: 'string' }] };
}

export function removeInput(workflow: Workflow, index: number): Workflow {
  return { ...workflow, inputs: workflow.inputs.filter((_, i) => i !== index) };
}

/** Champs d'un input : `enum` se range sous `validation.enum`, `default` suit le type de l'input. */
export function editInput(workflow: Workflow, index: number, field: string, raw: string | boolean): Workflow {
  const change = (input: Input): Input => {
    if (field === 'enum') {
      const values = splitList(String(raw));
      const { enum: _old, ...rest } = record(input, 'validation');
      const validation = values.length === 0 ? rest : { ...rest, enum: values };
      return withField(input, 'validation', Object.keys(validation).length === 0 ? undefined : validation) as Input;
    }
    if (raw === '' || raw === false) {
      return without(input, field) as Input;
    }
    if (field === 'default' && input.type === 'integer') {
      return { ...input, default: Number(raw) };
    }
    if (field === 'default' && input.type === 'boolean') {
      return { ...input, default: raw === 'true' };
    }
    return { ...input, [field]: raw };
  };
  return { ...workflow, inputs: workflow.inputs.map((input, i) => (i === index ? change(input) : input)) };
}

export const splitList = (raw: string): string[] => raw.split(',').map((s) => s.trim()).filter((s) => s !== '');
export const formatList = (names: readonly string[]): string => names.join(', ');

/** true/false/nombres et JSON ({"…}, […]) retrouvent leur type ; le reste, `{{.x}}` compris, reste une chaîne. */
export function parseValue(raw: string): unknown {
  if (/^(true|false|-?\d+(\.\d+)?)$/.test(raw)) {
    return JSON.parse(raw);
  }
  if (/^(\{"|\[)/.test(raw)) {
    try {
      return JSON.parse(raw);
    } catch {
      return raw; // JSON mal formé : la valeur reste le texte saisi
    }
  }
  return raw;
}

export function parseMap(raw: string): Record<string, unknown> | undefined {
  const entries = raw.split('\n').flatMap((line) => {
    const at = line.indexOf('=');
    return at > 0 ? [[line.slice(0, at).trim(), parseValue(line.slice(at + 1).trim())] as const] : [];
  });
  return entries.length === 0 ? undefined : Object.fromEntries(entries);
}

export const formatMap = (map: Readonly<Record<string, unknown>>): string =>
  Object.entries(map).map(([k, v]) => `${k}=${typeof v === 'object' ? JSON.stringify(v) : String(v)}`).join('\n');
