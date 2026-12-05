export type ClusterStatus = 'priced' | 'no-reservation' | 'no-rate';

export interface ModelLine {
  readonly model: string;
  readonly label: string;
  readonly tokens: number;
  readonly amountMicros: number | null;
  readonly estimated: boolean;
}

export interface Cost {
  readonly models: readonly ModelLine[];
  readonly modelMicros: number;
  readonly cluster: {
    readonly status: ClusterStatus;
    readonly amountMicros: number;
    readonly ongoing: boolean;
  };
  readonly totalMicros: number;
  readonly tokens: number;
  readonly unpricedTokens: number;
  readonly estimated: boolean;
  readonly runs: number;
}

export interface MonthCosts {
  readonly month: string;
  readonly total: Cost;
  readonly projects: readonly { project: string; cost: Cost }[];
  readonly models: readonly ModelLine[];
  readonly changes: readonly { change: string; cost: Cost }[];
}

const euros = new Intl.NumberFormat('fr-FR', { style: 'currency', currency: 'EUR' });
const integer = new Intl.NumberFormat('fr-FR', { maximumFractionDigits: 0 });
const oneDecimal = new Intl.NumberFormat('fr-FR', {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});

const CENT_MICROS = 10_000;
const SEP = ' · ';

export function formatEuros(micros: number): string {
  if (micros > 0 && micros < CENT_MICROS) {
    return `< ${euros.format(0.01)}`;
  }
  return euros.format(micros / 1_000_000);
}

export function formatTokens(n: number): string {
  if (n < 1_000) {
    return `${integer.format(n)} jetons`;
  }
  if (n < 1_000_000) {
    return `${integer.format(Math.round(n / 1_000))} k jetons`;
  }
  return `${oneDecimal.format(n / 1_000_000)} M jetons`;
}

export function modelLine(c: Cost): string {
  const [only, ...others] = c.models;
  const source = only !== undefined && others.length === 0 ? only.label : `${c.models.length} modèles`;
  const unpricedOnly = c.models.length > 0 && c.models.every((m) => m.amountMicros === null);
  const parts = unpricedOnly
    ? [formatTokens(c.tokens), source, 'prix inconnu']
    : [formatEuros(c.modelMicros), formatTokens(c.tokens), source];
  if (!unpricedOnly && c.unpricedTokens > 0) {
    parts.push(`dont ${formatTokens(c.unpricedTokens)} à prix inconnu`);
  }
  if (c.estimated) {
    parts.push('estimation');
  }
  return parts.join(SEP);
}

const CLUSTER_WITHOUT_AMOUNT: Record<Exclude<ClusterStatus, 'priced'>, string> = {
  'no-rate': 'tarif non configuré',
  'no-reservation': 'aucune ressource réservée',
};

export function clusterLine(c: Cost): string {
  const parts =
    c.cluster.status === 'priced'
      ? [formatEuros(c.cluster.amountMicros), 'calculé sur les ressources réservées']
      : [CLUSTER_WITHOUT_AMOUNT[c.cluster.status]];
  if (c.cluster.ongoing) {
    parts.push('en cours');
  }
  return parts.join(SEP);
}

export function totalLine(c: Cost): string {
  const parts = [formatEuros(c.totalMicros)];
  if (c.estimated) {
    parts.push('estimation');
  }
  if (c.cluster.ongoing) {
    parts.push('en cours');
  }
  return parts.join(SEP);
}

export function cardLine(c: Cost): string {
  const cluster =
    c.cluster.status === 'priced'
      ? `cluster ${formatEuros(c.cluster.amountMicros)}`
      : `cluster : ${CLUSTER_WITHOUT_AMOUNT[c.cluster.status]}`;
  return `Coût : ${formatEuros(c.totalMicros)} (modèle ${formatEuros(c.modelMicros)}${SEP}${cluster})${SEP}${formatTokens(c.tokens)}`;
}

export function currentMonth(now: Date): string {
  return now.toISOString().slice(0, 7);
}
