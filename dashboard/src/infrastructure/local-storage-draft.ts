import type { DraftStore } from '../application/workflow-ports';

/** Brouillon dans le localStorage du navigateur. Un stockage bloqué ou plein n'empêche pas l'édition : le brouillon n'est simplement pas gardé. */
export class LocalStorageDraft implements DraftStore {
  private warned = false;

  constructor(private readonly key = 'nexus-workflow-editor-draft') {}

  load(): string | null {
    try {
      return window.localStorage.getItem(this.key);
    } catch (error) {
      if (!(error instanceof DOMException)) {
        throw error;
      }
      return null; // stockage bloqué (navigation privée, politique du navigateur) : pas de brouillon
    }
  }

  save(yaml: string): void {
    try {
      window.localStorage.setItem(this.key, yaml);
    } catch (error) {
      if (!(error instanceof DOMException)) {
        throw error;
      }
      if (!this.warned) {
        this.warned = true; // une seule trace par session, pas une par modification
        console.warn('The workflow draft cannot be kept in this browser.', error);
      }
    }
  }
}
