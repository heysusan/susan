import { describe, expect, it } from 'vitest';
import { invalidWaiverField, type WaiverForm } from './waiver';

// The form checks mirror domain.NewWaiver of the server (gate-waivers « Recording a waiver »).
const form = (over: Partial<WaiverForm> = {}): WaiverForm => ({
  gate: 'scope',
  reason: 'Fichier généré hors du change',
  author: 'Grégory',
  days: 30,
  ...over,
});

describe('invalidWaiverField', () => {
  it('accepts a gate in kebab-case, a reason and a name on one line, and 30 days (Waiver granted)', () => {
    expect(invalidWaiverField(form())).toBeNull();
    expect(invalidWaiverField(form({ gate: 'red-gate-2', days: 1 }))).toBeNull();
  });

  it.each(['', 'Scope', 'red_gate', 'red--gate', '-scope', 'scope-', 'red gate'])(
    'refuses the gate %j that is not in kebab-case',
    (gate) => {
      expect(invalidWaiverField(form({ gate }))).toBe('gate');
    },
  );

  it.each(['', '   ', 'first line\nsecond line', 'first line\rsecond line'])(
    'refuses the reason %j made of spaces or of two lines (Reason missing)',
    (reason) => {
      expect(invalidWaiverField(form({ reason }))).toBe('reason');
    },
  );

  it.each(['', '  ', 'Grégory\nPlanchat'])('refuses the name %j that is blank or on two lines', (author) => {
    expect(invalidWaiverField(form({ author }))).toBe('author');
  });

  it.each([0, 31, 45, -1, 1.5, Number.NaN])('refuses a duration of %d days (Duration above 30 days)', (days) => {
    expect(invalidWaiverField(form({ days }))).toBe('days');
  });
});
