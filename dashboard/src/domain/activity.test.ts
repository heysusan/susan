import type { Run } from './run';

process.env.TZ = 'Europe/Paris';

// Imported in each test, so that each test fails on its own while `activity.ts` is missing.
const hourlyActivity = async (runs: readonly Run[], at: Date) => (await import('./activity')).hourlyActivity(runs, at);

const HOUR = 3_600_000;
const now = new Date(Date.UTC(2026, 10, 24, 12, 0, 0));
const at = (ms: number) => new Date(now.getTime() - ms);
const run = (startedAt: Date, over: Partial<Run> = {}): Run => ({
  id: 'r1', workflow: 'apply', project: 'park', workflowReadable: true, status: 'completed', startedAt, finishedAt: startedAt, steps: [], ...over,
});

describe('hourly activity', () => {
  it('returns 24 one-hour intervals labelled by the local hour of their start, under a fixed clock', async () => {
    const activity = await hourlyActivity([], now);
    expect(activity.map((slot) => slot.hour)).toEqual([13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12]);
    expect(activity.every((slot) => slot.started === 0 && slot.failed === 0)).toBe(true);
  });

  describe('Historique partiel', () => {
    it('shows the six last hours that hold runs and leaves the other hours at zero', async () => {
      const runs = [0.5, 1.5, 2.5, 3.5, 4.5, 5.5].map((hours) => run(at(hours * HOUR)));
      runs.push(run(at(2.5 * HOUR), { status: 'failed' }));
      runs.push(run(at(3.5 * HOUR), { status: 'lost' }));
      runs.push(run(at(4.5 * HOUR), { status: 'failed', request: { id: 'q1', state: 'open' } }));

      const activity = await hourlyActivity(runs, now);

      expect(activity.map((slot) => slot.started)).toEqual([...Array<number>(18).fill(0), 1, 2, 2, 2, 1, 1]);
      expect(activity.map((slot) => slot.failed)).toEqual([...Array<number>(18).fill(0), 0, 0, 1, 1, 0, 0]);
    });
  });

  describe('the bounds of the window', () => {
    it('keeps runs started in ]now - 24 h, now] and puts each bound in the interval it closes', async () => {
      const activity = await hourlyActivity(
        [
          run(at(24 * HOUR)),
          run(at(24 * HOUR - 1)),
          run(at(23 * HOUR)),
          run(at(23 * HOUR - 1)),
          run(now),
          run(new Date(now.getTime() + 1)),
        ],
        now,
      );

      expect(activity).toHaveLength(24);
      expect(activity[0]?.started).toBe(2);
      expect(activity[1]?.started).toBe(1);
      expect(activity[23]?.started).toBe(1);
      expect(activity.reduce((sum, slot) => sum + slot.started, 0)).toBe(4);
    });
  });

  describe("Changement d'heure", () => {
    it('counts 24 intervals across the switch to winter time on 2026-10-25 and repeats the local hour 2', async () => {
      const switchDay = new Date(Date.UTC(2026, 9, 25, 12, 0, 0));

      const activity = await hourlyActivity([], switchDay);

      expect(activity).toHaveLength(24);
      expect(activity.map((slot) => slot.hour)).toEqual([14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 0, 1, 2, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12]);
    });
  });
});
