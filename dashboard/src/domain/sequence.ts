import type { AgentRequest } from './agent-request';
import type { Run, Step as RunStep } from './run';
import { text, typeOf, type Step as DefinitionStep, type Workflow } from './workflow';

/**
 * Une ligne de vie du diagramme : un acteur du workflow. `awf` orchestre ; les autres sont attestés par la définition du
 * workflow croisée avec les étapes que le run a exécutées, ou par les questions du run (`person`).
 */
export interface Lifeline {
  readonly id: string;
  readonly kind: 'person' | 'awf' | 'agent' | 'shell' | 'script' | 'service' | 'operation' | 'workflow' | 'steps';
  /** Le nom tel que la définition le donne : fournisseur, script, service, opération, sous-workflow. */
  readonly name: string;
  /** Précision attestée par la définition, par exemple l'entrée qui choisit le fournisseur d'un agent et sa valeur par défaut. */
  readonly detail?: string;
}

/**
 * Un message, dans l'ordre des faits. `at` vaut `null` quand aucune source n'en donne l'heure : rien n'est estimé.
 * Un message dont `from` et `to` sont la même ligne de vie est un message à soi-même (structure de contrôle, fin du run).
 */
export type SequenceMessage = { readonly from: string; readonly to: string; readonly at: Date | null } & (
  | { readonly kind: 'start'; readonly resumes?: { readonly run: string; readonly from: string } }
  | { readonly kind: 'call'; readonly step: RunStep }
  /** `next` : l'étape vers laquelle la définition mène pour ce résultat, quand le run l'a ensuite exécutée. */
  | { readonly kind: 'return'; readonly step: RunStep; readonly next: string | null }
  | { readonly kind: 'question'; readonly request: AgentRequest }
  | { readonly kind: 'end'; readonly run: Run }
  | { readonly kind: 'answer'; readonly request: AgentRequest }
  /** `step` : l'étape de reprise de la dernière question du run, quand il en a posé une. */
  | { readonly kind: 'resume'; readonly run: string; readonly step: string | null }
);

export interface Sequence {
  readonly lifelines: readonly Lifeline[];
  readonly messages: readonly SequenceMessage[];
  /** Vrai quand les acteurs viennent de la définition du workflow ; faux quand elle n'est pas lisible. */
  readonly definitionKnown: boolean;
  /** Les étapes de la définition que le run n'a pas atteintes, hors états terminaux ; vide sans historique des étapes. */
  readonly unreached: readonly string[];
}

const AWF: Lifeline = { id: 'awf', kind: 'awf', name: 'awf' };
const PERSON: Lifeline = { id: 'person', kind: 'person', name: 'Personne' };
const CONTROL = new Set(['parallel', 'for_each', 'while', 'terminal']);

