const themes = ['auto', 'dark', 'city', 'descent', 'desert-planet'];
export function createThemeControl(select, map, body, redraw, storage) {
  let current = 'auto', storyTheme = 'desert-planet';
  try {
    storage ??= globalThis.window?.localStorage;
    const saved = storage?.getItem('retail-console-theme'); if (themes.includes(saved)) current = saved;
  } catch { storage = undefined; /* Visual preferences remain usable in memory. */ }
  function apply(value) {
    current = themes.includes(value) ? value : 'auto';
    const resolved = current === 'auto' ? storyTheme : current;
    select.value = current; body.dataset.theme = resolved;
    map.classList.remove('theme-city', 'theme-descent', 'theme-desert-planet');
    if (resolved !== 'dark') map.classList.add('theme-' + resolved);
    redraw();
  }
  const change = () => { apply(select.value); try { storage?.setItem('retail-console-theme', current); } catch {} };
  select.addEventListener('change', change); apply(current);
  return {
    setStoryTheme(theme) { storyTheme = ['city', 'descent', 'desert-planet'].includes(theme) ? theme : 'city'; if (current === 'auto') apply(current); },
    destroy() { select.removeEventListener('change', change); },
  };
}
