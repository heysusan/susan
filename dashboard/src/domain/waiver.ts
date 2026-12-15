// The form checks mirror domain.NewWaiver of the server.

export interface WaiverForm {
  readonly gate: string;
  readonly reason: string;
  readonly author: string;
  readonly days: number;
}

export interface Waiver {
  readonly gate: string;
  readonly reason: string;
  /** The name the person typed; nothing authenticates it. */
  readonly author: string;
  /** YYYY-MM-DD, UTC. */
  readonly granted: string;
  /** YYYY-MM-DD, UTC. */
  readonly expires: string;
  /** False once the expiry date is past. */
  readonly valid: boolean;
}

export type WaiverField = 'gate' | 'reason' | 'author' | 'days';

const KEBAB_CASE = /^[a-z0-9]+(-[a-z0-9]+)*$/;

const oneLine = (s: string): boolean => s.trim() !== '' && !/[\r\n]/.test(s);

/** The first field of the form that the server would refuse, or null when the form is valid. */
export function invalidWaiverField(form: WaiverForm): WaiverField | null {
  if (!KEBAB_CASE.test(form.gate)) return 'gate';
  if (!oneLine(form.reason)) return 'reason';
  if (!oneLine(form.author)) return 'author';
  if (!Number.isInteger(form.days) || form.days < 1 || form.days > 30) return 'days';
  return null;
}
