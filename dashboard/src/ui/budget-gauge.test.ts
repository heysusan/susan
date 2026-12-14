// @vitest-environment jsdom
import { type Observable, of, throwError } from 'rxjs';
import { describe, expect, it } from 'vitest';
import type { BudgetGateway } from '../application/budget';
import { GatewayUnreachableError } from '../application/errors';
import type { BudgetEntry, BudgetReading, CapReading } from '../domain/budget';
import { configureBudget } from './index';

// Intl writes U+202F and U+00A0 before « € », before « % » and between groups of digits.
// The class below is written with escapes; the expected strings use plain spaces.
const plain = (s: string | null | undefined): string => (s ?? '').replace(/[\u202F\u00A0]/g, ' ').replace(/\s+/g, ' ').trim();

const unset: CapReading = { spent: 0, cap: null, remaining: 0, share: 0, state: 'unset' };

const reading = (over: Partial<BudgetReading> = {}): BudgetReading => ({
  project: 'acme',
  monthEnd: '2026-12-31T23:59:59Z',
  tokens: unset,
  euros: unset,
  cancelledRuns: [],
  history: [],
  ...over,
});

const warning: BudgetEntry = {
  project: 'acme',
  reading: reading({ euros: { spent: 41_000_000, cap: 50_000_000, remaining: 9_000_000, share: 82, state: 'warning' } }),
};

const unreadable: BudgetEntry = {
  project: 'acme',
  error: {
    code: 'budget_unreadable',
    title: 'La dépense du projet « acme » ne peut pas être lue',
    hint: "Aucune nouvelle exécution du projet ne démarre tant que sa dépense reste illisible ; les exécutions en cours continuent. Réessayez dans une minute ; si l'erreur persiste, vérifiez le stockage de la consommation de l'opérateur.",
  },
};

class InMemoryBudgetGateway implements BudgetGateway {
  constructor(private readonly entries: readonly BudgetEntry[]) {}
  list = (): Observable<readonly BudgetEntry[]> => of(this.entries);
  get = (): Observable<BudgetReading> => throwError(() => new GatewayUnreachableError());
  setCaps = (): Observable<BudgetReading> => throwError(() => new GatewayUnreachableError());
}

const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));
const settle = async () => {
  await frame();
  await new Promise((r) => setTimeout(r, 0));
  await frame();
};

async function mount(entries: readonly BudgetEntry[]): Promise<ShadowRoot> {
  configureBudget(new InMemoryBudgetGateway(entries));
  document.body.innerHTML = '<nexus-budget-gauge project="acme"></nexus-budget-gauge>';
  const host = document.body.firstElementChild!;
  expect(host.shadowRoot, 'nexus-budget-gauge is defined and has a shadow root').not.toBeNull();
  await settle();
  return host.shadowRoot!;
}

describe('<nexus-budget-gauge>', () => {
  it('reads the spend, the cap, the share and the end of the month with the label « Attention » (scenario « Warning »)', async () => {
    const root = await mount([warning]);
    expect(plain(root.textContent)).toContain("41,00 € sur 50,00 € · 82 % · jusqu'au 31 déc.");
    expect(plain(root.textContent)).toContain('Attention');
  });

  it('gives the share to assistive technologies as a meter named « Budget en euros » (scenario « Screen reader »)', async () => {
    const root = await mount([warning]);
    const meter = root.querySelector('[role="meter"]');
    expect(meter, 'the meter of the euro cap').not.toBeNull();
    expect(meter!.getAttribute('aria-valuenow')).toBe('82');
    expect(meter!.getAttribute('aria-label')).toBe('Budget en euros');
    expect(plain(meter!.textContent)).toContain('Attention');
  });

  it('links to the Budget page of its project', async () => {
    const root = await mount([warning]);
    const links = [...root.querySelectorAll('a')].map((a) => a.getAttribute('href'));
    expect(links).toContain('/budget?project=acme');
  });

  it('reads « Aucun plafond » with a link « Fixer un plafond » when both caps are unset (scenario « No cap »)', async () => {
    const root = await mount([{ project: 'acme', reading: reading() }]);
    expect(plain(root.textContent)).toContain('Aucun plafond');
    const link = [...root.querySelectorAll('a')].find((a) => plain(a.textContent) === 'Fixer un plafond');
    expect(link, 'the link « Fixer un plafond »').not.toBeUndefined();
    expect(link!.getAttribute('href')).toBe('/budget?project=acme');
    expect(root.querySelector('[role="meter"]')).toBeNull();
  });

  it('reads « Aucun plafond » with a link « Fixer un plafond » when the project has no entry in the list (scenario « No cap »)', async () => {
    const root = await mount([{ project: 'beta', reading: reading({ project: 'beta' }) }]);
    expect(plain(root.textContent)).toContain('Aucun plafond');
    const link = [...root.querySelectorAll('a')].find((a) => plain(a.textContent) === 'Fixer un plafond');
    expect(link!.getAttribute('href')).toBe('/budget?project=acme');
  });

  it('shows the title and hint of the operator in place of the figures for an entry with budget_unreadable (scenario « Spend that cannot be read »)', async () => {
    const root = await mount([unreadable]);
    const text = plain(root.textContent);
    expect(text).toContain('La dépense du projet « acme » ne peut pas être lue');
    expect(text).toContain('Aucune nouvelle exécution du projet ne démarre tant que sa dépense reste illisible');
    expect(root.querySelector('[role="meter"]')).toBeNull();
    expect(text).not.toMatch(/€|%/);
  });
});

class UnreachableBudgetGateway extends InMemoryBudgetGateway {
  constructor() {
    super([]);
  }
  override list = (): Observable<readonly BudgetEntry[]> => throwError(() => new GatewayUnreachableError());
}

describe('Budget gauge when the budget API does not answer', () => {
  it('says the budget is unavailable and keeps the link to the Budget page', async () => {
    configureBudget(new UnreachableBudgetGateway());
    document.body.innerHTML = '<nexus-budget-gauge project="acme"></nexus-budget-gauge>';
    await settle();
    const root = document.body.firstElementChild!.shadowRoot!;

    expect(plain(root.querySelector('[role="status"]')?.textContent)).toContain('Budget indisponible');
    expect(root.querySelector('a')?.getAttribute('href')).toBe('/budget?project=acme');
  });
});
