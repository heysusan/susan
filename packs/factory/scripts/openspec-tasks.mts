// Tâches d'un change OpenSpec : liste des tâches ouvertes, classées, et cochage d'une tâche.
//
//   openspec-tasks.sh list  <change>        JSON : [{id, text, group, kind, hexagon, rule}]
//   openspec-tasks.sh check <change> <id>   coche la ligne `- [ ] <id> ...` et aucune autre
//   openspec-tasks.sh ids <change>          JSON : les numéros des tâches ouvertes (pour une boucle de workflow)
//   openspec-tasks.sh get <change> <id> <champ>   la valeur d'un champ d'une tâche ouverte, sans retour à la ligne
//   openspec-tasks.sh hexagons <change>     les hexagones des tranches et des REVIEW ouvertes, séparés par des espaces
//   openspec-tasks.sh close-reviews <change> coche les tâches de genre review encore ouvertes
//   openspec-tasks.sh report <change> <done|failed>   écrit .awf/status/apply-change.json (voir apply-change.yaml)
//   openspec-tasks.sh batches <change> [--max-tasks N]   JSON : lots de tâches ouvertes, "seq:<id>" ou "par:<id> <id>..."
//   openspec-tasks.sh task-report <change> <id> <done|failed|skipped>   écrit .awf/status/apply-task.json (voir apply-task.yaml)
//   openspec-tasks.sh record-run-tasks <change>   reprend .awf/status/run-tasks.json (worktree.sh run-tasks) dans le suivi d'apply-change
//
// Groupe parallèle : un titre de groupe qui se termine par « (parallèle) » (casse et accents sans importance)
// déclare ses tâches indépendantes entre elles. Les lots ne sont parallèles que si --max-tasks vaut plus de 1.

// Le dossier du projet est le dossier courant, ou OPENSPEC_ROOT (tests).
//
// Genre et hexagone d'une tâche, première règle qui s'applique (sur le texte, puis sur le titre du groupe) :
//   1. « REVIEW » en majuscules, hors « RED/GREEN/REVIEW » -> review (hexagone le plus cité, à défaut le premier de factory.json)
//   2. texte qui commence par README, documentation, ADR -> manual, docs
//   3. bout en bout, navigateur, essai réel -> manual, e2e
//   4. motifs `match` des hexagones de .awf/factory.json sur le texte : un seul hexagone le plus cité -> slice ;
//      à égalité -> manual, docs
//   5. stack, compose, docker, bin/, worktree, .awf, workflow -> manual, stack
//   6. motif `group_match` d'un hexagone sur le titre du groupe -> slice
//   7. texte « RED/GREEN/REVIEW » sans autre indice -> slice du premier hexagone
//   8. sinon                                -> manual, docs
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

export type Kind = 'slice' | 'review' | 'manual';
/** Nom d'un hexagone de factory.json, ou « e2e », « stack », « docs » pour les tâches manuelles. */
export type Hexagon = string;

/** Un hexagone décrit dans .awf/factory.json : de quoi reconnaître ses tâches. */
export interface HexagonRule {
  readonly name: string;
  readonly match: RegExp;
  readonly groupMatch: RegExp | null;
}
export interface Task {
  readonly id: string;
  readonly text: string;
  readonly group: string;
  readonly kind: Kind;
  readonly hexagon: Hexagon;
  readonly rule: string;
  /** Le titre de son groupe se termine par « (parallèle) ». */
  readonly parallel: boolean;
}

/** Racine des erreurs de ce script : chaque sous-classe nomme un problème et porte son contexte. */
export abstract class OpenspecTasksError extends Error {
  public constructor(message: string, options?: ErrorOptions) {
    super(message, options);
    this.name = new.target.name;
  }
}

