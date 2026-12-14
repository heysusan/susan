import { of, throwError, type Observable } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import type { BudgetEntry, BudgetReading, CapReading } from '../domain/budget';
import type { BudgetGateway, CapsChange } from './budget';
import { GatewayRejectedError, type OperatorRefusal } from './errors';

// No assertion of this file compares a text formatted by Intl: amounts are integers of micros or tokens.

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./budget');
beforeEach(async () => {
  M = await import('./budget');
});

const unset: CapReading = { spent: 0, cap: null, remaining: 0, share: 0, state: 'unset' };

const eurosCap = (spent: number, cap: number | null): CapReading =>
  cap === null
    ? { ...unset, spent }
    : {
        spent,
        cap,
        remaining: Math.max(cap - spent, 0),
        share: Math.round((spent * 100) / cap),
        state: spent >= cap ? 'exhausted' : spent * 100 >= cap * 80 ? 'warning' : 'ok',
      };

const reading = (project: string, euros: CapReading, tokens: CapReading = unset): BudgetReading => ({
  project,
  monthEnd: '2026-12-31T23:59:59Z',
  tokens,
  euros,
  cancelledRuns: [],
  history: [],
});

const INVALID: OperatorRefusal = {
  title: "Le plafond n'est pas valide.",
  hint: 'Saisissez un montant supérieur à zéro, ou videz le champ pour retirer le plafond.',
};

const UNREADABLE: OperatorRefusal = {
  title: 'La dépense du projet ne peut pas être lue.',
  hint: "Aucune nouvelle exécution ne démarre tant que la dépense reste illisible. Vérifiez le stockage de l'opérateur.",
};

class InMemoryBudgetGateway implements BudgetGateway {
  readonly readings = new Map<string, BudgetReading>([['acme', reading('acme', eurosCap(52_000_000, 50_000_000))]]);
  readonly unreadable = new Set<string>();
  readonly writes: Array<{ project: string; caps: CapsChange }> = [];

  list = (): Observable<readonly BudgetEntry[]> =>
    of(
      [...new Set([...this.readings.keys(), ...this.unreadable])].sort().map((project): BudgetEntry => {
        const found = this.readings.get(project);
        return this.unreadable.has(project) || found === undefined
          ? { project, error: { code: 'budget_unreadable', ...UNREADABLE } }
          : { project, reading: found };
      }),
    );

  get = (project: string): Observable<BudgetReading> => {
    if (this.unreadable.has(project)) {
      return throwError(() => new GatewayRejectedError(503, 'budget_unreadable', UNREADABLE));
    }
    const found = this.readings.get(project);
    return found === undefined ? throwError(() => new GatewayRejectedError(404, 'project_unknown')) : of(found);
  };

  setCaps = (project: string, caps: CapsChange): Observable<BudgetReading> => {
    const found = this.readings.get(project);
    if (found === undefined) {
      return throwError(() => new GatewayRejectedError(404, 'project_unknown'));
    }
    if (caps.eurosMicros === 0 || caps.tokens === 0) {
      return throwError(() => new GatewayRejectedError(422, 'budget_invalid', INVALID));
    }
    this.writes.push({ project, caps });
    const next = reading(
      project,
      eurosCap(found.euros.spent, caps.eurosMicros),
      caps.tokens === null ? unset : { spent: 0, cap: caps.tokens, remaining: caps.tokens, share: 0, state: 'ok' },
    );
    this.readings.set(project, next);
    return of(next);
  };
}

describe('BudgetBoard.load', () => {
  it('gives the reading of a project', async () => {
    const board = new M.BudgetBoard(new InMemoryBudgetGateway());
    expect(await board.load('acme')).toEqual({ kind: 'loaded', reading: reading('acme', eurosCap(52_000_000, 50_000_000)) });
  });

  it('gives the project as unknown when the operator does not serve it', async () => {
    const board = new M.BudgetBoard(new InMemoryBudgetGateway());
    expect(await board.load('ghost')).toEqual({ kind: 'unknown-project', project: 'ghost' });
  });

  it('gives budget_unreadable with the title and hint of the operator', async () => {
    const gateway = new InMemoryBudgetGateway();
    gateway.unreadable.add('acme');
    const board = new M.BudgetBoard(gateway);
    expect(await board.load('acme')).toEqual({ kind: 'refused', code: 'budget_unreadable', ...UNREADABLE });
  });
});

describe('BudgetBoard.setCaps', () => {
  it('sets the caps, and the next load reads the new caps', async () => {
    const gateway = new InMemoryBudgetGateway();
    const board = new M.BudgetBoard(gateway);
    const raised = reading('acme', eurosCap(52_000_000, 80_000_000), {
      spent: 0,
      cap: 1_000_000,
      remaining: 1_000_000,
      share: 0,
      state: 'ok',
    });
    expect(await board.setCaps('acme', { tokens: '1000000', euros: '80' })).toEqual({ kind: 'saved', reading: raised });
    expect(gateway.writes).toEqual([{ project: 'acme', caps: { tokens: 1_000_000, eurosMicros: 80_000_000 } }]);
    expect(await board.load('acme')).toEqual({ kind: 'loaded', reading: raised });
  });

  it('sends an empty field as an unset cap', async () => {
    const gateway = new InMemoryBudgetGateway();
    const board = new M.BudgetBoard(gateway);
    const outcome = await board.setCaps('acme', { tokens: '', euros: '80,5' });
    expect(gateway.writes).toEqual([{ project: 'acme', caps: { tokens: null, eurosMicros: 80_500_000 } }]);
    expect(outcome).toEqual({ kind: 'saved', reading: reading('acme', eurosCap(52_000_000, 80_500_000)) });
  });

  it('returns budget_invalid as a failure with its title and hint', async () => {
    const gateway = new InMemoryBudgetGateway();
    const board = new M.BudgetBoard(gateway);
    expect(await board.setCaps('acme', { tokens: '', euros: '0' })).toEqual({ kind: 'refused', code: 'budget_invalid', ...INVALID });
    expect(gateway.writes).toEqual([]);
  });
});

describe('BudgetBoard.list', () => {
  it('keeps the reading of one project and the refusal of an unreadable one', async () => {
    const gateway = new InMemoryBudgetGateway();
    gateway.unreadable.add('acme');
    gateway.readings.set('beta', reading('beta', eurosCap(41_000_000, 50_000_000)));
    const board = new M.BudgetBoard(gateway);
    expect(await board.list()).toEqual({
      kind: 'listed',
      entries: [
        { project: 'acme', error: { code: 'budget_unreadable', ...UNREADABLE } },
        { project: 'beta', reading: reading('beta', eurosCap(41_000_000, 50_000_000)) },
      ],
    });
  });
});
