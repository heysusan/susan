// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { keyed, statusBadge } from './dom';
import { runStatus } from './labels';
import type { Run } from '../domain/run';

interface Row {
  id: string;
  label: string;
}

let created: string[] = [];

/** Une ligne : un bouton focalisable qui porte le libellé. */
function create(row: Row): HTMLElement {
  created.push(row.id);
  const tr = document.createElement('div');
  tr.className = 'row';
  tr.append(document.createElement('button'));
  return tr;
}

function update(node: Element, row: Row): void {
  node.querySelector('button')!.textContent = row.label;
}

function render(parent: Element, rows: Row[]): void {
  keyed(parent, rows, (row) => row.id, create, update);
}

function rows(...ids: string[]): Row[] {
  return ids.map((id) => ({ id, label: `label ${id}` }));
}

/** Un parent dans une racine d'ombre, comme dans les composants du tableau de bord. */
function mountParent(): { shadow: ShadowRoot; parent: HTMLElement } {
  const host = document.createElement('div');
  document.body.append(host);
  const shadow = host.attachShadow({ mode: 'open' });
  const parent = document.createElement('div');
  shadow.append(parent);
  return { shadow, parent };
}

/** Les nœuds retirés du parent (un déplacement par insertBefore en retire un). */
function watchRemovals(parent: Element): () => Node[] {
  const observer = new MutationObserver(() => undefined);
  observer.observe(parent, { childList: true });
  return () => {
    const removed = observer.takeRecords().flatMap((record) => [...record.removedNodes]);
    observer.disconnect();
    return removed;
  };
}

function keysOf(parent: Element): (string | null)[] {
  return [...parent.children].map((child) => child.getAttribute('data-key'));
}

afterEach(() => {
  created = [];
  document.body.replaceChildren();
});

describe('keyed()', () => {
  it('creates one child per item, in order, tagged with its key and updated', () => {
    const { parent } = mountParent();

    render(parent, rows('a', 'b', 'c'));

    expect(keysOf(parent)).toEqual(['a', 'b', 'c']);
    expect([...parent.children].map((child) => child.textContent)).toEqual(['label a', 'label b', 'label c']);
  });

  it('keeps the node of an item that stays in the list and updates it in place', () => {
    const { parent } = mountParent();
    render(parent, rows('a', 'b', 'c'));
    const before = [...parent.children];
    created = [];

    render(parent, [
      { id: 'a', label: 'label a' },
      { id: 'b', label: 'label b' },
      { id: 'c', label: 'failed c' },
    ]);

    expect([...parent.children]).toEqual(before);
    expect(parent.children[2]!.textContent).toBe('failed c');
    expect(created).toEqual([]);
  });

  // Scenario: Ligne conservée
  it('keeps the rows and the focus when an item changes and a new one arrives at the head', () => {
    const { shadow, parent } = mountParent();
    render(parent, rows('a', 'b', 'c'));
    const [a, b, c] = [...parent.children];
    const focused = b!.querySelector('button')!;
    focused.focus();
    expect(shadow.activeElement).toBe(focused);
    created = [];
    const removals = watchRemovals(parent);

    render(parent, [
      { id: 'a', label: 'label a' },
      { id: 'b', label: 'label b' },
      { id: 'c', label: 'failed c' },
    ]);
    render(parent, rows('z', 'a', 'b', 'c'));

    expect(keysOf(parent)).toEqual(['z', 'a', 'b', 'c']);
    expect([...parent.children].slice(1)).toEqual([a, b, c]);
    expect(created).toEqual(['z']);
    expect(removals()).toEqual([]);
    expect(shadow.activeElement).toBe(focused);
  });

  it('removes the children whose key is no longer in the items, without moving the others', () => {
    const { parent } = mountParent();
    render(parent, rows('a', 'b', 'c'));
    const [a, b, c] = [...parent.children];
    const removals = watchRemovals(parent);

    render(parent, rows('a', 'c'));

    expect([...parent.children]).toEqual([a, c]);
    expect(b!.isConnected).toBe(false);
    expect(removals()).toEqual([b]);
  });

  // Scenario: Ligne déplacée
  it('places the focused row at the head, keeps its focus, and moves no other row', () => {
    const { shadow, parent } = mountParent();
    render(parent, rows('a', 'b', 'c'));
    const [a, b, c] = [...parent.children];
    const focused = c!.querySelector('button')!;
    focused.focus();
    expect(shadow.activeElement).toBe(focused);
    created = [];
    const removals = watchRemovals(parent);
    // jsdom keeps the focus of a node moved by insertBefore, a browser drops it: keyed() gives it back.
    const refocus = vi.spyOn(focused, 'focus');

    render(parent, rows('c', 'a', 'b'));

    expect([...parent.children]).toEqual([c, a, b]);
    expect(created).toEqual([]);
    expect(removals()).toEqual([c]);
    expect(refocus).toHaveBeenCalledTimes(1);
    expect(shadow.activeElement).toBe(focused);
  });

  it('ignores the data-key of a descendant of a child', () => {
    const { parent } = mountParent();
    render(parent, rows('a'));
    const a = parent.children[0]!;
    const field = document.createElement('input');
    field.setAttribute('data-key', 'name');
    a.append(field);
    created = [];

    render(parent, rows('a', 'name'));

    expect(keysOf(parent)).toEqual(['a', 'name']);
    expect(created).toEqual(['name']);
    expect(field.parentElement).toBe(a);

    render(parent, rows('a'));

    expect(keysOf(parent)).toEqual(['a']);
    expect(field.parentElement).toBe(a);
  });
});

// Requirement: Liste des runs, "statut (glyphe et texte)".
describe('statusBadge()', () => {
  it('renders a pos-status span with the css class of the view and the glyph, a space and the label', () => {
    const badge = statusBadge({ glyph: '✕', label: 'En échec', css: 'status-failed' });

    expect(badge.tagName).toBe('SPAN');
    expect([...badge.classList]).toEqual(['pos-status', 'status-failed']);
    expect(badge.textContent).toBe('✕ En échec');
  });

  it('renders the view that runStatus() gives for a run waiting for an answer', () => {
    const run = { id: 'r1', status: 'running', request: { id: 'q1', state: 'open' } } as unknown as Run;

    const badge = statusBadge(runStatus(run));

    expect(badge.className).toBe('pos-status status-waiting');
    expect(badge.textContent).toBe(`${runStatus(run).glyph} ${runStatus(run).label}`);
  });

  it('writes the label as text, never as markup', () => {
    const badge = statusBadge({ glyph: '?', label: '<b>Perdu</b>', css: 'status-lost' });

    expect(badge.children).toHaveLength(0);
    expect(badge.textContent).toBe('? <b>Perdu</b>');
  });
});