export class UsageError extends OpenspecTasksError {
  public constructor() {
    super('Usage : openspec-tasks.sh list|ids|hexagons|close-reviews|record-run-tasks <change> | batches <change> [--max-tasks N] | check <change> <id> | get <change> <id> <champ> | report <change> <done|failed> | task-report <change> <id> <done|failed|skipped>.');
  }
}

export class InvalidMaxTasks extends OpenspecTasksError {
  public constructor() {
    super('Le nombre de tâches simultanées doit être un entier supérieur ou égal à 1.');
  }
}

export class TasksFileUnreadable extends OpenspecTasksError {
  public readonly change: string;

  public constructor(change: string, options: ErrorOptions) {
    super('Le fichier tasks.md du change est introuvable ou illisible. Vérifiez le nom du change et lancez la commande depuis la racine du projet.', options);
    this.change = change;
  }
}

export class TaskNotOpen extends OpenspecTasksError {
  public readonly change: string;
  public readonly id: string;

  public constructor(change: string, id: string) {
    super('Aucune tâche ouverte ne porte ce numéro dans tasks.md : elle n\'existe pas ou elle est déjà cochée.');
    this.change = change;
    this.id = id;
  }
}

const PARALLEL_GROUP = /\(\s*parallele\s*\)\s*$/;

/** Le titre d'un groupe déclare-t-il ses tâches parallèles ? */
export function isParallelGroup(title: string): boolean {
  return PARALLEL_GROUP.test(title.normalize('NFD').replace(/[\u0300-\u036f]/g, '').toLowerCase());
}

const TASK_LINE = /^- \[( |x)\] (\d+\.\d+) (.*)$/;
const has = (text: string, pattern: RegExp): boolean => pattern.test(text);
const count = (text: string, pattern: RegExp): number => (text.match(new RegExp(pattern.source, `${pattern.flags.replace('g', '')}g`)) ?? []).length;

export function classify(text: string, group: string, hexagons: readonly HexagonRule[] = []): Pick<Task, 'kind' | 'hexagon' | 'rule'> {
  const cited = hexagons.map((hexagon) => ({ name: hexagon.name, hits: count(text, hexagon.match) }));
  // « RED/GREEN/REVIEW : … » ouvre une tranche de code (le cycle TDD) : seul un REVIEW isolé est une tâche de revue.
  if (has(text, /(?<!GREEN\/)\bREVIEW\b/)) {
    const best = cited.reduce((top, candidate) => (candidate.hits > top.hits ? candidate : top), cited[0] ?? { name: 'docs', hits: 0 });
    return { kind: 'review', hexagon: best.name, rule: 'review' };
  }
  if (has(text, /^\W*(readme|documentation|adr)\b/i)) return { kind: 'manual', hexagon: 'docs', rule: 'docs' };
  if (has(text, /bout en bout|\be2e\b|navigateur|playwright|essai réel/i)) return { kind: 'manual', hexagon: 'e2e', rule: 'e2e' };

  const top = Math.max(0, ...cited.map((candidate) => candidate.hits));
  if (top > 0) {
    const leaders = cited.filter((candidate) => candidate.hits === top);
    if (leaders.length > 1) return { kind: 'manual', hexagon: 'docs', rule: 'both-tie' };
    return { kind: 'slice', hexagon: leaders[0]?.name ?? 'docs', rule: 'match' };
  }
  if (has(text, /\bstack\b|compose|docker|\bbin\/|worktree|\.awf|workflow/i)) return { kind: 'manual', hexagon: 'stack', rule: 'stack' };
  const byGroup = hexagons.find((hexagon) => hexagon.groupMatch !== null && has(group, hexagon.groupMatch));
  if (byGroup !== undefined) return { kind: 'slice', hexagon: byGroup.name, rule: 'group-match' };
  // Une tâche qui se déclare RED/GREEN/REVIEW est une tranche de code, même sans motif : le premier hexagone la prend.
  if (hexagons[0] !== undefined && has(text, /RED\/GREEN\/REVIEW/)) return { kind: 'slice', hexagon: hexagons[0].name, rule: 'tdd-marker' };
  return { kind: 'manual', hexagon: 'docs', rule: 'default' };
}

