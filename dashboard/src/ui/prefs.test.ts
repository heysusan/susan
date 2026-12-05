// @vitest-environment node
import { existsSync, readFileSync } from 'node:fs';
import { JSDOM } from 'jsdom';
import { describe, expect, it } from 'vitest';

// Runs dashboard/prefs.js on a fresh jsdom document, as a page loads it in its <head>.
const PREFS_URL = new URL('../../prefs.js', import.meta.url);

function prefsScript(): string {
  // ponytail: an absent file reads as empty, so each test fails on its assertion, not at load.
  return existsSync(PREFS_URL) ? readFileSync(PREFS_URL, 'utf8') : '';
}

function page(): JSDOM {
  return new JSDOM('<!doctype html><html><head></head></html>', {
    url: 'http://localhost/servers',
    runScripts: 'outside-only',
  });
}

function openWith(saved: Record<string, string>): HTMLElement {
  const dom = page();
  for (const [key, value] of Object.entries(saved)) dom.window.localStorage.setItem(key, value);
  dom.window.eval(prefsScript());
  return dom.window.document.documentElement;
}

describe('prefs.js', () => {
  it('sets data-theme="dark" on <html> when pos-theme=dark is saved (Thème retrouvé sur une autre page)', () => {
    const root = openWith({ 'pos-theme': 'dark' });

    expect(root.getAttribute('data-theme')).toBe('dark');
  });

  it('sets no data-theme when pos-theme holds a value outside the list (Valeur enregistrée hors liste)', () => {
    // The valid sidebar value shows that the script ran and dropped the theme value only.
    const root = openWith({ 'pos-theme': 'blue', 'pos-sidebar': 'rail' });

    expect(root.getAttribute('data-sidebar')).toBe('rail');
    expect(root.hasAttribute('data-theme')).toBe(false);
  });

  it('sets data-sidebar="rail" on <html> when pos-sidebar=rail is saved (Choix mémorisé)', () => {
    const root = openWith({ 'pos-sidebar': 'rail' });

    expect(root.getAttribute('data-sidebar')).toBe('rail');
  });

  it('sets no data-sidebar when pos-sidebar holds a value outside the list (Valeur de barre hors liste)', () => {
    // The valid theme value shows that the script ran and dropped the sidebar value only.
    const root = openWith({ 'pos-sidebar': 'narrow', 'pos-theme': 'dark' });

    expect(root.getAttribute('data-theme')).toBe('dark');
    expect(root.hasAttribute('data-sidebar')).toBe(false);
  });

  it('leaves <html> without attributes and runs to the end when the storage is blocked', () => {
    const dom = page();
    let reads = 0;
    Object.defineProperty(dom.window, 'localStorage', {
      configurable: true,
      get: () => ({
        getItem: () => {
          reads += 1;
          throw new dom.window.DOMException('The storage is blocked.', 'SecurityError');
        },
      }),
    });

    expect(() => dom.window.eval(prefsScript())).not.toThrow();
    expect(reads).toBeGreaterThan(0);
    expect(dom.window.document.documentElement.getAttributeNames()).toEqual([]);
  });
});
