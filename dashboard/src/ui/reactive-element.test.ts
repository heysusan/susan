// @vitest-environment jsdom
import { Observable, of, Subject } from 'rxjs';
import { ReactiveElement } from './reactive-element';

const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));

const FIRST_SHEET = new CSSStyleSheet();
FIRST_SHEET.replaceSync(':host { display: block; }');
const SECOND_SHEET = new CSSStyleSheet();
SECOND_SHEET.replaceSync('p { margin: 0; }');

/** Journal des appels, partagé par les éléments de test. */
let calls: string[] = [];
let states: Subject<string>;

class StyledElement extends ReactiveElement<string> {
  static sheets = [FIRST_SHEET, SECOND_SHEET];

  get shadow(): ShadowRoot {
    return this.root;
  }

  protected override mount(): void {
    calls.push('mount');
    this.root.append(Object.assign(document.createElement('p'), { className: 'fixed' }));
  }

  protected state$(): Observable<string> {
    calls.push('state$');
    return states;
  }

  protected render(state: string): void {
    calls.push(`render:${state}`);
    const fixed = this.root.querySelector('p.fixed');
    if (fixed !== null) fixed.textContent = state;
  }

  again(): void {
    this.restart();
  }
}
customElements.define('test-styled-element', StyledElement);

/** Émet de façon synchrone à l'abonnement, comme un `of()`. */
class EagerElement extends ReactiveElement<string> {
  protected override mount(): void {
    calls.push('mount');
  }

  protected state$(): Observable<string> {
    calls.push('state$');
    return of('now');
  }

  protected render(state: string): void {
    calls.push(`render:${state}`);
  }
}
customElements.define('test-eager-element', EagerElement);

/** Élément non migré : ni `sheets` ni `mount()`, il rend tout à chaque état. */
class LegacyElement extends ReactiveElement<string> {
  get shadow(): ShadowRoot {
    return this.root;
  }

  protected state$(): Observable<string> {
    return states;
  }

  protected render(state: string): void {
    const style = document.createElement('style');
    style.textContent = 'p { color: red; }';
    this.root.replaceChildren(style, Object.assign(document.createElement('p'), { textContent: state }));
  }
}
customElements.define('test-legacy-element', LegacyElement);

beforeEach(() => {
  calls = [];
  states = new Subject<string>();
  document.body.replaceChildren();
});

describe('ReactiveElement', () => {
  it('adopts exactly the sheets of its module, by identity, in its shadow root', () => {
    const element = document.createElement('test-styled-element') as StyledElement;

    expect(element.shadow.adoptedStyleSheets).toHaveLength(2);
    expect(element.shadow.adoptedStyleSheets[0]).toBe(FIRST_SHEET);
    expect(element.shadow.adoptedStyleSheets[1]).toBe(SECOND_SHEET);
  });

  it('shares the same sheet instances between two elements of the module', () => {
    const first = document.createElement('test-styled-element') as StyledElement;
    const second = document.createElement('test-styled-element') as StyledElement;

    expect(second.shadow.adoptedStyleSheets).toHaveLength(2);
    second.shadow.adoptedStyleSheets.forEach((sheet, i) => expect(sheet).toBe(first.shadow.adoptedStyleSheets[i]));
  });

  it('renders an element without sheets nor mount() as before', async () => {
    const element = document.createElement('test-legacy-element') as LegacyElement;
    document.body.append(element);

    states.next('ready');
    await frame();

    expect(element.shadow.adoptedStyleSheets).toEqual([]);
    expect(element.shadow.querySelector('p')!.textContent).toBe('ready');
    expect(element.shadow.querySelectorAll('style')).toHaveLength(1);
  });

  it('creates no <style> element when it renders', async () => {
    const element = document.createElement('test-styled-element') as StyledElement;
    document.body.append(element);

    states.next('one');
    await frame();
    states.next('two');
    await frame();

    expect(element.shadow.querySelectorAll('style')).toHaveLength(0);
    expect(element.shadow.querySelector('p.fixed')?.textContent).toBe('two');
    expect(element.shadow.adoptedStyleSheets).toEqual([FIRST_SHEET, SECOND_SHEET]);
  });

  it('runs mount() before subscribing and before the first render, even when state$() emits synchronously', async () => {
    document.body.append(document.createElement('test-eager-element'));
    await frame();

    expect(calls).toEqual(['mount', 'state$', 'render:now']);
  });

  it('runs mount() only once after removal and reinsertion', async () => {
    const element = document.createElement('test-styled-element') as StyledElement;
    document.body.append(element);
    element.remove();
    document.body.append(element);

    states.next('back');
    await frame();

    expect(calls.filter((call) => call === 'mount')).toHaveLength(1);
    expect(calls.filter((call) => call === 'state$')).toHaveLength(2);
    expect(element.shadow.querySelectorAll('p.fixed')).toHaveLength(1);
    expect(element.shadow.querySelector('p.fixed')?.textContent).toBe('back');
  });

  it('never runs mount() again on restart()', async () => {
    const element = document.createElement('test-styled-element') as StyledElement;
    document.body.append(element);
    element.again();

    states.next('restarted');
    await frame();

    expect(calls.filter((call) => call === 'mount')).toHaveLength(1);
    expect(calls.filter((call) => call === 'state$')).toHaveLength(2);
    expect(element.shadow.querySelector('p.fixed')?.textContent).toBe('restarted');
  });
});
