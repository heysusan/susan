import { PosTabsElement } from './tabs';

/** Registers the pos- elements; two bundles call it, so an element already defined is left as is. */
export function definePositronic(): void {
  if (customElements.get('pos-tabs') === undefined) {
    customElements.define('pos-tabs', PosTabsElement);
  }
}
