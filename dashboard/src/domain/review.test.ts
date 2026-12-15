import { describe, expect, it } from 'vitest';
import { blockingFindings, groupFindings, type ReviewFinding, type ReviewRecord } from './review';

const finding = (over: Partial<ReviewFinding>): ReviewFinding => ({
  reviewer: 'design',
  label: '',
  scope: 'proposal.md',
  finding: 'A finding',
  recommendation: 'A recommendation',
  rawSeverity: '',
  severity: null,
  ...over,
});

const record = (findings: readonly ReviewFinding[]): ReviewRecord => ({
  run: 'run-1',
  commit: '0123456789abcdef',
  status: 'waiting',
  counts: { blocking: 0, nonBlocking: 0, nitpick: 0 },
  findings,
});

// Change-page scenario « Findings shown »: one label `issue (blocking)`, one raw `Blocker`, two raw `Major`.
const labelled = finding({ reviewer: 'design', label: 'issue (blocking)', severity: 'blocking', finding: 'labelled' });
const rawBlocker = finding({ reviewer: 'style', rawSeverity: 'Blocker', severity: 'blocking', finding: 'raw' });
const major1 = finding({ reviewer: 'design', rawSeverity: 'Major', severity: 'non-blocking', finding: 'major 1' });
const major2 = finding({ reviewer: 'style', rawSeverity: 'Major', severity: 'non-blocking', finding: 'major 2' });
const nit = finding({ reviewer: 'design', label: 'nitpick', severity: 'nitpick', finding: 'nit' });
const praise = finding({ reviewer: 'comprehension', label: 'praise', rawSeverity: 'info', finding: 'praise' });

describe('groupFindings', () => {
  it('puts the blocking findings of both vocabularies first, then the non-blocking ones (Findings shown)', () => {
    const groups = groupFindings([major1, rawBlocker, major2, labelled]);

    expect(groups.map((g) => g.severity)).toEqual(['blocking', 'non-blocking']);
    expect(groups[0]?.findings).toEqual([labelled, rawBlocker]);
    expect(groups[1]?.findings).toEqual([major1, major2]);
  });

  it('lists an unclassified finding last, with its raw label and severity (Unclassified finding shown)', () => {
    const groups = groupFindings([praise, nit, major1, labelled]);

    expect(groups.map((g) => g.severity)).toEqual(['blocking', 'non-blocking', 'nitpick', null]);
    const last = groups[groups.length - 1];
    expect(last?.findings).toEqual([praise]);
    expect(last?.findings[0]?.label).toBe('praise');
    expect(last?.findings[0]?.rawSeverity).toBe('info');
  });

  it('orders a severity by reviewer and keeps the order of the file for one reviewer (Change page)', () => {
    const a1 = finding({ reviewer: 'design', severity: 'blocking', finding: 'a1' });
    const b1 = finding({ reviewer: 'style', severity: 'blocking', finding: 'b1' });
    const a2 = finding({ reviewer: 'design', severity: 'blocking', finding: 'a2' });
    const b2 = finding({ reviewer: 'style', severity: 'blocking', finding: 'b2' });

    expect(groupFindings([a1, b1, a2, b2])[0]?.findings).toEqual([a1, a2, b1, b2]);
  });

  it('gives no group for an empty review', () => {
    expect(groupFindings([])).toEqual([]);
  });
});

describe('blockingFindings', () => {
  it('gives the blocking findings of both vocabularies in the order of the file (Blockers in both vocabularies)', () => {
    expect(blockingFindings(record([major1, labelled, praise, rawBlocker, nit]))).toEqual([labelled, rawBlocker]);
  });

  it('gives no finding when the review has no blocking one', () => {
    expect(blockingFindings(record([major1, nit, praise]))).toEqual([]);
  });
});
