// Applies the saved theme and sidebar state before the first paint. Any value outside the closed lists counts as absent.
(function () {
  var theme = null;
  var sidebar = null;
  try {
    theme = localStorage.getItem('pos-theme');
    sidebar = localStorage.getItem('pos-sidebar');
  } catch (blocked) {
    // Blocked storage: the system theme and the expanded sidebar apply.
    theme = null;
    sidebar = null;
  }
  var root = document.documentElement;
  if (theme === 'light' || theme === 'dark') {
    root.setAttribute('data-theme', theme);
  }
  if (sidebar === 'rail') {
    root.setAttribute('data-sidebar', 'rail');
  }
})();
