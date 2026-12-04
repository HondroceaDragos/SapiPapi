// Show seeded keys when the player console is opened on a loopback host.
export const SHOW_LOCAL_KEYS = ['localhost', '127.0.0.1', '[::1]'].includes(globalThis.location?.hostname);

// Store sales over the server's most recent five completed ticks.
// Three distinct sales brackets select an outer radius relative to the store circle.
export const REVENUE_HALO = Object.freeze({
  opacity: 0.36,
  steps: Object.freeze([
    { revenue: 1, radiusMultiplier: 1.45 },
    { revenue: 500, radiusMultiplier: 1.8 },
    { revenue: 2000, radiusMultiplier: 2.2 },
  ].map(Object.freeze)),
});
