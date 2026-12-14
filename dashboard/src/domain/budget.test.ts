import { describe, expect, it } from 'vitest';
import {
  formatEuros,
  gaugeOf,
  InvalidAmountError,
  parseEuros,
  type BudgetEntry,
  type BudgetReading,
  type CapReading,
} from './budget';

// Intl writes U+202F and U+00A0 before « € », before « % » and between groups of digits.
// The class below is written with escapes; the expected strings use plain spaces.
const plain = (s: string): string => s.replace(/[\u202F\u00A0]/g, ' ');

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

describe('formatEuros', () => {
  it('writes micros as euros with two decimals in French', () => {
    expect(plain(formatEuros(41_000_000))).toBe('41,00 €');
  });
});

describe('parseEuros', () => {
  it('reads a whole amount', () => {
    expect(parseEuros('80')).toBe(80_000_000);
  });

  it('reads a decimal comma', () => {
    expect(parseEuros('80,5')).toBe(80_500_000);
  });

  it('reads a decimal dot', () => {
    expect(parseEuros('80.50')).toBe(80_500_000);
  });

  it('refuses more than two decimals', () => {
    expect(() => parseEuros('80,505')).toThrow(InvalidAmountError);
  });

  it('refuses a text that is not an amount, with the text in a typed property', () => {
    let caught: unknown;
    try {
      parseEuros('abc');
    } catch (e) {
      caught = e;
    }
    expect(caught).toBeInstanceOf(InvalidAmountError);
    expect((caught as InvalidAmountError).text).toBe('abc');
    expect((caught as InvalidAmountError).message).not.toContain('abc');
  });
});

describe('gaugeOf', () => {
  it('shows a warning with its figure, the end of the month and the warn token', () => {
    const entry: BudgetEntry = {
      project: 'acme',
      reading: reading({
        euros: { spent: 41_000_000, cap: 50_000_000, remaining: 9_000_000, share: 82, state: 'warning' },
      }),
    };

    const gauge = gaugeOf(entry);

    expect(gauge.kind).toBe('caps');
    if (gauge.kind !== 'caps') return;
    expect(gauge.caps).toHaveLength(1);
    const [euros] = gauge.caps;
    expect(euros.unit).toBe('euros');
    expect(euros.state).toBe('warning');
    expect(euros.label).toBe('Attention');
    expect(plain(euros.figure)).toBe('82 %');
    expect(euros.share).toBe(82);
    expect(euros.token).toBe('--pos-warn');
    expect(plain(euros.text)).toBe("41,00 € sur 50,00 € · 82 % · jusqu'au 31 déc.");
  });

  it('reads « Aucun plafond » when both caps are unset', () => {
    const gauge = gaugeOf({ project: 'acme', reading: reading() });

    expect(gauge).toEqual({ kind: 'unset', label: 'Aucun plafond' });
  });

  it('reads « Aucun plafond » when the project has no entry', () => {
    expect(gaugeOf(undefined)).toEqual({ kind: 'unset', label: 'Aucun plafond' });
  });

  it('shows the title and hint of an unreadable spend in place of the figures', () => {
    const entry: BudgetEntry = {
      project: 'acme',
      error: {
        code: 'budget_unreadable',
        title: 'La dépense du projet « acme » ne peut pas être lue',
        hint: 'Réessayez dans une minute.',
      },
    };

    expect(gaugeOf(entry)).toEqual({
      kind: 'error',
      code: 'budget_unreadable',
      title: 'La dépense du projet « acme » ne peut pas être lue',
      hint: 'Réessayez dans une minute.',
    });
  });
});
