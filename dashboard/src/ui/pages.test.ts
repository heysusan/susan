// @vitest-environment node
import { existsSync, readFileSync } from 'node:fs';
import { JSDOM } from 'jsdom';
import { describe, expect, it } from 'vitest';

// Reads the HTML pages of the dashboard and positronic.css as files, without a browser.
const PAGES = {
  'index.html': new URL('../../index.html', import.meta.url),
  'run.html': new URL('../../run.html', import.meta.url),
  'requests.html': new URL('../../requests.html', import.meta.url),
  'servers.html': new URL('../../servers.html', import.meta.url),
  'editor.html': new URL('../../editor.html', import.meta.url),
  'backlog.html': new URL('../../backlog.html', import.meta.url),
  'costs.html': new URL('../../costs.html', import.meta.url),
  'board.html': new URL('../../board.html', import.meta.url),
  'clients.html': new URL('../../clients.html', import.meta.url),
  'client.html': new URL('../../client.html', import.meta.url),
  'budget.html': new URL('../../budget.html', import.meta.url),
  'change.html': new URL('../../change.html', import.meta.url),
} as const;

const SHEET_URL = new URL('../../positronic.css', import.meta.url);
// Read as text: the module builds a CSSStyleSheet, which the node environment of this file lacks.
const BACKLOG_STYLE_URL = new URL('./backlog-page-style.ts', import.meta.url);
const COSTS_STYLE_URL = new URL('./costs-page-style.ts', import.meta.url);
const BOARD_STYLE_URL = new URL('./board-page-style.ts', import.meta.url);
const CLIENTS_STYLE_URL = new URL('./clients-page-style.ts', import.meta.url);
const BUDGET_STYLE_URL = new URL('./budget-page-style.ts', import.meta.url);

function documentOf(page: keyof typeof PAGES): Document {
  // ponytail: an absent page reads as empty, so each test fails on its assertion, not on ENOENT.
  return new JSDOM(existsSync(PAGES[page]) ? readFileSync(PAGES[page], 'utf8') : '').window.document;
}

function sheet(): string {
  // ponytail: an absent file reads as empty, so each test fails on its assertion, not at load.
  return existsSync(SHEET_URL) ? readFileSync(SHEET_URL, 'utf8') : '';
}

