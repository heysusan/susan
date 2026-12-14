// @vitest-environment jsdom
// Intl writes U+202F and U+00A0 before « € », before « % » and between groups of digits.
// The helper `plain` below is written with escapes; the expected strings use plain spaces.
import { of, throwError, type Observable } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import type { BudgetGateway } from '../application/budget';
import type { CostsGateway } from '../application/costs';
import { GatewayUnreachableError } from '../application/errors';
import type { Clock } from '../application/ports';
import type { BudgetEntry, BudgetReading } from '../domain/budget';
import type { Cost, ModelLine, MonthCosts } from '../domain/costs';
import { configureBudget } from './budget-services';
import './index';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let S: typeof import('./costs-services');
const SERVICES = './costs-services';
beforeEach(async () => {
  S = (await import(/* @vite-ignore */ SERVICES)) as typeof import('./costs-services');
});

const sonnet: ModelLine = { model: 'claude-sonnet-5-5', label: 'Sonnet 5.5', tokens: 182_000, amountMicros: 1_200_000, estimated: false };
const unknown: ModelLine = { model: 'mystery-model', label: 'mystery-model', tokens: 40_000, amountMicros: null, estimated: false };

const cost = (over: Partial<Cost> = {}): Cost => ({
  models: [sonnet],
  modelMicros: 1_200_000,
  cluster: { status: 'priced', amountMicros: 40_000, ongoing: false },
  totalMicros: 1_240_000,
  tokens: 182_000,
  unpricedTokens: 0,
  estimated: false,
  runs: 1,
  ...over,
});

const month = (over: Partial<MonthCosts> = {}): MonthCosts => ({
  month: '2026-11',
  total: cost({ models: [sonnet, unknown], tokens: 222_000, unpricedTokens: 40_000, runs: 3 }),
  projects: [
    { project: 'susan', cost: cost() },
    { project: 'park', cost: cost({ cluster: { status: 'no-rate', amountMicros: 0, ongoing: false }, totalMicros: 1_200_000 }) },
  ],
  models: [sonnet, unknown],
  changes: [
    { change: 'usage-costing', cost: cost({ runs: 2 }) },
    { change: 'export-csv', cost: cost({ cluster: { status: 'no-reservation', amountMicros: 0, ongoing: false }, totalMicros: 1_200_000 }) },
  ],
  ...over,
});

const emptyCost = cost({ models: [], modelMicros: 0, cluster: { status: 'priced', amountMicros: 0, ongoing: false }, totalMicros: 0, tokens: 0, runs: 0 });

class InMemoryCostsGateway implements CostsGateway {
  readonly askedMonths: string[] = [];
  monthResult: Observable<MonthCosts> | null = null;
  current: MonthCosts = month();
  run = (): Observable<Cost> => of(cost());
  item = (): Observable<Cost> => of(cost());
  month = (m: string): Observable<MonthCosts> => {
    this.askedMonths.push(m);
    return this.monthResult ?? of(this.current);
  };
}

/** `susan` at 10 € of a cap of 50 €; `park` has no entry. */
const susanBudget: BudgetEntry = {
  project: 'susan',
  reading: {
    project: 'susan', monthEnd: '2026-12-31T23:59:59Z', cancelledRuns: [], history: [],
    tokens: { spent: 0, cap: null, remaining: 0, share: 0, state: 'unset' },
    euros: { spent: 10_000_000, cap: 50_000_000, remaining: 40_000_000, share: 20, state: 'ok' },
  },
};

class InMemoryBudgets implements BudgetGateway {
  list = (): Observable<readonly BudgetEntry[]> => of([susanBudget]);
  get = (): Observable<BudgetReading> => throwError(() => new GatewayUnreachableError());
  setCaps = (): Observable<BudgetReading> => throwError(() => new GatewayUnreachableError());
}

class FakeClock implements Clock {
  now = (): Date => new Date('2026-11-24T10:00:00Z');
}

const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));
const settle = async () => {
  await frame();
  await new Promise((r) => setTimeout(r, 0));
  await frame();
};

let gateway: InMemoryCostsGateway;
let root: ShadowRoot;

async function mount(setup: (g: InMemoryCostsGateway) => void = () => undefined): Promise<void> {
  gateway = new InMemoryCostsGateway();
  setup(gateway);
  S.configureCosts(gateway, new FakeClock());
  configureBudget(new InMemoryBudgets());
  document.body.innerHTML = '<nexus-costs-page></nexus-costs-page>';
  root = document.body.firstElementChild!.shadowRoot!;
  await settle();
}

/** Text with U+202F and U+00A0 (written by Intl) and runs of spaces turned into one space. */
const plain = (s: string | null | undefined): string => (s ?? '').replace(/[\u202F\u00A0]/g, ' ').replace(/\s+/g, ' ').trim();
const norm = plain;
const text = (): string => norm(root.textContent);
const headers = (table: HTMLTableElement): string[] => [...table.querySelectorAll('thead th')].map((th) => norm(th.textContent));
const tableWith = (columns: string[]): HTMLTableElement => {
  const found = [...root.querySelectorAll('table')].find((t) => JSON.stringify(headers(t)) === JSON.stringify(columns));
  expect(found, `a table with the columns ${columns.join(', ')}`).toBeDefined();
  return found!;
};
const cells = (row: Element): string[] => [...row.querySelectorAll('th, td')].map((c) => norm(c.textContent));
const bodyRows = (table: HTMLTableElement): Element[] => [...table.querySelectorAll('tbody tr')];

