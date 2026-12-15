export type ReviewSeverity = 'blocking' | 'non-blocking' | 'nitpick';

/** A finding of an EGM review record; severity is null when neither the label nor the raw severity classifies it. */
export interface ReviewFinding {
  readonly reviewer: string;
  readonly label: string;
  readonly scope: string;
  readonly finding: string;
  readonly recommendation: string;
  readonly rawSeverity: string;
  readonly severity: ReviewSeverity | null;
}

/** The EGM review record of a change (egm-review.json), findings in the order of the file. */
export interface ReviewRecord {
  readonly run: string | null;
  readonly commit: string | null;
  readonly status: string | null;
  readonly counts: { readonly blocking: number; readonly nonBlocking: number; readonly nitpick: number };
  readonly findings: readonly ReviewFinding[];
}

export interface FindingGroup {
  readonly severity: ReviewSeverity | null;
  readonly findings: readonly ReviewFinding[];
}

const SEVERITY_ORDER: readonly (ReviewSeverity | null)[] = ['blocking', 'non-blocking', 'nitpick', null];

/** Groups the findings by severity (unclassified last), each group ordered by reviewer, file order kept per reviewer. */
export function groupFindings(findings: readonly ReviewFinding[]): FindingGroup[] {
  return SEVERITY_ORDER.map((severity) => ({
    severity,
    // Array.prototype.sort is stable: the file order stays inside one reviewer.
    findings: findings
      .filter((f) => f.severity === severity)
      .sort((a, b) => (a.reviewer < b.reviewer ? -1 : a.reviewer > b.reviewer ? 1 : 0)),
  })).filter((group) => group.findings.length > 0);
}

/** The blocking findings of the record, in the order of the file. */
export function blockingFindings(record: ReviewRecord): ReviewFinding[] {
  return record.findings.filter((f) => f.severity === 'blocking');
}
