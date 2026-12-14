import { firstValueFrom, type Observable } from 'rxjs';
import { type BudgetEntry, type BudgetReading, InvalidAmountError, parseEuros } from '../domain/budget';
import { GatewayRejectedError } from './errors';

/** The caps sent to the server; `null` removes a cap. Euros in micros. */
export interface CapsChange {
  readonly tokens: number | null;
  readonly eurosMicros: number | null;
}

/** Budget reads and writes. Each stream emits once then completes, or fails with an error of `errors.ts`. */
export interface BudgetGateway {
  list(): Observable<readonly BudgetEntry[]>;
  get(project: string): Observable<BudgetReading>;
  setCaps(project: string, caps: CapsChange): Observable<BudgetReading>;
}

/** The caps as typed in the form; an empty field means no cap. */
export interface CapsInput {
  readonly tokens: string;
  readonly euros: string;
}

export type BudgetFailure =
  | { readonly kind: 'unknown-project'; readonly project: string }
  | { readonly kind: 'refused'; readonly code: string; readonly title: string; readonly hint: string };

export type BudgetLoad = { readonly kind: 'loaded'; readonly reading: BudgetReading } | BudgetFailure;
export type BudgetSave = { readonly kind: 'saved'; readonly reading: BudgetReading } | BudgetFailure;
export type BudgetList = { readonly kind: 'listed'; readonly entries: readonly BudgetEntry[] } | BudgetFailure;

const COUNT = /^\d+$/;

function count(text: string): number {
  if (!COUNT.test(text)) {
    throw new InvalidAmountError(text);
  }
  return Number(text);
}

function cap(text: string, parse: (t: string) => number): number | null {
  const t = text.trim();
  return t === '' ? null : parse(t);
}

// ponytail: an unreachable server or a refusal without title and hint propagates; the page shows it as a failed read.
function failure(error: unknown, project: string): BudgetFailure {
  if (error instanceof GatewayRejectedError) {
    if (error.code === 'project_unknown') {
      return { kind: 'unknown-project', project };
    }
    if (error.code !== null && error.refusal !== null) {
      return { kind: 'refused', code: error.code, ...error.refusal };
    }
  }
  throw error;
}

export class BudgetBoard {
  constructor(private readonly gateway: BudgetGateway) {}

  async list(): Promise<BudgetList> {
    try {
      return { kind: 'listed', entries: await firstValueFrom(this.gateway.list()) };
    } catch (error) {
      return failure(error, '');
    }
  }

  async load(project: string): Promise<BudgetLoad> {
    try {
      return { kind: 'loaded', reading: await firstValueFrom(this.gateway.get(project)) };
    } catch (error) {
      return failure(error, project);
    }
  }

  /** Throws `InvalidAmountError` when a field is neither empty nor an amount. */
  async setCaps(project: string, input: CapsInput): Promise<BudgetSave> {
    const caps: CapsChange = { tokens: cap(input.tokens, count), eurosMicros: cap(input.euros, parseEuros) };
    try {
      return { kind: 'saved', reading: await firstValueFrom(this.gateway.setCaps(project, caps)) };
    } catch (error) {
      return failure(error, project);
    }
  }
}
