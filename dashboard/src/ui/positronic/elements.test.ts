// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

type Tab = { id: string; label: string; icon: string };
type PosTabs = HTMLElement & { tabs: readonly Tab[] };

const TABS: readonly Tab[] = [
  { id: 'flamegraph', label: 'Flamegraph', icon: '<svg data-icon="flamegraph"></svg>' },
  { id: 'sequence', label: 'Séquence', icon: '<svg data-icon="sequence"></svg>' },
  { id: 'journal', label: 'Journal', icon: '<svg data-icon="journal"></svg>' },
];

// The module is imported in each test, so that its absence fails the test, not the file.
async function definePositronic(): Promise<void> {
  const module = './define';
  const { definePositronic: define } = (await import(/* @vite-ignore */ module)) as { definePositronic: () => void };
  define();
}

// Builds <pos-tabs> with one panel per tab, then plugs it into the page.
async function tabsElement(selected?: string): Promise<PosTabs> {
  await definePositronic();
  const element = document.createElement('pos-tabs') as PosTabs;
  element.tabs = TABS;
  if (selected !== undefined) element.setAttribute('selected', selected);
  for (const tab of TABS) {
    const panel = document.createElement('section');
    panel.setAttribute('slot', tab.id);
    panel.textContent = tab.label;
    element.append(panel);
  }
  document.body.append(element);
  await Promise.resolve();
  return element;
}

function tabsOf(element: PosTabs): HTMLElement[] {
  return Array.from(element.shadowRoot?.querySelectorAll<HTMLElement>('[role="tab"]') ?? []);
}

function tabNamed(element: PosTabs, label: string): HTMLElement {
  const tab = tabsOf(element).find((candidate) => candidate.textContent?.trim() === label);
  if (tab === undefined) throw new MissingTab();
  return tab;
}

function selectedLabels(element: PosTabs): string[] {
  return tabsOf(element)
    .filter((tab) => tab.getAttribute('aria-selected') === 'true')
    .map((tab) => tab.textContent?.trim() ?? '');
}

// A panel is shown when it is assigned to a slot that no hidden ancestor of the shadow root hides.
function shownPanels(element: PosTabs): string[] {
  return Array.from(element.children)
    .filter((panel) => panel.assignedSlot !== null && panel.assignedSlot.closest('[hidden]') === null)
    .map((panel) => panel.getAttribute('slot') ?? '');
}

function press(target: HTMLElement, key: string): void {
  target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, composed: true }));
}

class MissingTab extends Error {
  constructor() {
    super('No tab carries this label.');
    this.name = 'MissingTab';
  }
}

beforeEach(() => {
  history.replaceState(null, '', '/runs/01JD8K2');
});

afterEach(() => {
  document.body.replaceChildren();
});

describe('the dashboard bundle', () => {
  // ponytail: importing the whole bundle takes over the default 5 s when every test file runs in parallel; a lighter
  // entry point if the bundle keeps growing.
  it('registers pos-tabs', async () => {
    await import('../index');
    expect(customElements.get('pos-tabs')).toBeDefined();
  }, 30_000);
});

describe('definePositronic', () => {
  it('can be called twice without error, because two bundles share it', async () => {
    await definePositronic();
    await expect(definePositronic()).resolves.toBeUndefined();
    expect(customElements.get('pos-tabs')).toBeDefined();
  });
});

describe('<pos-tabs>', () => {
  it('shows the icon of each tab, hidden from assistive technologies, before its label', async () => {
    const element = await tabsElement();
    tabsOf(element).forEach((tab, i) => {
      const [icon, label] = [...tab.children];
      expect(icon?.matches('.pos-btn-icon[aria-hidden="true"]')).toBe(true);
      expect(icon?.querySelector('svg')?.getAttribute('data-icon')).toBe(TABS[i]!.id);
      expect(label?.textContent).toBe(TABS[i]!.label);
      expect(tab.textContent).toBe(TABS[i]!.label);
    });
  });

  it('follows the ARIA tabs pattern: a tablist of tabs, the selected one marked by aria-selected', async () => {
    const element = await tabsElement('sequence');
    expect(element.shadowRoot?.querySelector('[role="tablist"]')).not.toBeNull();
    expect(tabsOf(element).map((tab) => tab.textContent?.trim())).toEqual(['Flamegraph', 'Séquence', 'Journal']);
    expect(selectedLabels(element)).toEqual(['Séquence']);
    expect(tabNamed(element, 'Flamegraph').getAttribute('aria-selected')).toBe('false');
    expect(shownPanels(element)).toEqual(['sequence']);
  });

  it('moves to the next tab with the right arrow and back with the left arrow', async () => {
    const element = await tabsElement('flamegraph');
    const first = tabNamed(element, 'Flamegraph');
    first.focus();

    press(first, 'ArrowRight');
    expect(selectedLabels(element)).toEqual(['Séquence']);
    expect(element.getAttribute('selected')).toBe('sequence');
    expect(element.shadowRoot?.activeElement).toBe(tabNamed(element, 'Séquence'));

    press(tabNamed(element, 'Séquence'), 'ArrowLeft');
    expect(selectedLabels(element)).toEqual(['Flamegraph']);
    expect(element.getAttribute('selected')).toBe('flamegraph');
    expect(element.shadowRoot?.activeElement).toBe(first);
  });

  it('emits tab-change with the id of the tab, and writes the anchor in the address', async () => {
    const element = await tabsElement('flamegraph');
    const events: CustomEvent<{ id: string }>[] = [];
    document.body.addEventListener('tab-change', (event) => events.push(event as CustomEvent<{ id: string }>));

    tabNamed(element, 'Journal').click();

    expect(events).toHaveLength(1);
    expect(events[0]?.detail).toEqual({ id: 'journal' });
    expect(events[0]?.bubbles).toBe(true);
    expect(events[0]?.composed).toBe(true);
    expect(location.hash).toBe('#journal');
    expect(location.pathname).toBe('/runs/01JD8K2');
    expect(shownPanels(element)).toEqual(['journal']);
  });

  it('opens the tab named by the anchor of the address when it is plugged in', async () => {
    history.replaceState(null, '', '/runs/01JD8K2#journal');
    const element = await tabsElement('flamegraph');
    expect(selectedLabels(element)).toEqual(['Journal']);
    expect(element.getAttribute('selected')).toBe('journal');
    expect(shownPanels(element)).toEqual(['journal']);
  });

  it('keeps the selected tab when the anchor of the address names no tab', async () => {
    history.replaceState(null, '', '/runs/01JD8K2#nowhere');
    const element = await tabsElement('sequence');
    expect(selectedLabels(element)).toEqual(['Séquence']);
  });
});