/** factory.json absent, illisible ou sans hexagones valides : le message dit quel fichier compléter. */
export class FactoryConfigInvalid extends OpenspecTasksError {
  public constructor(options?: ErrorOptions) {
    super('Le fichier .awf/factory.json est absent ou invalide. Il doit contenir « hexagons » : un objet dont chaque hexagone a au moins « match », un motif d\'expression régulière.', options);
  }
}

/** Les hexagones de .awf/factory.json du projet (dossier courant, ou OPENSPEC_ROOT en tests). */
export function loadHexagons(): HexagonRule[] {
  try {
    const config = JSON.parse(readFileSync(join(process.env.OPENSPEC_ROOT ?? process.cwd(), '.awf', 'factory.json'), 'utf8')) as { hexagons: Record<string, { match: string; group_match?: string }> };
    return Object.entries(config.hexagons).map(([name, rule]) => ({ name, match: new RegExp(rule.match, 'i'), groupMatch: rule.group_match === undefined ? null : new RegExp(rule.group_match, 'i') }));
  } catch (cause) {
    throw new FactoryConfigInvalid({ cause });
  }
}

function tasksPath(change: string): string {
  return join(process.env.OPENSPEC_ROOT ?? process.cwd(), 'openspec', 'changes', change, 'tasks.md');
}

function read(change: string): string {
  try {
    return readFileSync(tasksPath(change), 'utf8');
  } catch (cause) {
    throw new TasksFileUnreadable(change, { cause });
  }
}

export function openTasks(content: string, hexagons: readonly HexagonRule[] = []): Task[] {
  const tasks: Task[] = [];
  let group = '';
  for (const line of content.split('\n')) {
    const heading = /^## (.*)$/.exec(line);
    if (heading !== null) {
      group = heading[1] ?? '';
      continue;
    }
    const match = TASK_LINE.exec(line);
    if (match === null || match[1] !== ' ') continue;
    const id = match[2] ?? '';
    const text = match[3] ?? '';
    tasks.push({ id, text, group, ...classify(text, group, hexagons), parallel: isParallelGroup(group) });
  }
  return tasks;
}

export function checkTask(content: string, id: string, change = ''): string {
  const lines = content.split('\n');
  const index = lines.findIndex((line) => line.startsWith(`- [ ] ${id} `));
  if (index === -1) throw new TaskNotOpen(change, id);
  lines[index] = (lines[index] ?? '').replace('- [ ] ', '- [x] ');
  return lines.join('\n');
}

export class UnknownField extends OpenspecTasksError {
  public constructor() {
    super('Ce champ n\'existe pas. Champs possibles : id, text, group, kind, hexagon, rule, parallel.');
  }
}

const FIELDS = ['id', 'text', 'group', 'kind', 'hexagon', 'rule', 'parallel'] as const;

/** Hexagones de code touchés par les tâches ouvertes : leur revue complète clôt le change. */
export function codeHexagons(tasks: readonly Task[], hexagons: readonly HexagonRule[]): string[] {
  return hexagons.map((hexagon) => hexagon.name).filter((name) => tasks.some((task) => task.kind !== 'manual' && task.hexagon === name));
}

/**
 * Lots de tâches ouvertes, dans l'ordre. Un groupe parallèle donne un lot « par: » de ses tâches de code ou
 * manuelles quand plusieurs tâches peuvent tourner en même temps (maxTasks > 1 et au moins deux tâches) ; toute
 * autre tâche, y compris une REVIEW, est un lot « seq: » d'une tâche.
 */
