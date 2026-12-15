import { firstValueFrom, type Observable } from 'rxjs';
import type { ReviewRecord } from '../domain/review';
import type { Waiver, WaiverField, WaiverForm } from '../domain/waiver';
import { GatewayRejectedError } from './errors';

/** Review and waiver reads and writes. Each stream emits once then completes, or fails with an error of `errors.ts`. */
export interface ChangeGateway {
  review(itemId: string): Observable<ReviewRecord>;
  waivers(itemId: string): Observable<readonly Waiver[]>;
  grant(itemId: string, form: WaiverForm): Observable<Waiver>;
}

export type ReviewLoad =
  | { readonly kind: 'loaded'; readonly record: ReviewRecord }
  | { readonly kind: 'none' }
  | { readonly kind: 'unreadable' };

export type WaiverGrant =
  | { readonly kind: 'granted'; readonly waiver: Waiver }
  | { readonly kind: 'refused'; readonly field: WaiverField };

const WAIVER_FIELDS: readonly string[] = ['gate', 'reason', 'author', 'days'] satisfies WaiverField[];

const isWaiverField = (field: string | null): field is WaiverField => field !== null && WAIVER_FIELDS.includes(field);

// ponytail: an unreachable server or any other refusal propagates; the page shows it as a failed read.
export class ChangeBoard {
  constructor(private readonly gateway: ChangeGateway) {}

  async review(itemId: string): Promise<ReviewLoad> {
    try {
      return { kind: 'loaded', record: await firstValueFrom(this.gateway.review(itemId)) };
    } catch (error) {
      if (error instanceof GatewayRejectedError && error.code === 'review_not_found') {
        return { kind: 'none' };
      }
      if (error instanceof GatewayRejectedError && error.code === 'review_unreadable') {
        return { kind: 'unreadable' };
      }
      throw error;
    }
  }

  waivers(itemId: string): Promise<readonly Waiver[]> {
    return firstValueFrom(this.gateway.waivers(itemId));
  }

  async grant(itemId: string, form: WaiverForm): Promise<WaiverGrant> {
    try {
      return { kind: 'granted', waiver: await firstValueFrom(this.gateway.grant(itemId, form)) };
    } catch (error) {
      if (error instanceof GatewayRejectedError && error.code === 'invalid_waiver' && isWaiverField(error.field)) {
        return { kind: 'refused', field: error.field };
      }
      throw error;
    }
  }
}
