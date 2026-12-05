import {
  cardLine,
  clusterLine,
  currentMonth,
  formatEuros,
  formatTokens,
  modelLine,
  totalLine,
  type Cost,
  type ModelLine,
} from './costs';

// Intl writes U+202F and U+00A0 as separators; the comparisons read plain spaces.
const plain = (s: string): string => s.replace(/[  ]/g, ' ');

const sonnet = (over: Partial<ModelLine> = {}): ModelLine => ({
  model: 'claude-sonnet-5-5',
  label: 'Sonnet 5.5',
  tokens: 182_000,
  amountMicros: 1_240_000,
  estimated: false,
  ...over,
});

const unknown: ModelLine = {
  model: 'unknown',
  label: 'unknown',
  tokens: 40_000,
  amountMicros: null,
  estimated: false,
};

const cost = (over: Partial<Cost> = {}): Cost => ({
  models: [sonnet()],
  modelMicros: 1_240_000,
  cluster: { status: 'priced', amountMicros: 40_000, ongoing: false },
  totalMicros: 1_280_000,
  tokens: 182_000,
  unpricedTokens: 0,
  estimated: false,
  runs: 1,
  ...over,
});

describe('Format of an amount', () => {
  it('writes one priced model as amount, tokens and display name', () => {
    expect(plain(modelLine(cost()))).toBe('1,24 € · 182 k jetons · Sonnet 5.5');
  });

  it('writes a model without a price as tokens, model and prix inconnu, never an amount', () => {
    const c = cost({ models: [unknown], modelMicros: 0, tokens: 40_000, unpricedTokens: 40_000 });
    expect(plain(modelLine(c))).toBe('40 k jetons · unknown · prix inconnu');
  });

  it('ends a mix of priced and unpriced models with the unpriced tokens', () => {
    const c = cost({ models: [sonnet(), unknown], tokens: 222_000, unpricedTokens: 40_000 });
    expect(plain(modelLine(c))).toBe(
      '1,24 € · 222 k jetons · 2 modèles · dont 40 k jetons à prix inconnu',
    );
  });

  it('writes two priced models as 2 modèles', () => {
    const opus = sonnet({ model: 'claude-opus-5-5', label: 'Opus 5.5', tokens: 118_000, amountMicros: 760_000 });
    const c = cost({ models: [sonnet(), opus], modelMicros: 2_000_000, tokens: 300_000 });
    expect(plain(modelLine(c))).toBe('2,00 € · 300 k jetons · 2 modèles');
  });

  it('ends an estimate with estimation', () => {
    const c = cost({ models: [sonnet({ estimated: true })], estimated: true });
    expect(plain(modelLine(c))).toMatch(/ · estimation$/);
  });

  it('writes an amount below one cent as < 0,01 €', () => {
    expect(plain(formatEuros(5_000))).toBe('< 0,01 €');
  });

  it('writes a zero amount as 0,00 €', () => {
    expect(plain(formatEuros(0))).toBe('0,00 €');
  });

  it('writes tokens under a thousand as they are', () => {
    expect(plain(formatTokens(999))).toBe('999 jetons');
  });

  it('writes a thousand tokens as 1 k jetons', () => {
    expect(plain(formatTokens(1_000))).toBe('1 k jetons');
  });

  it('rounds tokens to the thousand', () => {
    expect(plain(formatTokens(182_400))).toBe('182 k jetons');
  });

  it('writes millions of tokens with one decimal', () => {
    expect(plain(formatTokens(1_249_999))).toBe('1,2 M jetons');
  });
});

describe('Cluster cost and total shown apart', () => {
  it('writes a priced cluster cost as calculated on the reserved resources', () => {
    expect(plain(clusterLine(cost()))).toBe('0,04 € · calculé sur les ressources réservées');
  });

  it('writes tarif non configuré without an amount when the rates are not configured', () => {
    const c = cost({ cluster: { status: 'no-rate', amountMicros: 0, ongoing: false } });
    expect(plain(clusterLine(c))).toBe('tarif non configuré');
  });

  it('writes aucune ressource réservée for a run without reservation', () => {
    const c = cost({ cluster: { status: 'no-reservation', amountMicros: 0, ongoing: false } });
    expect(plain(clusterLine(c))).toBe('aucune ressource réservée');
  });

  it('ends the cluster line of an active run with en cours', () => {
    const c = cost({ cluster: { status: 'priced', amountMicros: 40_000, ongoing: true } });
    expect(plain(clusterLine(c))).toMatch(/ · en cours$/);
  });

  it('writes the total as its amount', () => {
    expect(plain(totalLine(cost()))).toBe('1,28 €');
  });

  it('ends the total of an estimate with estimation', () => {
    expect(plain(totalLine(cost({ estimated: true })))).toBe('1,28 € · estimation');
  });

  it('ends the total of an active run with en cours', () => {
    const c = cost({ cluster: { status: 'priced', amountMicros: 40_000, ongoing: true } });
    expect(plain(totalLine(c))).toBe('1,28 € · en cours');
  });
});

describe('Cost on the run page and on a card', () => {
  const card = (over: Partial<Cost>): Cost =>
    cost({
      models: [sonnet({ amountMicros: 1_200_000 })],
      modelMicros: 1_200_000,
      runs: 3,
      ...over,
    });

  it('writes the card of an item with runs on one line', () => {
    const c = card({
      cluster: { status: 'priced', amountMicros: 40_000, ongoing: false },
      totalMicros: 1_240_000,
    });
    expect(plain(cardLine(c))).toBe('Coût : 1,24 € (modèle 1,20 € · cluster 0,04 €) · 182 k jetons');
  });

  it('writes tarif non configuré on the card when the cluster rate is missing', () => {
    const c = card({
      cluster: { status: 'no-rate', amountMicros: 0, ongoing: false },
      totalMicros: 1_200_000,
    });
    expect(plain(cardLine(c))).toBe(
      'Coût : 1,20 € (modèle 1,20 € · cluster : tarif non configuré) · 182 k jetons',
    );
  });

  it('writes aucune ressource réservée on the card of a run without reservation', () => {
    const c = card({
      cluster: { status: 'no-reservation', amountMicros: 0, ongoing: false },
      totalMicros: 1_200_000,
    });
    expect(plain(cardLine(c))).toBe(
      'Coût : 1,20 € (modèle 1,20 € · cluster : aucune ressource réservée) · 182 k jetons',
    );
  });
});

describe('currentMonth', () => {
  it('reads the month in UTC', () => {
    expect(currentMonth(new Date('2026-11-30T23:30:00-02:00'))).toBe('2026-12');
  });
});