const PROJECT_COLUMNS = ['Projet', 'Modèle', 'Cluster', 'Total', 'Jetons', 'Budget'];
const MODEL_COLUMNS = ['Modèle', 'Coût', 'Jetons'];
const CHANGE_COLUMNS = ['Change', 'Modèle', 'Cluster', 'Total', 'Jetons', 'Runs'];

describe('<nexus-costs-page>', () => {
  it('reads the current UTC month of the clock and names it in French in its heading', async () => {
    await mount();
    expect(gateway.askedMonths).toEqual(['2026-11']);
    expect(norm(root.querySelector('h1, h2')?.textContent)).toContain('Novembre 2026');
  });

  it('shows the total of the month on the three lines « Modèle », « Cluster » and « Total »', async () => {
    await mount();
    const page = text();
    expect(page).toMatch(/Modèle\s*1,20 € · 222 k jetons · 2 modèles · dont 40 k jetons à prix inconnu/);
    expect(page).toMatch(/Cluster\s*0,04 € · calculé sur les ressources réservées/);
    expect(page).toMatch(/Total\s*1,24 €/);
  });

  it('shows the costs by project in a table with a header for each column and separate model, cluster and total cells', async () => {
    await mount();
    const table = tableWith(PROJECT_COLUMNS);
    expect(table.querySelectorAll('thead th')).toHaveLength(6);
    const [susan, park] = bodyRows(table).map(cells);
    expect(susan).toEqual(['susan', '1,20 €', '0,04 €', '1,24 €', '182 k jetons', '']);
    expect(park).toEqual(['park', '1,20 €', 'tarif non configuré', '1,20 €', '182 k jetons', '']);
  });

  it('shows the costs by model in a table with a header for each column and no cluster column', async () => {
    await mount();
    const table = tableWith(MODEL_COLUMNS);
    const [priced] = bodyRows(table).map(cells);
    expect(priced).toEqual(['Sonnet 5.5', '1,20 €', '182 k jetons']);
  });

  it('reads « prix inconnu » without an amount for a model without a price', async () => {
    await mount();
    const [, unpriced] = bodyRows(tableWith(MODEL_COLUMNS)).map(cells);
    expect(unpriced).toEqual(['mystery-model', 'prix inconnu', '40 k jetons']);
    expect(unpriced!.join(' ')).not.toMatch(/€/);
  });

  it('shows the changes in a table with a header for each column and separate model, cluster and total cells', async () => {
    await mount();
    const table = tableWith(CHANGE_COLUMNS);
    expect(table.querySelectorAll('thead th')).toHaveLength(6);
    const [costing, csv] = bodyRows(table).map(cells);
    expect(costing).toEqual(['usage-costing', '1,20 €', '0,04 €', '1,24 €', '182 k jetons', '2']);
    expect(csv).toEqual(['export-csv', '1,20 €', 'aucune ressource réservée', '1,20 €', '182 k jetons', '1']);
  });

  it('shows the ten of twelve changes that used the most tokens, most first: with the subscription every amount reads 0 €', async () => {
    const changes = Array.from({ length: 12 }, (_, i) => ({ change: `change-${i + 1}`, cost: cost({ totalMicros: 0, tokens: (i + 1) * 1_000 }) }));
    await mount((g) => (g.current = month({ changes })));
    const names = bodyRows(tableWith(CHANGE_COLUMNS)).map((r) => cells(r)[0]);
    expect(names).toEqual(['change-12', 'change-11', 'change-10', 'change-9', 'change-8', 'change-7', 'change-6', 'change-5', 'change-4', 'change-3']);
    expect(text()).toContain('Changes qui consomment le plus de jetons');
  });

  it('says that no run started this month when the month is empty (scenario « Month without a run »)', async () => {
    await mount((g) => (g.current = month({ total: emptyCost, projects: [], models: [], changes: [] })));
    expect(text()).toContain('Aucun run ce mois-ci. Les coûts apparaissent dès le premier run.');
    expect(root.querySelector('table')).toBeNull();
  });

  it('says that the costs could not be read, that no amount is lost and to reload, when the dashboard does not answer (scenario « Costs not readable »)', async () => {
    await mount((g) => (g.monthResult = throwError(() => new GatewayUnreachableError())));
    const alert = norm(root.querySelector('[role=alert]')?.textContent);
    expect(alert).toContain(
      "Les coûts n'ont pas pu être lus : le tableau de bord ne répond pas. Aucun montant n'est perdu, les coûts se recalculent à partir des runs. Rechargez la page dans un instant.",
    );
    expect(root.querySelector('table')).toBeNull();
  });

  it('holds the gauge of its project in the column « Budget » of each row, in a table as wide as the page', async () => {
    await mount();
    const projects = tableWith(PROJECT_COLUMNS);
    const rows = bodyRows(projects);
    expect(rows.map((r) => r.querySelector('th')?.querySelector('nexus-budget-gauge'))).toEqual([null, null]);
    expect(projects.closest('section')?.classList.contains('wide')).toBe(true);
    const gauges = rows.map((r) => r.lastElementChild?.querySelector('nexus-budget-gauge'));
    expect(gauges.map((g) => g?.getAttribute('project'))).toEqual(['susan', 'park']);
    expect(plain(gauges[0]!.shadowRoot?.textContent)).toContain("10,00 € sur 50,00 € · 20 % · jusqu'au 31 déc.");
    expect(plain(gauges[1]!.shadowRoot?.textContent)).toContain('Aucun plafond');
    expect([...gauges[0]!.shadowRoot!.querySelectorAll('a')].map((a) => a.getAttribute('href'))).toContain('/budget?project=susan');
  });
});
