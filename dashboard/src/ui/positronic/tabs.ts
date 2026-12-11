import { h } from '../dom';
import { iconLabel } from './icons';
import { POSITRONIC_SHEET } from './sheet';

/** A tab: its id, the label that names it, and its icon (a constant SVG of icons.ts). */
export type Tab = { readonly id: string; readonly label: string; readonly icon: string };

const TABS_SHEET = new CSSStyleSheet();
TABS_SHEET.replaceSync(`
:host { display: block; }
[role="tablist"] { display: flex; gap: var(--pos-s2); border-bottom: 1px solid var(--pos-line-strong);
                   margin-bottom: var(--pos-s4); }
[role="tab"] { min-height: 36px; padding: 0 var(--pos-s4); border: 0; border-bottom: 2px solid transparent;
               background: none; color: var(--pos-muted); font: inherit; font-weight: 500; cursor: pointer; }
[role="tab"][aria-selected="true"] { color: var(--pos-accent-strong); border-bottom-color: var(--pos-accent); }
`);

/**
 * Tabs following the ARIA tabs pattern. The panels are the children of the element, placed by slot="<id>".
 * The selected tab is read from location.hash when plugged in, and written back on each change.
 */
export class PosTabsElement extends HTMLElement {
  static readonly observedAttributes = ['selected'];

  private readonly root: ShadowRoot = this.attachShadow({ mode: 'open' });
  private items: readonly Tab[] = [];
  private built: readonly Tab[] | null = null;

  constructor() {
    super();
    this.root.adoptedStyleSheets = [POSITRONIC_SHEET, TABS_SHEET];
    this.root.addEventListener('click', (event) => {
      const id = (event.target as Element).closest('[role="tab"]')?.getAttribute('data-id');
      if (id) this.choose(id);
    });
    this.root.addEventListener('keydown', (event) => this.onKey(event as KeyboardEvent));
  }

  get tabs(): readonly Tab[] {
    return this.items;
  }

  set tabs(tabs: readonly Tab[]) {
    this.items = tabs;
    this.render();
  }

  connectedCallback(): void {
    const anchor = decodeURIComponent(location.hash.slice(1));
    if (this.items.some((tab) => tab.id === anchor)) this.setAttribute('selected', anchor);
    this.render();
  }

  attributeChangedCallback(): void {
    this.render();
  }

  private onKey(event: KeyboardEvent): void {
    const step = event.key === 'ArrowRight' ? 1 : event.key === 'ArrowLeft' ? -1 : 0;
    if (step === 0 || this.items.length === 0) return;
    event.preventDefault();
    const current = this.items.findIndex((tab) => tab.id === this.getAttribute('selected'));
    const index = (current + step + this.items.length) % this.items.length;
    const next = this.items[index];
    if (next === undefined) return;
    this.choose(next.id);
    this.root.querySelectorAll<HTMLElement>('[role="tab"]')[index]?.focus();
  }

  private choose(id: string): void {
    if (id === this.getAttribute('selected')) return;
    this.setAttribute('selected', id);
    history.replaceState(history.state, '', `#${encodeURIComponent(id)}`);
    this.dispatchEvent(new CustomEvent('tab-change', { detail: { id }, bubbles: true, composed: true }));
  }

  /** Builds the tabs and panels when the list changes, then marks the selected one in place. */
  private render(): void {
    if (this.built !== this.items) {
      this.built = this.items;
      const tabs = this.items.map((tab) => h('button', { type: 'button', role: 'tab', 'data-id': tab.id }, ...iconLabel(tab.icon, tab.label)));
      const panels = this.items.map((tab) => h('div', { role: 'tabpanel' }, h('slot', { name: tab.id })));
      this.root.replaceChildren(h('div', { role: 'tablist' }, ...tabs), ...panels);
    }
    const selected = this.getAttribute('selected');
    for (const tab of this.root.querySelectorAll('[role="tab"]')) {
      const active = tab.getAttribute('data-id') === selected;
      tab.setAttribute('aria-selected', String(active));
      tab.setAttribute('tabindex', active ? '0' : '-1');
    }
    this.root.querySelectorAll<HTMLElement>('[role="tabpanel"]').forEach((panel, index) => {
      panel.hidden = this.items[index]?.id !== selected;
    });
  }
}
