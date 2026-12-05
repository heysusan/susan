import type { ViewStore } from '../application/kanban';
import type { SavedView } from '../domain/kanban';

const KEY = 'nexus-board-views';

const isView = (v: unknown): v is SavedView =>
  typeof v === 'object' && v !== null && typeof (v as SavedView).name === 'string' && typeof (v as SavedView).query === 'string';

/**
 * The saved views of the board page in the browser localStorage. A blocked storage (private browsing, browser policy)
 * reads as no view, and `save` returns false: the views then hold for the current page only.
 */
export class LocalStorageViews implements ViewStore {
  load(): readonly SavedView[] {
    let text: string | null;
    try {
      text = window.localStorage.getItem(KEY);
    } catch (error) {
      if (!(error instanceof DOMException)) {
        throw error;
      }
      return []; // blocked storage: no saved view
    }
    if (text === null) {
      return [];
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(text);
    } catch (error) {
      if (!(error instanceof SyntaxError)) {
        throw error;
      }
      return []; // a value written by something else: no saved view
    }
    return Array.isArray(parsed) ? parsed.filter(isView).map((v) => ({ name: v.name, query: v.query })) : [];
  }

  save(views: readonly SavedView[]): boolean {
    try {
      window.localStorage.setItem(KEY, JSON.stringify(views));
      return true;
    } catch (error) {
      if (!(error instanceof DOMException)) {
        throw error;
      }
      return false; // blocked or full storage: the caller keeps the views for this page only
    }
  }
}
