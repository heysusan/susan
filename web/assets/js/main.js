// Motion of the site: hero appear on load, mobile menu, tagline reveal, sections revealed on scroll,
// the run life cycle story and the copy button. Without JS or with prefers-reduced-motion, every
// element shows its final state.
const root = document.documentElement;
const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;

requestAnimationFrame(() => requestAnimationFrame(() => root.classList.add('ready')));

// Mobile menu: full height panel, Escape closes it, focus goes back to the toggle.
const bar = document.querySelector('.bar');
const toggle = bar?.querySelector('.menu');
if (toggle) {
  const setOpen = (open) => {
    bar.classList.toggle('open', open);
    toggle.setAttribute('aria-expanded', String(open));
    root.classList.toggle('menu-open', open);
  };
  toggle.addEventListener('click', () => setOpen(!bar.classList.contains('open')));
  bar.querySelectorAll('nav a').forEach((a) => a.addEventListener('click', () => setOpen(false)));
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && bar.classList.contains('open')) { setOpen(false); toggle.focus(); }
  });
}

// Sections: reveal once at 20% visibility, then pause their loops whenever they leave the screen.
const sections = new IntersectionObserver((entries) => {
  for (const e of entries) {
    if (e.isIntersecting) e.target.classList.add('in');
    e.target.classList.toggle('paused', !e.isIntersecting);
  }
}, { threshold: 0.2 });
document.querySelectorAll('.reveal').forEach((s) => sections.observe(s));

// Tagline: each word turns on when it passes 65% of the viewport height, in reading order.
const words = [...document.querySelectorAll('.tagline .w')];
if (words.length && !reduce) {
  let pending = false;
  const update = () => {
    pending = false;
    const line = window.innerHeight * 0.65;
    const box = words[0].parentElement.getBoundingClientRect();
    const progress = Math.min(1, Math.max(0, (line - box.top) / Math.max(box.height, 1) / 1.2));
    const lit = Math.round(progress * words.length);
    words.forEach((w, i) => w.classList.toggle('on', i < lit));
  };
  const onScroll = () => { if (!pending) { pending = true; requestAnimationFrame(update); } };
  new IntersectionObserver(([e]) => {
    if (e.isIntersecting) window.addEventListener('scroll', onScroll, { passive: true });
    else window.removeEventListener('scroll', onScroll);
    update();
  }).observe(words[0].parentElement);
}

// Run life cycle: classes a0..a6 accumulate along a timeline, hold on the final design, fade out, repeat.
const viz = document.querySelector('.runviz');
if (viz && !reduce) {
  const TIMELINE = [[0, 0], [0.8, 1], [1.7, 2], [2.6, 3], [4.5, 4], [5.4, 5], [6.6, 6]]; // [seconds, step]
  const HOLD_END = 9.6, CYCLE = 10.0, START_AFTER = 1.6;
  let t = -START_AFTER, last = performance.now(), visible = true;

  const setStep = (n) => {
    for (let k = 0; k <= 6; k++) viz.classList.toggle('a' + k, k <= n);
  };
  const tick = (now) => {
    const dt = Math.min(0.1, (now - last) / 1000);
    last = now;
    if (visible) {
      t += dt;
      if (t >= CYCLE) t = 0;
      if (t >= 0 && t - dt < 0) {
        // Back to the empty state while the stage is faded out: no transition may play backwards.
        viz.classList.add('reset');
        setStep(0);
        void viz.offsetWidth;
        viz.classList.remove('reset');
      }
      if (t >= 0) {
        let step = 0;
        for (const [at, s] of TIMELINE) if (t >= at) step = s;
        setStep(step);
        viz.classList.toggle('press', t >= 4.2 && t < 4.4);
      }
      viz.classList.toggle('fading', t >= HOLD_END || (t < 0 && t > -0.4));
    }
    requestAnimationFrame(tick);
  };
  new IntersectionObserver(([e]) => { visible = e.isIntersecting; }).observe(viz);
  requestAnimationFrame(tick);
}

// Install variants: ARIA tabs. Arrow keys move between tabs, Home and End jump to the first and last one.
document.querySelectorAll('[role="tablist"]').forEach((list) => {
  const tabs = [...list.querySelectorAll('[role="tab"]')];
  const panelOf = (tab) => document.getElementById(tab.getAttribute('aria-controls'));
  const select = (tab, focus) => {
    for (const t of tabs) {
      const on = t === tab;
      t.setAttribute('aria-selected', String(on));
      t.tabIndex = on ? 0 : -1;
      panelOf(t).hidden = !on;
    }
    if (focus) tab.focus();
  };
  // Open on the tab of the visitor's system when there is one: macos, windows, else linux.
  const ua = navigator.userAgentData?.platform || navigator.userAgent;
  const os = /mac/i.test(ua) ? 'macos' : /win/i.test(ua) ? 'windows' : 'linux';
  select(tabs.find((t) => t.dataset.os === os) ?? tabs.find((t) => t.getAttribute('aria-selected') === 'true') ?? tabs[0], false);
  list.addEventListener('click', (e) => {
    const tab = e.target.closest('[role="tab"]');
    if (tab) select(tab, false);
  });
  list.addEventListener('keydown', (e) => {
    const i = tabs.indexOf(document.activeElement);
    if (i < 0) return;
    const next = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: tabs.length - 1 }[e.key];
    if (next === undefined) return;
    e.preventDefault();
    select(tabs[(next + tabs.length) % tabs.length], true);
  });
});

// Copy the commands of the terminal, without the prompt and the output.
document.querySelectorAll('.term .copy').forEach((button) => {
  const label = button.textContent;
  const pre = button.parentElement.querySelector('pre');
  button.addEventListener('click', async () => {
    const text = [...pre.querySelectorAll('.cmd')].map((l) => l.textContent).join('\n');
    try {
      await navigator.clipboard.writeText(text);
      button.textContent = button.dataset.done;
      setTimeout(() => { button.textContent = label; }, 1500);
    } catch {
      // Clipboard unavailable (insecure context, permission refused): select the commands so Ctrl+C copies them.
      const range = document.createRange();
      range.selectNodeContents(pre);
      const selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
    }
  });
});
