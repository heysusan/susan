import type { Run, Step } from './run';

/** Une barre du flamegraph : une étape horodatée, sa rangée et son intervalle. `open` : l'étape n'a pas de fin connue. */
export interface FlameBar {
  readonly step: Step;
  /** 1 pour une étape du workflow, 2 pour une étape d'un sous-workflow (`<sous-workflow>/<étape>`), et ainsi de suite. */
  readonly depth: number;
  /** Rangée de la barre ; la rangée 0 est le run. */
  readonly row: number;
  readonly start: Date;
  readonly end: Date;
  readonly open: boolean;
}

export interface Flame {
  readonly start: Date;
  readonly end: Date;
  /** Nombre de rangées, celle du run comprise. */
  readonly rows: number;
  readonly bars: readonly FlameBar[];
  /** Les étapes sans heure de début : elles ne sont pas dessinées. */
  readonly untimed: readonly Step[];
}

const depthOf = (name: string): number => name.split('/').length;

/**
 * Le flamegraph d'un run : axe en temps réel, le run en rangée 0, chaque niveau d'imbrication en dessous du précédent.
 * Dans un niveau, une étape qui chevauche celles déjà placées prend la première rangée libre (étapes parallèles).
 * Une étape sans fin s'arrête à la fin du run, ou à `now` tant qu'il tourne.
 */
export function flameOf(run: Run, now: Date): Flame {
  const runEnd = run.finishedAt ?? now;
  const timed = run.steps.filter((s) => s.startedAt !== null);
  const spans = timed.map((step) => ({ step, depth: depthOf(step.name), start: step.startedAt!, end: step.finishedAt ?? runEnd, open: step.finishedAt === null }));
  const bars: FlameBar[] = new Array(spans.length);
  let row = 1;
  for (const depth of [...new Set(spans.map((s) => s.depth))].sort((a, b) => a - b)) {
    const lanes: number[] = []; // fin de la dernière barre de chaque rangée du niveau
    spans.forEach((s, i) => {
      if (s.depth !== depth) {
        return;
      }
      let lane = lanes.findIndex((end) => end <= s.start.getTime());
      if (lane < 0) {
        lane = lanes.length;
        lanes.push(0);
      }
      lanes[lane] = s.end.getTime();
      bars[i] = { ...s, row: row + lane };
    });
    row += lanes.length;
  }
  const times = spans.flatMap((s) => [s.start.getTime(), s.end.getTime()]);
  return {
    start: new Date(Math.min(run.startedAt.getTime(), ...times)),
    end: new Date(Math.max(runEnd.getTime(), ...times)),
    rows: row,
    bars,
    untimed: run.steps.filter((s) => s.startedAt === null),
  };
}
