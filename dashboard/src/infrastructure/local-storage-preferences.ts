/**
 * Display preferences in the browser localStorage, write only: `dashboard/prefs.js` reads them
 * before the first paint. Each function returns false when the storage is blocked (private
 * browsing, browser policy); the choice then holds for the current page only.
 */

function write(apply: (storage: Storage) => void): boolean {
  try {
    apply(window.localStorage);
    return true;
  } catch (error) {
    if (!(error instanceof DOMException)) {
      throw error;
    }
    return false; // blocked or full storage: the caller keeps the choice for this page only
  }
}

export function saveTheme(theme: 'light' | 'dark'): boolean {
  return write((storage) => storage.setItem('pos-theme', theme));
}

export function saveSidebar(sidebar: 'expanded' | 'rail'): boolean {
  return write((storage) =>
    sidebar === 'rail' ? storage.setItem('pos-sidebar', 'rail') : storage.removeItem('pos-sidebar'),
  );
}
