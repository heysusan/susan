// @vitest-environment jsdom
import { of, throwError, type Observable } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import type { CostsGateway } from '../application/costs';
import { GatewayUnreachableError } from '../application/errors';
import type { Clock } from '../application/ports';
import type { Cost, ModelLine, MonthCosts } from '../domain/costs';
import { configureCosts } from './costs-services';
import './index';

const sonnet: ModelLine = { model: 'claude-sonnet-5-5', label: 'Sonnet 5.5', tokens: 182_000, amountMicros: 1_200_000, estimated: false };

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

class InMemoryCostsGateway implements CostsGateway {
  readonly askedRuns: string[] = [];
  readonly askedItems: string[] = [];
  result: Observable<Cost> = of(cost());
  run = (id: string): Observable<Cost> => {
    this.askedRuns.push(id);
    return this.result;
  };
  item = (id: string): Observable<Cost> => {
    this.askedItems.push(id);
    return this.result;
  };
  month = (): Observable<MonthCosts> => throwError(() => new GatewayUnreachableError());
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

async function mount(attribute: string, setup: (g: InMemoryCostsGateway) => void = () => undefined): Promise<void> {
  gateway = new InMemoryCostsGateway();
  setup(gateway);
  configureCosts(gateway, new FakeClock());
  document.body.innerHTML = `<nexus-cost-detail ${attribute}></nexus-cost-detail>`;
  const host = document.body.firstElementChild!;
  expect(host.shadowRoot, 'nexus-cost-detail is defined and has a shadow root').not.toBeNull();
  root = host.shadowRoot!;
  await settle();
}

/** Text with U+202F and U+00A0 (written by Intl.NumberFormat) and runs of spaces turned into one space. */
const norm = (s: string | null | undefined): string => (s ?? '').replace(/[  \s]+/g, ' ').trim();
const text = (): string => norm(root.textContent);
/** The `<dt>`/`<dd>` pairs of the `<dl>`, as [term, description]. */
const lines = (): string[][] => [...root.querySelectorAll('dl dt')].map((dt) => [norm(dt.textContent), norm(dt.nextElementSibling?.textContent)]);

describe('<nexus-cost-detail>', () => {
  it('shows the cost of a run on the three lines « Modèle », « Cluster » and « Total » (scenario « Priced cluster cost »)', async () => {
    await mount('run="r1"');
    expect(gateway.askedRuns).toEqual(['r1']);
    expect(lines()).toEqual([
      ['Modèle', '1,20 € · 182 k jetons · Sonnet 5.5'],
      ['Cluster', '0,04 € · calculé sur les ressources réservées'],
      ['Total', '1,24 €'],
    ]);
  });

  it('reads « tarif non configuré » without an amount on the line « Cluster » of a run whose cluster status is no-rate (scenario « Rates not configured »)', async () => {
    await mount('run="r1"', (g) => (g.result = of(cost({ cluster: { status: 'no-rate', amountMicros: 0, ongoing: false }, totalMicros: 1_200_000 }))));
    const cluster = lines().find(([term]) => term === 'Cluster');
    expect(cluster).toEqual(['Cluster', 'tarif non configuré']);
    expect(cluster![1]).not.toMatch(/€/);
  });

  it('shows the cost of an item on one card line (scenario « Card of an item with runs »)', async () => {
    await mount('item="i1"');
    expect(gateway.askedItems).toEqual(['i1']);
    expect(text()).toBe('Coût : 1,24 € (modèle 1,20 € · cluster 0,04 €) · 182 k jetons');
    expect(root.querySelector('dl')).toBeNull();
  });

  it('shows nothing for an item without runs', async () => {
    await mount('item="i1"', (g) => (g.result = of(cost({ models: [], modelMicros: 0, totalMicros: 0, cluster: { status: 'priced', amountMicros: 0, ongoing: false }, tokens: 0, runs: 0 }))));
    expect(gateway.askedItems).toEqual(['i1']);
    expect(text()).toBe('');
  });

  it('says that the cost is unavailable and to reload the page when the dashboard does not answer', async () => {
    await mount('run="r1"', (g) => (g.result = throwError(() => new GatewayUnreachableError())));
    expect(text()).toContain('Coût indisponible pour le moment. Rechargez la page pour le relire.');
    expect(text()).not.toMatch(/€/);
  });
});
