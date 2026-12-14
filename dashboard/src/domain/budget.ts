import { formatEuros, formatTokens } from './costs';

export { formatEuros, formatTokens };

export type CapState = 'unset' | 'ok' | 'warning' | 'exhausted';
export type CapUnit = 'tokens' | 'euros';

export interface CapReading {
  readonly spent: number;
  readonly cap: number | null;
  readonly remaining: number;
  readonly share: number;
  readonly state: CapState;
}

export interface CapChange {
  readonly at: string;
  readonly author: string;
  readonly kind: CapUnit;
  readonly old: number | null;
  readonly new: number | null;
}

export interface BudgetReading {
  readonly project: string;
  readonly monthEnd: string;
  readonly tokens: CapReading;
  readonly euros: CapReading;
  readonly cancelledRuns: readonly string[];
  readonly history: readonly CapChange[];
}

export interface BudgetRefusal {
  readonly code: string;
  readonly title: string;
  readonly hint: string;
}

export type BudgetEntry =
  | { readonly project: string; readonly reading: BudgetReading; readonly error?: undefined }
  | { readonly project: string; readonly error: BudgetRefusal; readonly reading?: undefined };

export class InvalidAmountError extends Error {
  constructor(readonly text: string, options?: { cause?: unknown }) {
    super('The text is not an amount in euros with two decimals at most.', options);
    this.name = 'InvalidAmountError';
  }
}

const AMOUNT = /^(\d+)(?:[.,](\d{1,2}))?$/;

export function parseEuros(text: string): number {
  const m = AMOUNT.exec(text.trim());
  if (m === null) {
    throw new InvalidAmountError(text);
  }
  const cents = Number(m[1]) * 100 + Number((m[2] ?? '').padEnd(2, '0'));
  return cents * 10_000;
}

export interface CapGauge {
  readonly unit: CapUnit;
  readonly state: Exclude<CapState, 'unset'>;
  readonly label: string;
  readonly figure: string;
  readonly share: number;
  readonly token: string;
  readonly text: string;
}

export type Gauge =
  | { readonly kind: 'unset'; readonly label: string }
  | { readonly kind: 'caps'; readonly caps: readonly [CapGauge, ...CapGauge[]] }
  | { readonly kind: 'error'; readonly code: string; readonly title: string; readonly hint: string };

const LABEL: Record<CapState, string> = {
  ok: 'Dans le budget',
  warning: 'Attention',
  exhausted: 'Plafond atteint',
  unset: 'Aucun plafond',
};

const TOKEN: Record<Exclude<CapState, 'unset'>, string> = {
  ok: '--pos-ok',
  warning: '--pos-warn',
  exhausted: '--pos-err',
};

const percent = new Intl.NumberFormat('fr-FR', { style: 'percent', maximumFractionDigits: 0 });
const dayMonth = new Intl.DateTimeFormat('fr-FR', { day: 'numeric', month: 'short', timeZone: 'UTC' });

function capGauge(unit: CapUnit, c: CapReading, monthEnd: string): CapGauge | null {
  if (c.state === 'unset' || c.cap === null) {
    return null;
  }
  const amount = unit === 'euros' ? formatEuros : formatTokens;
  const figure = percent.format(c.share / 100);
  return {
    unit,
    state: c.state,
    label: LABEL[c.state],
    figure,
    share: c.share,
    token: TOKEN[c.state],
    text: `${amount(c.spent)} sur ${amount(c.cap)} · ${figure} · jusqu'au ${dayMonth.format(new Date(monthEnd))}`,
  };
}

export function gaugeOf(entry: BudgetEntry | undefined): Gauge {
  if (entry === undefined) {
    return { kind: 'unset', label: LABEL.unset };
  }
  if (entry.error !== undefined) {
    return { kind: 'error', code: entry.error.code, title: entry.error.title, hint: entry.error.hint };
  }
  const r = entry.reading;
  const caps = [capGauge('tokens', r.tokens, r.monthEnd), capGauge('euros', r.euros, r.monthEnd)].filter(
    (g): g is CapGauge => g !== null,
  );
  const [first, ...rest] = caps;
  return first === undefined ? { kind: 'unset', label: LABEL.unset } : { kind: 'caps', caps: [first, ...rest] };
}
