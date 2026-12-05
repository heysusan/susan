import type { AgentRequest } from './agent-request';
import type { Run, RunFailure, RunPush, RunStatus, RunUsage, StackWarning, Step } from './run';

/** Une entrée du journal d'un run. `at` vaut `null` quand aucune source ne donne l'heure : elle n'est jamais inventée. */
export type JournalEntry =
  | { readonly kind: 'started'; readonly at: Date }
  | { readonly kind: 'warnings'; readonly at: Date; readonly warnings: readonly StackWarning[] }
  | { readonly kind: 'failure'; readonly at: Date | null; readonly failure: RunFailure }
  | { readonly kind: 'step'; readonly at: Date | null; readonly step: Step; readonly durationMs: number | null }
  /** Le run n'a aucune étape ; `operator` dit que sa source est l'opérateur, qui ne les transmet pas. */
  | { readonly kind: 'no-steps'; readonly at: null; readonly operator: boolean }
  | { readonly kind: 'question'; readonly at: Date | null; readonly request: AgentRequest }
  | { readonly kind: 'lost'; readonly at: null; readonly lost: Readonly<Record<string, number>> }
  /** Le push de la branche du clone à la fin du run ; `failure`, la cause d'un push qui n'a pas atteint la forge. */
  | { readonly kind: 'push'; readonly at: Date | null; readonly push: RunPush | null; readonly failure: RunFailure | null }
  /** `suspended` : l'état de la question sur laquelle le run s'est arrêté, l'ouverte d'abord ; `null` sans question. Un tel statut d'échec n'en est pas un. */
  | { readonly kind: 'finished'; readonly at: Date; readonly status: RunStatus; readonly suspended: AgentRequest['state'] | null; readonly exitCode?: number; readonly usage?: RunUsage };

const stepDuration = (s: Step, now: Date): number | null =>
  s.startedAt === null ? null : Math.max(0, (s.finishedAt ?? now).getTime() - s.startedAt.getTime());

/**
 * Le journal d'un run, dans l'ordre où les faits se sont produits : démarrage, avertissements de la stack, échec avant awf,
 * étapes, questions, push de la branche, messages perdus, fin. L'ordre est construit, pas trié : une entrée sans heure garde sa place.
 * Une question suspend toujours le run : elle prend l'heure de sa fin.
 */
export function journalOf(run: Run, requests: readonly AgentRequest[], now: Date): readonly JournalEntry[] {
  const end = run.finishedAt;
  const questions = requests.filter((r) => r.runId === run.id).sort((a, b) => a.sequence - b.sequence);
  const entries: JournalEntry[] = [{ kind: 'started', at: run.startedAt }];
  if ((run.warnings ?? []).length > 0) {
    entries.push({ kind: 'warnings', at: run.startedAt, warnings: run.warnings ?? [] });
  }
  const pushFailure = run.failure !== undefined && run.failure.reason.startsWith('BranchPush') ? run.failure : null;
  if (run.failure !== undefined && pushFailure === null) {
    entries.push({ kind: 'failure', at: end, failure: run.failure });
  }
  if (run.steps.length === 0 && run.failure === undefined) {
    // ponytail: le contrat ne dit pas la source d'un run ; un projet sans étapes est un run de l'opérateur, awf serve donnant ses étapes.
    entries.push({ kind: 'no-steps', at: null, operator: run.project !== null });
  }
  entries.push(...run.steps.map((step): JournalEntry => ({ kind: 'step', at: step.startedAt, step, durationMs: stepDuration(step, now) })));
  entries.push(...questions.map((request): JournalEntry => ({ kind: 'question', at: end, request })));
  if (run.push !== undefined || pushFailure !== null) {
    entries.push({ kind: 'push', at: end, push: run.push ?? null, failure: pushFailure });
  }
  if (run.lostMessages !== undefined && Object.keys(run.lostMessages).length > 0) {
    entries.push({ kind: 'lost', at: null, lost: run.lostMessages });
  }
  if (end !== null) {
    entries.push({
      kind: 'finished', at: end, status: run.status,
      suspended: questions.length === 0 ? null : questions.some((q) => q.state === 'open') ? 'open' : 'answered',
      ...(run.exitCode == null ? {} : { exitCode: run.exitCode }),
      ...(run.usage === undefined ? {} : { usage: run.usage }),
    });
  }
  return entries;
}
