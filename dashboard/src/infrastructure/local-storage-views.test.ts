// @vitest-environment jsdom
import { LocalStorageViews } from './local-storage-views';

beforeEach(() => window.localStorage.clear());
afterEach(() => vi.restoreAllMocks());

const KEY = 'nexus-board-views';

describe('LocalStorageViews', () => {
  it('saves the views and reads them back', () => {
    const views = new LocalStorageViews();
    expect(views.save([{ name: 'Acme', query: 'client=acme' }])).toBe(true);
    expect(JSON.parse(window.localStorage.getItem(KEY) ?? '')).toEqual([{ name: 'Acme', query: 'client=acme' }]);
    expect(views.load()).toEqual([{ name: 'Acme', query: 'client=acme' }]);
  });

  it('reads no view from an empty storage, a text that is not JSON, or entries of another shape', () => {
    const views = new LocalStorageViews();
    expect(views.load()).toEqual([]);
    window.localStorage.setItem(KEY, '{not json');
    expect(views.load()).toEqual([]);
    window.localStorage.setItem(KEY, JSON.stringify([{ name: 'A', query: 'client=a' }, { name: 3 }, 'x']));
    expect(views.load()).toEqual([{ name: 'A', query: 'client=a' }]);
  });

  it('returns false on a blocked storage, and reads no view from it', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('blocked', 'SecurityError');
    });
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('blocked', 'SecurityError');
    });
    const views = new LocalStorageViews();
    expect(views.save([{ name: 'A', query: '' }])).toBe(false);
    expect(views.load()).toEqual([]);
  });

  it('lets an unexpected error through', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new RangeError('bug');
    });
    expect(() => new LocalStorageViews().load()).toThrow(RangeError);
  });
});
