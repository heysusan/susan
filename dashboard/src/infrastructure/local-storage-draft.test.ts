// @vitest-environment jsdom
import { LocalStorageDraft } from './local-storage-draft';

beforeEach(() => window.localStorage.clear());
afterEach(() => vi.restoreAllMocks());

describe('LocalStorageDraft', () => {
  it('keeps the text from one instance to the next', () => {
    new LocalStorageDraft().save('name: demo');
    expect(new LocalStorageDraft().load()).toBe('name: demo');
  });

  it('has nothing to load at first', () => {
    expect(new LocalStorageDraft().load()).toBeNull();
  });

  it('loads nothing, and does not throw, when the storage is blocked', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('blocked', 'SecurityError');
    });
    expect(new LocalStorageDraft().load()).toBeNull();
  });

  it('keeps editing when the storage is full, and warns once with the cause', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('full', 'QuotaExceededError');
    });
    const draft = new LocalStorageDraft();
    draft.save('a');
    draft.save('b');
    expect(warn).toHaveBeenCalledTimes(1);
    expect(warn.mock.calls[0]?.[1]).toBeInstanceOf(DOMException);
  });

  it('lets an unexpected error through', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new RangeError('bug');
    });
    expect(() => new LocalStorageDraft().load()).toThrow(RangeError);
  });
});
