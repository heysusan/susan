import { type ClientMilestone, clientsOverview, type ClientSummary, isClientShow, pageCount } from './clients';

describe('Pages of the clients', () => {
  it('counts one page at least, and a page per started limit', () => {
    expect(pageCount({ total: 0, limit: 10 })).toBe(1);
    expect(pageCount({ total: 10, limit: 10 })).toBe(1);
    expect(pageCount({ total: 11, limit: 10 })).toBe(2);
  });
});

describe('Overview of the clients', () => {
  const now = new Date('2026-11-30T12:00:00Z');
  const DAY = 86_400_000;
  const client = (over: Partial<ClientSummary> = {}): ClientSummary => ({
    name: 'acme', kind: 'organization', favorite: false, repositories: 2, openCards: 3, awaitingYou: 1, failedRuns24h: 0,
    nextMilestone: null, lastActivity: new Date(now.getTime() - DAY), ...over,
  });
  const milestone = (late: boolean): ClientMilestone => ({ repository: 'acme/site', id: 1, title: 'Lancement', dueOn: now, late });

  it('counts the clients, sums their repositories, cards to handle and failed runs, and counts the clients with a failed run', () => {
    const overview = clientsOverview(
      [client({ failedRuns24h: 2 }), client({ name: 'beta', repositories: 5, awaitingYou: 4, failedRuns24h: 1 }), client({ name: 'zed', repositories: 0, awaitingYou: 0 })],
      now,
    );
    expect(overview).toMatchObject({ clients: 3, repositories: 7, awaitingYou: 5, failedRuns24h: 3, failingClients: 2 });
  });

  it('counts as active the clients with an activity over the last 30 days, the bound included', () => {
    const overview = clientsOverview(
      [
        client({ lastActivity: new Date(now.getTime() - 30 * DAY) }),
        client({ name: 'old', lastActivity: new Date(now.getTime() - 31 * DAY) }),
        client({ name: 'none', lastActivity: null }),
      ],
      now,
    );
    expect(overview.active30d).toBe(1);
  });

  it('counts the clients whose next milestone is late', () => {
    const overview = clientsOverview([client({ nextMilestone: milestone(true) }), client({ name: 'b', nextMilestone: milestone(false) }), client({ name: 'c' })], now);
    expect(overview.lateMilestones).toBe(1);
  });
});

describe('Filters of the clients', () => {
  it('accepts the four filters and nothing else', () => {
    expect(['active', 'favorites', 'failed', 'all'].every(isClientShow)).toBe(true);
    expect(isClientShow('ALL')).toBe(false);
    expect(isClientShow(null)).toBe(false);
  });
});
