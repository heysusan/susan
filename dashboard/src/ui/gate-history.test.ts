import { beforeEach, describe, expect, it } from 'vitest';
import type { GateEvent } from '../domain/backlog';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let G: typeof import('./gate-history');
const MODULE = './gate-history';
beforeEach(async () => {
  G = (await import(/* @vite-ignore */ MODULE)) as typeof import('./gate-history');
});

const TYPES = [
  'verification_requested', 'verification_refused', 'verification_passed', 'verification_failed',
  'main_moved', 'branch_moved', 'forge_refused', 'main_advanced',
] as const;

const event = (type: (typeof TYPES)[number], minute: number, over: Record<string, unknown> = {}): GateEvent =>
  ({ type, at: new Date(`2026-12-16T10:${String(minute).padStart(2, '0')}:00Z`), branch: 'change/export-csv', ...over }) as GateEvent;

/** The gate of `export-csv`: requested by alice, passed at m1, then refused by the forge with 405. */
const history: readonly GateEvent[] = [
  event('verification_requested', 0, { run: 'run-m', author: 'alice', commit: 'b0c1d2e3f4a5b6c7d8e9' }),
  event('verification_passed', 5, { run: 'run-m', commit: 'a1b2c3d4e5f6a7b8c9d0' }),
  event('forge_refused', 6, { commit: 'a1b2c3d4e5f6a7b8c9d0', status: 405 }),
];

describe('Gate history on a card', () => {
  it('says on its first line that the forge rejected the advance with the status 405 and that main did not move (Forge refusal in the history)', () => {
    const lines = G.gateHistoryLines(history);
    expect(lines).toHaveLength(3);
    expect(lines[0]).toMatch(/forge/);
    expect(lines[0]).toContain('405');
    expect(lines[0]).toMatch(/main n'a pas bougé/);
  });

  it('lists the events most recent first, each with its commit cut to 7 characters and its author when set', () => {
    const lines = G.gateHistoryLines(history);
    expect(lines[0]).toContain('a1b2c3d');
    expect(lines[0]).not.toContain('a1b2c3d4');
    expect(lines[2]).toContain('b0c1d2e');
    expect(lines[2]).toContain('alice');
    expect(lines[1]).not.toContain('alice');
  });

  it('gives the code and the paths of a refused verification', () => {
    const [line] = G.gateHistoryLines([event('verification_refused', 1, { code: 'tooling_changed', paths: ['.awf/workflows/merge-change.yaml'] })]);
    expect(line).toContain('tooling_changed');
    expect(line).toContain('.awf/workflows/merge-change.yaml');
  });

  it('gives one French label per event type', () => {
    const labels = TYPES.map((t) => G.GATE_EVENT[t]);
    for (const [i, label] of labels.entries()) {
      expect(label, TYPES[i]).toMatch(/\S/);
      expect(label, TYPES[i]).not.toContain('_');
    }
    expect(new Set(labels).size).toBe(TYPES.length);
  });
});
