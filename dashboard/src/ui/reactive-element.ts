import type { Observable, Subscription } from 'rxjs';

/**
 * Base des éléments : abonne le flux d'état tant que l'élément est dans le document,
 * regroupe les rendus par image et désabonne au retrait.
 */
export abstract class ReactiveElement<S> extends HTMLElement {
  /** Feuilles du module, construites une fois et adoptées par chaque instance. */
  static sheets: CSSStyleSheet[] = [];

  protected readonly root: ShadowRoot = this.attachShadow({ mode: 'open' });
  private mounted = false;
  private subscription: Subscription | null = null;
  private pending: { state: S } | null = null;
  private frame = 0;

  constructor() {
    super();
    this.root.adoptedStyleSheets = [...(this.constructor as typeof ReactiveElement).sheets];
  }

  /** Construit la structure fixe du shadow root, une seule fois, avant le premier abonnement. */
  protected mount(): void {}

  protected abstract state$(): Observable<S>;
  protected abstract render(state: S): void;

  connectedCallback(): void {
    this.start();
  }

  disconnectedCallback(): void {
    this.stop();
  }

  /** Relance le flux, par exemple après un changement d'attribut ou pour réessayer. */
  protected restart(): void {
    if (this.isConnected) {
      this.stop();
      this.start();
    }
  }

  protected emit<T>(name: string, detail: T): void {
    this.dispatchEvent(new CustomEvent(name, { detail, bubbles: true, composed: true }));
  }

  private start(): void {
    this.stop(); // le montage peut déclencher attributeChangedCallback puis connectedCallback
    if (!this.mounted) {
      this.mounted = true;
      this.mount();
    }
    this.subscription = this.state$().subscribe((state) => {
      this.pending = { state };
      if (this.frame === 0) {
        this.frame = requestAnimationFrame(() => {
          this.frame = 0;
          if (this.pending !== null) {
            const { state: latest } = this.pending;
            this.pending = null;
            this.render(latest);
          }
        });
      }
    });
  }

  private stop(): void {
    this.subscription?.unsubscribe();
    this.subscription = null;
    cancelAnimationFrame(this.frame);
    this.frame = 0;
    this.pending = null;
  }
}