// Body of the first rule whose selector list is exactly `selector`, comments removed.
function ruleBody(selector: string): string {
  const css = sheet().replace(/\/\*[\s\S]*?\*\//g, '');
  for (const [, selectors = '', body = ''] of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    if (selectors.trim() === selector) return body;
  }
  return '';
}

// Bodies of every `@media (max-width: <width>px)` block of `css`, joined; one level of nested rules.
function mediaBody(css: string, width: number): string {
  const blocks = css.matchAll(new RegExp(`@media\\s*\\(max-width:\\s*${width}px\\)\\s*\\{((?:[^{}]*\\{[^{}]*\\})*[^{}]*)\\}`, 'g'));
  return [...blocks].map(([, body = '']) => body).join('\n');
}

const COLOR_IN_STYLE = /#[0-9a-f]{3,8}\b|\b(rgba?|hsla?|hwb|lab|lch|oklab|oklch|color|light-dark)\(|\b(color|background|fill|stroke|border)[a-z-]*\s*:/i;

describe('HTML pages of the dashboard (Une seule source de jetons)', () => {
  for (const page of Object.keys(PAGES) as (keyof typeof PAGES)[]) {
    it(`${page} loads prefs.js then positronic.css in its <head>, after its <base>`, () => {
      const head = [...documentOf(page).head.children];
      const base = head.findIndex((el) => el.tagName === 'BASE');
      const prefs = head.findIndex((el) => el.tagName === 'SCRIPT' && el.getAttribute('src') === 'prefs.js');
      const css = head.findIndex(
        (el) => el.tagName === 'LINK' && el.getAttribute('rel') === 'stylesheet' && el.getAttribute('href') === 'positronic.css',
      );

      expect(prefs).toBeGreaterThan(-1);
      expect(css).toBeGreaterThan(prefs);
      if (page === 'run.html') {
        expect(base).toBeGreaterThan(-1);
        expect(prefs).toBeGreaterThan(base);
      }
    });

    it(`${page} holds no <style> element`, () => {
      expect(documentOf(page).querySelectorAll('style')).toHaveLength(0);
    });

    it(`${page} declares no color in a style attribute`, () => {
      const styles = [...documentOf(page).querySelectorAll('[style]')].map((el) => el.getAttribute('style') ?? '');
      expect(styles.filter((style) => COLOR_IN_STYLE.test(style))).toEqual([]);
    });
  }

  it('puts class="pos-home" on the <main> of index.html, and not on the <main> of run.html', () => {
    expect(documentOf('index.html').querySelector('main')?.classList.contains('pos-home')).toBe(true);
    expect(documentOf('run.html').querySelector('main')?.classList.contains('pos-home')).toBe(false);
  });
});

describe('HTML pages of the dashboard (Shell monté une fois)', () => {
  for (const page of Object.keys(PAGES) as (keyof typeof PAGES)[]) {
    it(`${page} holds exactly one <nexus-shell>`, () => {
      expect(documentOf(page).querySelectorAll('nexus-shell')).toHaveLength(1);
    });

    it(`${page} passes no control to the shell through slot="actions"`, () => {
      expect(documentOf(page).querySelectorAll('[slot="actions"]')).toHaveLength(0);
    });
  }

  const SHELLED_PAGES = [
    { page: 'requests.html', current: 'requests', element: 'nexus-requests-page', fill: false },
    { page: 'servers.html', current: 'servers', element: 'nexus-servers-page', fill: false },
    { page: 'editor.html', current: 'editor', element: 'nexus-workflow-editor', fill: true },
    { page: 'backlog.html', current: 'backlog', element: 'nexus-backlog-page', fill: false },
    { page: 'costs.html', current: 'costs', element: 'nexus-costs-page', fill: false },
    { page: 'board.html', current: 'board', element: 'nexus-board-page', fill: false },
    { page: 'clients.html', current: 'clients', element: 'nexus-clients-page', fill: false },
    { page: 'client.html', current: 'clients', element: 'nexus-client-page', fill: false },
    { page: 'budget.html', current: 'backlog', element: 'nexus-budget-page', fill: false },
    { page: 'change.html', current: 'board', element: 'nexus-change-page', fill: false },
  ] as const;

  for (const { page, current, element, fill } of SHELLED_PAGES) {
    it(`${page} places <${element}> in the <main id="contenu" tabindex="-1"> of <nexus-shell current="${current}">`, () => {
      const shell = documentOf(page).querySelector('nexus-shell');
      expect(shell?.getAttribute('current')).toBe(current);
      expect(shell?.hasAttribute('fill')).toBe(fill);

      const main = shell?.querySelector(':scope > main');
      expect(main?.id).toBe('contenu');
      expect(main?.getAttribute('tabindex')).toBe('-1');
      expect(main?.querySelector(`:scope > ${element}`)).not.toBeNull();
    });
  }

  it('budget.html gives crumb="Budget" to its <nexus-shell>, for the trail « Susan / Backlog / Budget » (Budget page)', () => {
    expect(documentOf('budget.html').querySelector('nexus-shell')?.getAttribute('crumb')).toBe('Budget');
  });
});

describe('HTML pages of the dashboard (Adresse du hub par défaut)', () => {
  for (const page of Object.keys(PAGES) as (keyof typeof PAGES)[]) {
    it(`${page} carries data-mercure-hub="/.well-known/mercure" next to data-edition="solo" on <html>`, () => {
      const root = documentOf(page).documentElement;
      expect(root.getAttribute('data-mercure-hub')).toBe('/.well-known/mercure');
      expect(root.getAttribute('data-edition')).toBe('solo');
    });
  }
});

describe('HTML pages of the dashboard (Drafting run on a loopback host only)', () => {
  for (const page of Object.keys(PAGES) as (keyof typeof PAGES)[]) {
    it(`${page} carries data-local-writes="false" and no data-repo-project on <html>, for the server to replace`, () => {
      const root = documentOf(page).documentElement;
      expect(root.hasAttribute('data-repo-project')).toBe(false);
      expect(root.getAttribute('data-local-writes')).toBe('false');
    });
  }
});

describe('style of the Backlog page (Targets)', () => {
  it('declares no min-height below 36 px', () => {
    const heights = [...readFileSync(BACKLOG_STYLE_URL, 'utf8').matchAll(/min-height:\s*(\d+)px/g)].map(([, px = '0']) => Number(px));
    expect(heights.length).toBeGreaterThan(0);
    expect(heights.filter((px) => px < 36)).toEqual([]);
  });
});

describe('style of the Costs page (Targets)', () => {
  // ponytail: an absent file reads as empty, so each test fails on its assertion, not on ENOENT.
  const costsStyle = (): string => (existsSync(COSTS_STYLE_URL) ? readFileSync(COSTS_STYLE_URL, 'utf8') : '');

  it('declares no min-height below 36 px', () => {
    const heights = [...costsStyle().matchAll(/min-height:\s*(\d+)px/g)].map(([, px = '0']) => Number(px));
    expect(heights.length).toBeGreaterThan(0);
    expect(heights.filter((px) => px < 36)).toEqual([]);
  });

  it('holds no hexadecimal colour, no colour function and no custom property other than --pos-*', () => {
    const css = costsStyle();
    expect(css).not.toBe('');
    expect(css).not.toMatch(/#[0-9a-f]{3,8}\b/i);
    expect(css).not.toMatch(/\b(rgba?|hsla?|hwb|lab|lch|oklab|oklch)\(/i);
    expect(css).not.toMatch(/var\(--(?!pos-)/);
  });
});

describe('style of the Clients page (Targets)', () => {
  // ponytail: an absent file reads as empty, so each test fails on its assertion, not on ENOENT.
  const clientsStyle = (): string => (existsSync(CLIENTS_STYLE_URL) ? readFileSync(CLIENTS_STYLE_URL, 'utf8') : '');

  it('declares no min-height below 36 px', () => {
    const heights = [...clientsStyle().matchAll(/min-height:\s*(\d+)px/g)].map(([, px = '0']) => Number(px));
    expect(heights.length).toBeGreaterThan(0);
    expect(heights.filter((px) => px < 36)).toEqual([]);
  });

  it('holds no hexadecimal colour, no colour function and no custom property other than --pos-*', () => {
    const css = clientsStyle();
    expect(css).not.toBe('');
    expect(css).not.toMatch(/#[0-9a-f]{3,8}\b/i);
    expect(css).not.toMatch(/\b(rgba?|hsla?|hwb|lab|lch|oklab|oklch)\(/i);
    expect(css).not.toMatch(/var\(--(?!pos-)/);
  });
});

describe('style of the Budget page (Budget pages layout and accessibility)', () => {
  // ponytail: an absent file reads as empty, so each test fails on its assertion, not on ENOENT.
  const budgetStyle = (): string => (existsSync(BUDGET_STYLE_URL) ? readFileSync(BUDGET_STYLE_URL, 'utf8') : '');

  it('declares no min-height below 36 px (36 px targets)', () => {
    const heights = [...budgetStyle().matchAll(/min-height:\s*(\d+)px/g)].map(([, px = '0']) => Number(px));
    expect(heights.length).toBeGreaterThan(0);
    expect(heights.filter((px) => px < 36)).toEqual([]);
  });
});

describe('style of the board page (Board layout and accessibility)', () => {
  // ponytail: an absent file reads as empty, so each test fails on its assertion, not on ENOENT.
  const boardStyle = (): string => (existsSync(BOARD_STYLE_URL) ? readFileSync(BOARD_STYLE_URL, 'utf8') : '');

  it('declares no min-height below 36 px (Targets)', () => {
    const heights = [...boardStyle().matchAll(/min-height:\s*(\d+)px/g)].map(([, px = '0']) => Number(px));
    expect(heights.length).toBeGreaterThan(0);
    expect(heights.filter((px) => px < 36)).toEqual([]);
  });

  it('names opacity only in each transition and animation under prefers-reduced-motion: reduce (Reduced motion)', () => {
    const css = boardStyle().replace(/\/\*[\s\S]*?\*\//g, '');
    const blocks = [...css.matchAll(/@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{((?:[^{}]*\{[^{}]*\})*[^{}]*)\}/g)].map(([, body = '']) => body);
    const declarations = blocks
      .flatMap((body) => [...body.matchAll(/\b((?:transition|animation)(?:-[a-z-]+)?)\s*:\s*([^;}]+)/g)])
      .map(([, property = '', value = '']) => ({ property, value: value.replace(/!important/, '').trim() }));
    expect(declarations.length).toBeGreaterThan(0);
    // A transition names opacity as its property; an animation, which names keyframes, is switched off.
    const offending = declarations.filter(({ property, value }) =>
      property.startsWith('transition')
        ? !/^(transition|transition-property)$/.test(property) || value.split(',').some((part) => part.trim().split(/\s+/)[0] !== 'opacity')
        : !/^(animation|animation-name)$/.test(property) || value !== 'none',
    );
    expect(offending).toEqual([]);
  });
});

describe('HTML pages of the dashboard (Fil d\'Ariane d\'un run)', () => {
  it('the inline script of run.html sets crumb to the short id of the run on <nexus-shell>', () => {
    const html = readFileSync(PAGES['run.html'], 'utf8');
    const dom = new JSDOM(html, { url: 'http://localhost/runs/01JD8K2ABCDEF', runScripts: 'outside-only' });
    const inline = [...dom.window.document.querySelectorAll('script[type="module"]:not([src])')];
    expect(inline).toHaveLength(1);

    dom.window.eval(inline[0]?.textContent ?? '');

    expect(dom.window.document.querySelector('nexus-shell')?.getAttribute('crumb')).toBe('01JD8K2');
  });
});

describe('HTML pages of the dashboard (Titre de l\'onglet)', () => {
  const TITLES = {
    'index.html': 'Tableau de bord · Hey Susan',
    'requests.html': 'À traiter par vous · Hey Susan',
    'servers.html': 'Serveurs AWF · Hey Susan',
    'editor.html': 'Éditeur de workflow AWF · Hey Susan',
    'run.html': 'Run · Hey Susan',
    'clients.html': 'Clients · Hey Susan',
    'change.html': 'Change · Hey Susan',
  } as const;

  for (const page of Object.keys(TITLES) as (keyof typeof TITLES)[]) {
    it(`${page} names its tab « ${TITLES[page]} »${page === 'index.html' ? ' (Titre de l\'accueil)' : ''}`, () => {
      expect(documentOf(page).title).toBe(TITLES[page]);
    });
  }

  it('the inline script of run.html names the tab « Run 01JD8K2 · Hey Susan » at /runs/01JD8K2 (Titre de la page d\'un run)', () => {
    const html = readFileSync(PAGES['run.html'], 'utf8');
    const dom = new JSDOM(html, { url: 'http://localhost/runs/01JD8K2', runScripts: 'outside-only' });
    const inline = [...dom.window.document.querySelectorAll('script[type="module"]:not([src])')];
    expect(inline).toHaveLength(1);

    dom.window.eval(inline[0]?.textContent ?? '');

    expect(dom.window.document.title).toBe('Run 01JD8K2 · Hey Susan');
  });
});

describe('HTML pages of the dashboard (Résumé du run choisi)', () => {
  it('index.html holds <nexus-run-summary> next to the run list in its <main>, and no <nexus-run-timeline>', () => {
    const main = documentOf('index.html').querySelector('main');
    expect(main?.querySelector(':scope > nexus-run-list + nexus-run-summary')).not.toBeNull();
    expect(documentOf('index.html').querySelectorAll('nexus-run-timeline')).toHaveLength(0);
  });

  it('the inline script of index.html sets run-id on <nexus-run-summary> when run-selected bubbles up to <main> (Run choisi)', () => {
    const html = readFileSync(PAGES['index.html'], 'utf8');
    const dom = new JSDOM(html, { url: 'http://localhost/', runScripts: 'outside-only' });
    const document = dom.window.document;
    const inline = [...document.querySelectorAll('script[type="module"]:not([src])')];
    expect(inline).toHaveLength(1);

    dom.window.eval(inline[0]?.textContent ?? '');
    document.querySelector('main > nexus-run-list')?.dispatchEvent(
      new dom.window.CustomEvent('run-selected', { bubbles: true, detail: { runId: 'r7' } }),
    );

    expect(document.querySelector('nexus-run-summary')?.getAttribute('run-id')).toBe('r7');
  });
});

describe('HTML pages of the dashboard (Carte des sources)', () => {
  it('index.html shows the sources card only in the shell sidebar: its <main> holds no <nexus-source-status>', () => {
    expect(documentOf('index.html').querySelectorAll('nexus-source-status')).toHaveLength(0);
  });

  it('positronic.css no longer cites .pos-home > nexus-source-status, and keeps nexus-overview on a full row', () => {
    const css = sheet().replace(/\/\*[\s\S]*?\*\//g, '');
    expect(css).not.toMatch(/\.pos-home\s*>\s*nexus-source-status/);
    expect(ruleBody('.pos-home > nexus-overview')).toMatch(/grid-column:\s*1\s*\/\s*-1/);
  });
});

describe('layout section of positronic.css', () => {
  it('draws the skip link on --pos-paper, in --pos-ink, with a --pos-line-strong border', () => {
    const body = ruleBody('.skip-link');
    expect(body).toContain('var(--pos-paper)');
    expect(body).toContain('var(--pos-ink)');
    expect(body).toContain('var(--pos-line-strong)');
    expect(body).toContain('var(--pos-radius-control)');
  });

  it('outlines the focused skip link in --pos-accent', () => {
    expect(ruleBody('.skip-link:focus-visible')).toContain('var(--pos-accent)');
  });

  it('puts the table and the summary side by side above 1 200 px (Grand écran)', () => {
    expect(ruleBody('main.pos-home')).toMatch(/grid-template-columns:\s*minmax\(0,\s*1\.3fr\)\s+minmax\(0,\s*1fr\)/);
  });

  it('stacks the summary under the table at 1 200 px and narrower, and keeps narrower margins at 480 px (Téléphone)', () => {
    const css = sheet().replace(/\/\*[\s\S]*?\*\//g, '');
    expect(css).toMatch(/@media\s*\(max-width:\s*480px\)/);
    expect(mediaBody(css, 1200)).toMatch(/main\.pos-home\s*\{[^}]*grid-template-columns:\s*minmax\(0,\s*1fr\)\s*;/);
    expect(mediaBody(css, 900)).not.toMatch(/main\.pos-home\s*\{/);
  });

  it('removes the skip link transition when the reader asks for reduced motion', () => {
    expect(sheet()).toMatch(/@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{[^@]*\.skip-link\s*\{[^}]*transition:\s*none/);
  });
});
