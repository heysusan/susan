import { describe, expect, it } from 'vitest';
import { COLUMNS } from '../domain/board';
import type { Run } from '../domain/run';
import { ACTION, BLOCKED, BUDGET_STATE, COLUMN, formatRelative, ITEM_STATUS, reviewStatusLabel, runStatus, STOPPED_FOR_BUDGET } from './labels';

const shown = (s: { glyph: string; label: string }): string => `${s.glyph} ${s.label}`;

describe('Item status labels', () => {
  it('shows each item status with its glyph and French label', () => {
    expect(Object.fromEntries(Object.entries(ITEM_STATUS).map(([status, s]) => [status, shown(s)]))).toEqual({
      backlog: '○ Idée',
      ready: '● Prêt',
      'in-progress': '▶︎ En cours',
      'awaiting-answer': '⏸︎ En attente de votre réponse',
      'in-review': '◎ En revue',
      done: '✓ Terminé',
    });
  });

  it('keeps a text presentation for the glyphs of in-progress and awaiting-answer', () => {
    expect(ITEM_STATUS['in-progress'].glyph.endsWith('︎')).toBe(true);
    expect(ITEM_STATUS['awaiting-answer'].glyph.endsWith('︎')).toBe(true);
  });

  it('shows a blocked item as « ⊘ Bloqué »', () => {
    expect(shown(BLOCKED)).toBe('⊘ Bloqué');
  });
});

describe('Board labels', () => {
  it('shows the seven columns of the board in their order with their glyph and French label', () => {
    expect(COLUMNS.map((c) => shown(COLUMN[c]))).toEqual([
      '○ Idée',
      '◐ Conception',
      '● Prêt',
      '▶\uFE0E En cours',
      '⏸\uFE0E Réponse attendue',
      '◎ En relecture',
      '✓ Fait',
    ]);
    expect(Object.keys(COLUMN)).toEqual([...COLUMNS]);
  });

  it('keeps a text presentation for the glyphs of the in-progress and awaiting-answer columns', () => {
    expect(COLUMN['in-progress'].glyph.endsWith('\uFE0E')).toBe(true);
    expect(COLUMN['awaiting-answer'].glyph.endsWith('\uFE0E')).toBe(true);
  });

  it('names the eight actions of a card', () => {
    expect(ACTION).toEqual({
      draft: 'Rédiger le change',
      review: 'Faire relire',
      accept: 'Accepter',
      revise: 'Traiter les remarques',
      apply: 'Tout réaliser',
      sync: 'Mettre à jour les spécifications',
      archive: 'Archiver',
      confirm: 'Prêt',
    });
  });
});

describe('Review status labels', () => {
  it('names the five statuses of a review record (Review on a card)', () => {
    expect(['clean', 'waiting', 'accepted', 'revise', 'abandoned'].map((s) => reviewStatusLabel(s))).toEqual([
      'Aucun bloquant',
      'En attente de votre décision',
      'Accepté malgré les bloquants',
      'À réviser',
      'Abandonné',
    ]);
  });

  it('reads « Statut reviewing » for a status it does not name (Review on a card)', () => {
    expect(reviewStatusLabel('reviewing')).toBe('Statut reviewing');
  });
});

describe('Relative time', () => {
  const now = new Date('2026-11-30T12:00:00Z');
  const before = (ms: number): Date => new Date(now.getTime() - ms);

  it('says how long ago, in the largest unit that fits', () => {
    expect(formatRelative(before(30_000), now)).toBe('maintenant');
    expect(formatRelative(before(5 * 60_000), now)).toBe('il y a 5 minutes');
    expect(formatRelative(before(3 * 3_600_000), now)).toBe('il y a 3 heures');
    expect(formatRelative(before(86_400_000), now)).toBe('hier');
    expect(formatRelative(before(10 * 86_400_000), now)).toBe('il y a 10 jours');
    expect(formatRelative(before(60 * 86_400_000), now)).toBe('il y a 2 mois');
    expect(formatRelative(before(400 * 86_400_000), now)).toBe("l’année dernière");
  });
});

describe('Budget labels', () => {
  it('gives each budget state a glyph and a French label', () => {
    expect(Object.fromEntries(Object.entries(BUDGET_STATE).map(([state, s]) => [state, s.label]))).toEqual({
      ok: 'Dans le budget',
      warning: 'Attention',
      exhausted: 'Plafond atteint',
      unset: 'Aucun plafond',
    });
    for (const s of Object.values(BUDGET_STATE)) {
      expect(s.glyph.trim()).not.toBe('');
    }
  });

  it('marks an item stopped for budget as « Arrêté pour budget » with a glyph', () => {
    expect(STOPPED_FOR_BUDGET.label).toBe('Arrêté pour budget');
    expect(STOPPED_FOR_BUDGET.glyph.trim()).not.toBe('');
  });
});

describe('runStatus', () => {
  const run = (over: Partial<Run>): Run => ({
    id: 'r1', workflow: 'apply-change', project: 'acme', workflowReadable: false, status: 'cancelled',
    startedAt: new Date(0), finishedAt: new Date(1), steps: [], ...over,
  });

  it('reads « Annulé · budget » for a run cancelled for budget (scenario « Run list »)', () => {
    expect(runStatus(run({ cancelCause: 'budget' }))).toEqual({ glyph: '–', label: 'Annulé · budget', css: 'status-cancelled' });
    expect(runStatus(run({ cancelCause: 'requested' })).label).toBe('Annulé');
  });
});