/** Le nom d'une étape dans sa définition : sans le préfixe de sous-workflow, sans le rang d'une nouvelle exécution (« retry #2 »). */
const baseName = (name: string): string => name.replace(/ #\d+$/, '');

/** Une valeur `{{.inputs.x}}` nomme l'entrée qui la choisit ; la valeur du run n'est pas connue, seulement le défaut. */
function chosenBy(value: string, workflow: Workflow): string | undefined {
  const input = /^\{\{\s*\.inputs\.([\w-]+)\s*\}\}$/.exec(value)?.[1];
  if (input === undefined) {
    return undefined;
  }
  const def = workflow.inputs.find((i) => i.name === input)?.['default'];
  return typeof def === 'string' && def !== '' ? `entrée ${input}, défaut ${def}` : `entrée ${input}`;
}

/** L'acteur d'une étape de la définition. `null` : l'étape est une structure de contrôle d'awf. */
function actorOf(step: DefinitionStep, workflow: Workflow): Lifeline | null {
  const type = typeOf(step);
  if (CONTROL.has(type)) {
    return null;
  }
  switch (type) {
    case 'agent': {
      const provider = text(step, 'provider') ?? 'fournisseur non précisé';
      const agent = text(step, 'agent');
      const detail = chosenBy(provider, workflow);
      const input = /\.inputs\.([\w-]+)/.exec(provider)?.[1];
      const fallback = workflow.inputs.find((i) => i.name === input)?.['default'];
      // la valeur du run n'est pas connue : le nom donne la valeur par défaut et l'entrée qui peut la changer
      const name =
        detail === undefined ? provider : typeof fallback === 'string' && fallback !== '' ? `${fallback} (entrée ${input})` : `entrée ${input}`;
      return { id: `agent:${agent ?? ''}:${provider}`, kind: 'agent', name: agent === undefined ? name : `${agent} (${name})`, ...(detail === undefined ? {} : { detail }) };
    }
    case 'operation': {
      const op = text(step, 'operation') ?? 'opération non précisée';
      return { id: `operation:${op}`, kind: 'operation', name: op };
    }
    case 'call_workflow': {
      const wf = text(step, 'workflow') ?? 'sous-workflow non précisé';
      return { id: `workflow:${wf}`, kind: 'workflow', name: wf };
    }
  }
  const service = text(step, 'service');
  if (service !== undefined) {
    return { id: `service:${service}`, kind: 'service', name: service };
  }
  const command = text(step, 'command') ?? '';
  const exec = /\bnexus-exec\s+([\w.-]+)/.exec(command)?.[1];
  if (exec !== undefined) {
    return { id: `service:${exec}`, kind: 'service', name: exec };
  }
  const script = /([\w.-]+\.(?:sh|py|mjs|js|ts|rb|pl))\b/.exec(command)?.[1];
  if (script !== undefined) {
    return { id: `script:${script}`, kind: 'script', name: script };
  }
  return { id: 'shell', kind: 'shell', name: 'shell' };
}

/** Le lien de la définition pour ce résultat, s'il nomme une étape. */
function linkOf(step: DefinitionStep, status: RunStep['status']): string | null {
  const field = status === 'failed' ? 'on_failure' : 'on_success';
  const value = step[field] ?? step['on_complete'];
  return typeof value === 'string' ? value : null;
}

/**
 * Le diagramme de séquence d'un run : les acteurs de son workflow en lignes de vie, ses étapes en messages. awf appelle
 * l'acteur de chaque étape à son début et en reçoit le résultat à sa fin. Une étape d'un sous-workflow (`wf/étape`)
 * s'adresse à la ligne de vie de ce sous-workflow, dont la définition n'est pas lue. Sans définition lisible, les étapes
 * vont à une seule ligne de vie, « étapes ». Une étape sans heure de début n'a rien envoyé : elle n'est pas dessinée.
 */
export function sequenceOf(run: Run, requests: readonly AgentRequest[], workflow: Workflow | null): Sequence {
  const lifelines = new Map<string, Lifeline>([[AWF.id, AWF]]);
  const use = (l: Lifeline): string => {
    if (!lifelines.has(l.id)) {
      lifelines.set(l.id, l);
    }
    return l.id;
  };
  const stepsLine: Lifeline = { id: 'steps', kind: 'steps', name: workflow === null ? 'étapes' : 'étapes absentes de la définition' };
  const started = run.steps.filter((s) => s.startedAt !== null);
  const names = started.map((s) => s.name);

  type Timed = { readonly msg: SequenceMessage; readonly at: number; readonly order: number };
  const timed: Timed[] = [];
  let askReturn = null as SequenceMessage | null; // affecté dans la boucle : le type est écrit pour que TypeScript ne le réduise pas à null
  started.forEach((step, i) => {
    const child = step.name.includes('/');
    const def = child || workflow === null ? undefined : workflow.steps[baseName(step.name)];
    let to: string;
    if (child) {
      to = use({ id: `workflow:${step.name.split('/')[0]}`, kind: 'workflow', name: step.name.split('/')[0]! });
    } else if (def === undefined) {
      to = use(stepsLine);
    } else {
      const actor = actorOf(def, workflow!);
      to = actor === null ? AWF.id : use(actor);
    }
    const call: SequenceMessage = { kind: 'call', step, from: AWF.id, to, at: step.startedAt };
    timed.push({ msg: call, at: step.startedAt!.getTime(), order: i * 2 });
    if (step.finishedAt !== null && to !== AWF.id) {
      const link = def === undefined ? null : linkOf(def, step.status);
      const next = link !== null && names.slice(i + 1).some((n) => baseName(n) === link) ? link : null;
      const ret: SequenceMessage = { kind: 'return', step, next, from: to, to: AWF.id, at: step.finishedAt };
      timed.push({ msg: ret, at: step.finishedAt.getTime(), order: i * 2 + 1 });
      if (def !== undefined && typeOf(def) === 'operation' && text(def, 'operation') === 'nexus.ask') {
        askReturn = ret;
      }
    }
  });
  timed.sort((a, b) => a.at - b.at || a.order - b.order);

  const messages: SequenceMessage[] = [run.resumes === undefined
    ? { kind: 'start', from: AWF.id, to: AWF.id, at: run.startedAt }
    : { kind: 'start', from: AWF.id, to: AWF.id, at: run.startedAt, resumes: run.resumes }];
  messages.push(...timed.map((t) => t.msg));

  const questions = requests.filter((r) => r.runId === run.id).sort((a, b) => a.sequence - b.sequence);
  if (questions.length > 0) {
    // la question part de l'opération qui la dépose quand le run l'a exécutée, sinon d'awf ; elle précède la fin du run
    const asker = askReturn === null ? AWF.id : askReturn.from;
    const at = askReturn === null ? messages.length : messages.indexOf(askReturn) + 1;
    messages.splice(at, 0, ...questions.map((request): SequenceMessage => ({ kind: 'question', request, from: asker, to: use(PERSON), at: null })));
  }
  if (run.finishedAt !== null) {
    messages.push({ kind: 'end', run, from: AWF.id, to: AWF.id, at: run.finishedAt });
  }
  for (const request of questions.filter((q) => q.state === 'answered')) {
    messages.push({ kind: 'answer', request, from: PERSON.id, to: AWF.id, at: null });
  }
  if (run.resumedBy !== undefined) {
    messages.push({ kind: 'resume', run: run.resumedBy.run, step: questions.at(-1)?.resumeStep ?? null, from: AWF.id, to: AWF.id, at: run.resumedBy.requestedAt });
  }

  const reached = new Set(names.map(baseName));
  const unreached = workflow === null || started.length === 0 ? [] : Object.entries(workflow.steps)
    .filter(([name, step]) => !reached.has(name) && typeOf(step) !== 'terminal').map(([name]) => name);
  const order = [...lifelines.values()];
  return {
    lifelines: lifelines.has(PERSON.id) ? [PERSON, ...order.filter((l) => l.id !== PERSON.id)] : order,
    messages,
    definitionKnown: workflow !== null,
    unreached,
  };
}
