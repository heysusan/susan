// @vitest-environment jsdom
import { saveSidebar, saveTheme } from './local-storage-preferences';

beforeEach(() => window.localStorage.clear());
afterEach(() => vi.restoreAllMocks());

function blockStorage(): void {
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
    throw new DOMException('blocked', 'SecurityError');
  });
  vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(() => {
    throw new DOMException('blocked', 'SecurityError');
  });
}

describe('saveTheme', () => {
  it('saves the dark theme under pos-theme', () => {
    expect(saveTheme('dark')).toBe(true);
    expect(window.localStorage.getItem('pos-theme')).toBe('dark');
  });

  it('saves the light theme under pos-theme', () => {
    window.localStorage.setItem('pos-theme', 'dark');
    expect(saveTheme('light')).toBe(true);
    expect(window.localStorage.getItem('pos-theme')).toBe('light');
  });

  it('returns false, and does not throw, when the storage is blocked', () => {
    blockStorage();
    expect(saveTheme('dark')).toBe(false);
  });

  it('lets an unexpected error through', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new RangeError('bug');
    });
    expect(() => saveTheme('dark')).toThrow(RangeError);
  });
});

describe('saveSidebar', () => {
  it('saves the rail under pos-sidebar', () => {
    expect(saveSidebar('rail')).toBe(true);
    expect(window.localStorage.getItem('pos-sidebar')).toBe('rail');
  });

  it('no longer keeps the rail once the sidebar is expanded', () => {
    window.localStorage.setItem('pos-sidebar', 'rail');
    expect(saveSidebar('expanded')).toBe(true);
    expect(window.localStorage.getItem('pos-sidebar')).not.toBe('rail');
  });

  it('returns false, and does not throw, when the storage is blocked', () => {
    blockStorage();
    expect(saveSidebar('rail')).toBe(false);
    expect(saveSidebar('expanded')).toBe(false);
  });

  it('lets an unexpected error through', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new RangeError('bug');
    });
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(() => {
      throw new RangeError('bug');
    });
    expect(() => saveSidebar('rail')).toThrow(RangeError);
  });
});
