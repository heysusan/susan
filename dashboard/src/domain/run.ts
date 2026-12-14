import type { AgentRequest } from './agent-request';

export type RunStatus = 'pending' | 'running' | 'completed' | 'failed' | 'cancelled' | 'lost' | 'unknown';
export type StepStatus = 'pending' | 'running' | 'completed' | 'failed' | 'unknown';

export interface Step {
  readonly name: string;
  readonly status: StepStatus;
  readonly startedAt: Date | null;
  readonly finishedAt: Date | null;
  /** La fin de la sortie d'une étape en échec, quand la source la donne (l'opérateur). */
  readonly output?: string;
}

/** Une fonctionnalité de la stack Compose du projet que le pod du run ne reproduit pas. */
export interface StackWarning {
  readonly service: string;
  readonly feature: string;
  readonly reason: string;
  readonly detail?: string;
}

/** Ce que l'espace de travail d'un run de l'opérateur a fait de la branche courante de son clone. */
export interface RunPush {
  readonly status: 'pushed' | 'unchanged' | 'default_branch' | 'detached' | 'rejected' | 'failed';
  readonly branch?: string;
  readonly commit?: string;
  readonly message?: string;
}

/** Pourquoi un run a échoué hors d'awf : avant son démarrage (le clone de son dépôt), ou au push de sa branche. */
export interface RunFailure {
  readonly reason: string;
  readonly message: string;
}

/** Les jetons d'un run : `input`, `output` et `cache` seulement quand la source les distingue. */
export interface RunUsage {
  readonly total: number;
  readonly input?: number;
  readonly output?: number;
  readonly cache?: number;
}

/** La question qu'un run a posée à une personne : le run s'est arrêté pour l'attendre, il n'a pas échoué. */
export interface RunRequest {
  readonly id: string;
  readonly state: AgentRequest['state'];
}

export interface Run {
  readonly id: string;
  readonly workflow: string;
  /** Le projet du run, quand une source le connaît (le serveur awf serve qui l'a produit) ; sinon `null`. */
  readonly project: string | null;
  /** Vrai quand un serveur awf serve peut donner le workflow ; faux pour un run du dossier d'états seul ou de l'opérateur. */
  readonly workflowReadable: boolean;
  readonly status: RunStatus;
  readonly startedAt: Date;
  readonly finishedAt: Date | null;
  readonly steps: readonly Step[];
  /** Seulement pour un run de l'opérateur avec une stack ; absent sinon. */
  readonly warnings?: readonly StackWarning[];
  readonly failure?: RunFailure;
  /** Le push de la branche du clone, pour un run de l'opérateur avec dépôt. */
  readonly push?: RunPush;
  /** Le compte rendu de l'opérateur : code de sortie d'`awf run`, jetons, messages perdus par émetteur. Absents pour une autre source. */
  readonly exitCode?: number | null;
  readonly usage?: RunUsage;
  readonly lostMessages?: Readonly<Record<string, number>>;
  /** Heure de la demande, donnée par l'opérateur seul ; `startedAt` est alors l'heure de connexion de l'agent, ou la demande quand il ne s'est pas connecté. */
  readonly requestedAt?: Date;
  /** Le run suspendu que ce run reprend, et l'étape de reprise. */
  readonly resumes?: { readonly run: string; readonly from: string };
  /** Le run qui reprend celui-ci, et l'heure de sa demande quand elle est connue. */
  readonly resumedBy?: { readonly run: string; readonly requestedAt: Date | null };
  /** La demande déposée par le run, jointe par le cas d'usage ; absente ou `null` quand le run n'en a posé aucune. */
  readonly request?: RunRequest | null;
  /** Ce qui a annulé le run, quand l'opérateur le dit : une demande ou le plafond du budget. */
  readonly cancelCause?: 'requested' | 'budget';
}

export type RunEvent =
  | { readonly type: 'run.started'; readonly runId: string; readonly workflow: string; readonly project?: string; readonly workflowReadable?: boolean; readonly at: Date }
  | { readonly type: 'step.changed'; readonly runId: string; readonly step: string; readonly status: StepStatus; readonly at: Date }
  | { readonly type: 'run.finished'; readonly runId: string; readonly status: RunStatus; readonly at: Date };

/** Une source de runs : `disabled` dit qu'elle n'est pas configurée, ce qui n'est pas une panne. */
export interface SourceEntry {
  readonly name: 'states' | 'serve' | 'otlp' | 'operator';
  readonly state: 'available' | 'unavailable' | 'disabled';
  readonly lastSyncAt: Date | null;
}

export interface Source {
  readonly state: 'available' | 'unavailable';
  readonly lastSyncAt: Date | null;
  readonly sources: readonly SourceEntry[];
}

const isStepOver = (status: StepStatus): boolean => status === 'completed' || status === 'failed' || status === 'unknown';

/** Durée jusqu'à la fin, ou jusqu'à `now` tant que le run n'est pas terminé. */
export function durationMs(run: Pick<Run, 'startedAt' | 'finishedAt'>, now: Date): number {
  return Math.max(0, (run.finishedAt ?? now).getTime() - run.startedAt.getTime());
}

/** Applique un événement à un run ; renvoie le même objet si l’événement ne le concerne pas. */
export function applyToRun(run: Run, event: RunEvent): Run {
  if (event.runId !== run.id) {
    return run;
  }
  switch (event.type) {
    case 'run.started':
      return run;
    case 'run.finished':
      return { ...run, status: event.status, finishedAt: event.at };
    case 'step.changed': {
      const known = run.steps.find((s) => s.name === event.step);
      const next: Step = {
        name: event.step,
        status: event.status,
        startedAt: known?.startedAt ?? (event.status === 'pending' ? null : event.at),
        finishedAt: isStepOver(event.status) ? event.at : null,
        // l'événement ne porte pas la sortie de l'étape : celle que le détail a donnée reste
        ...(known?.output === undefined ? {} : { output: known.output }),
      };
      return { ...run, steps: known ? run.steps.map((s) => (s === known ? next : s)) : [...run.steps, next] };
    }
  }
}

/** Applique un événement à une liste de runs, du plus récent au plus ancien. */
export function applyToRuns(runs: readonly Run[], event: RunEvent): readonly Run[] {
  if (event.type === 'run.started') {
    if (runs.some((r) => r.id === event.runId)) {
      return runs;
    }
    const created: Run = { id: event.runId, workflow: event.workflow, project: event.project ?? null, workflowReadable: event.workflowReadable === true, status: 'running', startedAt: event.at, finishedAt: null, steps: [] };
    return [created, ...runs].sort((a, b) => b.startedAt.getTime() - a.startedAt.getTime());
  }
  return runs.map((r) => applyToRun(r, event));
}

/**
 * Attache à chaque run la demande qu'il a déposée, l'ouverte d'abord quand il en a plusieurs.
 * Une demande dont le run n'est pas dans la liste est ignorée ; un run sans demande lue garde celle qu'il porte déjà.
 */
export function withRequests(runs: readonly Run[], requests: readonly AgentRequest[]): readonly Run[] {
  const byRun = new Map<string, RunRequest>();
  for (const r of requests) {
    if (!byRun.has(r.runId) || r.state === 'open') {
      byRun.set(r.runId, { id: r.id, state: r.state });
    }
  }
  return runs.map((run) => ({ ...run, request: byRun.get(run.id) ?? run.request ?? null }));
}