export function batches(tasks: readonly Task[], maxTasks: number): string[] {
  if (!Number.isInteger(maxTasks) || maxTasks < 1) throw new InvalidMaxTasks();
  const lots: string[] = [];
  const parallelSlot = new Map<string, number>();
  for (const task of tasks) {
    const eligible = maxTasks > 1 && task.parallel && task.kind !== 'review' && tasks.filter((other) => other.group === task.group && other.kind !== 'review').length > 1;
    if (!eligible) {
      lots.push(`seq:${task.id}`);
      continue;
    }
    const slot = parallelSlot.get(task.group);
    if (slot === undefined) {
      parallelSlot.set(task.group, lots.length);
      lots.push(`par:${task.id}`);
    } else {
      lots[slot] = `${lots[slot] ?? ''} ${task.id}`;
    }
  }
  return lots;
}

export function closeReviews(content: string): { content: string; ids: string[] } {
  const ids = openTasks(content).filter((task) => task.kind === 'review').map((task) => task.id);
  return { content: ids.reduce((text, id) => checkTask(text, id), content), ids };
}

function statusDir(): string {
  return process.env.OPENSPEC_STATUS_DIR ?? join(process.env.OPENSPEC_ROOT ?? process.cwd(), '.awf', 'status');
}

function readOptional(file: string): string | null {
  return existsSync(file) ? readFileSync(file, 'utf8') : null;
}

/**
 * Le rapport d'apply-change : tâches cochées pendant ce passage (apply-change.done, une par ligne), tâche en cours
 * (apply-change.current) et phase en échec, lue dans le statut de la dernière porte (tdd-slice.json).
 */
export function report(change: string, status: 'done' | 'failed'): string {
  const dir = statusDir();
  const done = (readOptional(join(dir, 'apply-change.done')) ?? '').split('\n').filter((line) => line !== '');
  let failed: { id: string; phase: string | null; status: number | null } | null = null;
  if (status === 'failed') {
    const gate = readOptional(join(dir, 'tdd-slice.json'));
    const parsed = gate === null ? null : (JSON.parse(gate) as { phase?: string; code?: number });
    failed = {
      id: (readOptional(join(dir, 'apply-change.current')) ?? '').trim(),
      phase: parsed?.phase ?? null,
      status: parsed?.code ?? null,
    };
  }
  mkdirSync(dir, { recursive: true });
  const body = `${JSON.stringify({ change, done, failed, status })}\n`;
  writeFileSync(join(dir, 'apply-change.json'), body);
  return body;
}

interface Gate {
  phase?: string;
  code?: number;
}

function lastGate(dir: string): Gate | null {
  const gate = readOptional(join(dir, 'tdd-slice.json'));
  return gate === null ? null : (JSON.parse(gate) as Gate);
}

/** Le rapport d'apply-task : une seule tâche, dans son propre worktree (.awf/status/apply-task.json). */
export function taskReport(change: string, id: string, status: 'done' | 'failed' | 'skipped'): string {
  const dir = statusDir();
  const gate = status === 'failed' ? lastGate(dir) : null;
  mkdirSync(dir, { recursive: true });
  const body = `${JSON.stringify({ change, task: id, status, failed: status === 'failed' ? { phase: gate?.phase ?? null, status: gate?.code ?? null } : null })}\n`;
  writeFileSync(join(dir, 'apply-task.json'), body);
  return body;
}

interface RunTasks {
  tasks?: Record<string, { status?: string; merged?: boolean }>;
}

/**
 * Reprend le rapport de `worktree.sh run-tasks` : les tâches fusionnées entrent dans la liste des tâches faites, et la
 * première tâche en échec devient la tâche en cours (le rapport d'échec la nomme, avec la phase « parallel »).
 */
export function recordRunTasks(): string {
  const dir = statusDir();
  const text = readOptional(join(dir, 'run-tasks.json'));
  if (text === null) return 'Aucun rapport de run-tasks.\n';
  const tasks = (JSON.parse(text) as RunTasks).tasks ?? {};
  const merged = Object.entries(tasks).filter(([, task]) => task.merged === true).map(([id]) => id);
  const failed = Object.entries(tasks).find(([, task]) => task.status !== 'done' || task.merged !== true)?.[0];
  mkdirSync(dir, { recursive: true });
  if (merged.length > 0) writeFileSync(join(dir, 'apply-change.done'), `${[...(readOptional(join(dir, 'apply-change.done')) ?? '').split('\n').filter((line) => line !== ''), ...merged].join('\n')}\n`);
  if (failed !== undefined) {
    writeFileSync(join(dir, 'apply-change.current'), `${failed}\n`);
    writeFileSync(join(dir, 'tdd-slice.json'), `${JSON.stringify({ phase: 'parallel', code: null, message: 'tâche parallèle en échec ou non fusionnée' })}\n`);
  }
  return `Tâches parallèles fusionnées : ${merged.join(' ') || 'aucune'}.\n`;
}

function maxTasksOption(rest: readonly (string | undefined)[]): number {
  const [flag, value] = rest;
  if (flag === undefined) return 1;
  if (flag !== '--max-tasks' || value === undefined || !/^[1-9][0-9]*$/.test(value)) throw new InvalidMaxTasks();
  return Number(value);
}

export function run(argv: string[]): string {
  const [command, change, id, field] = argv;
  if (change === undefined) throw new UsageError();
  if (command === 'list' && id === undefined) return `${JSON.stringify(openTasks(read(change), loadHexagons()))}\n`;
  if (command === 'ids' && id === undefined) return `${JSON.stringify(openTasks(read(change), loadHexagons()).map((task) => task.id))}\n`;
  if (command === 'hexagons' && id === undefined) return `${codeHexagons(openTasks(read(change), loadHexagons()), loadHexagons()).join(' ')}\n`;
  if (command === 'check' && id !== undefined && field === undefined) {
    writeFileSync(tasksPath(change), checkTask(read(change), id, change));
    return `Tâche ${id} cochée.\n`;
  }
  if (command === 'get' && id !== undefined && field !== undefined) {
    if (!(FIELDS as readonly string[]).includes(field)) throw new UnknownField();
    const task = openTasks(read(change), loadHexagons()).find((candidate) => candidate.id === id);
    if (task === undefined) throw new TaskNotOpen(change, id);
    // Sans retour à la ligne : AWF reprend la sortie d'une étape telle quelle dans les entrées d'un sous-workflow.
    return String(task[field as (typeof FIELDS)[number]]);
  }
  if (command === 'close-reviews' && id === undefined) {
    const closed = closeReviews(read(change));
    writeFileSync(tasksPath(change), closed.content);
    return `Tâches de revue cochées : ${closed.ids.join(' ') || 'aucune'}.\n`;
  }
  if (command === 'report' && (id === 'done' || id === 'failed') && field === undefined) return report(change, id);
  if (command === 'batches') return `${JSON.stringify(batches(openTasks(read(change), loadHexagons()), maxTasksOption(argv.slice(2))))}\n`;
  if (command === 'task-report' && id !== undefined && (field === 'done' || field === 'failed' || field === 'skipped')) return taskReport(change, id, field);
  if (command === 'record-run-tasks' && id === undefined) return recordRunTasks();
  throw new UsageError();
}

if (import.meta.main) {
  try {
    process.stdout.write(run(process.argv.slice(2)));
  } catch (error) {
    if (error instanceof TaskNotOpen) {
      process.stderr.write(`${error.message} Change : ${error.change}, tâche : ${error.id}.\n`);
    } else if (error instanceof TasksFileUnreadable) {
      process.stderr.write(`${error.message} Change : ${error.change}.\n`);
    } else if (error instanceof OpenspecTasksError) {
      process.stderr.write(`${error.message}\n`);
    } else {
      throw error;
    }
    process.exit(error instanceof UsageError ? 2 : 1);
  }
}
