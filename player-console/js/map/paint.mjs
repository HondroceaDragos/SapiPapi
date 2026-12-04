import { paintScene } from '../../../map-renderer/paint.mjs';
import { DEFAULT_THEME, getMarkerStyle, getTeamColor } from '../../../map-renderer/theme.mjs';
import { getFocusSets } from '../../../map-renderer/data.mjs';
import { fitViewport } from '../../../map-renderer/projection.mjs';
import { REVENUE_HALO } from '../settings.mjs';

const NEUTRAL = '#8b929c';
const RATING = '#efcf89', EMPTY = '#3a4b59', STOCK = '#b6d8cb';
const SCENERY_STROKE_FIELDS = new Map([
  ['#ceb98c', 'sceneryPrimaryStroke'], ['#d2c8ab', 'scenerySecondaryStroke'],
  ['#9eaba1', 'sceneryAccentStroke'], ['#91b5bc', 'scenerySurveyStroke'],
]);
const finite = value => typeof value === 'number' && Number.isFinite(value);

function shade(color, amount) {
  const match = /^#([0-9a-f]{6})$/i.exec(color);
  if (!match) return color;
  const channels = [0, 2, 4].map(i => parseInt(match[1].slice(i, i + 2), 16));
  return '#' + channels.map(value => Math.round(amount < 0 ? value * (1 + amount)
    : value + (255 - value) * amount).toString(16).padStart(2, '0')).join('');
}

// Use the server's per-store customer allocation, then add it up by team within each zone.
export function colorConsoleZones(data, state, theme = DEFAULT_THEME) {
  const palette = theme.teamColors ?? DEFAULT_THEME.teamColors;
  return { ...data, zones: data.zones.map(zone => {
    const stores = data.stores.filter(store => store.zones.includes(zone.name))
      .map(store => state.storesByName?.[store.name]).filter(store => store?.owner);
    if (!stores.length || stores.some(store => !finite(store.rating))) return { ...zone, c: NEUTRAL };
    const totalRating = stores.reduce((sum, store) => sum + Math.max(0, store.rating), 0);
    const population = state.zonesByName?.[zone.name]?.population ?? zone.population;
    const shares = new Map();
    for (const store of stores) {
      const customers = totalRating > 0 ? Math.round(population * Math.max(0, store.rating) / totalRating)
        : Math.floor(population / stores.length);
      const team = store.owner;
      shares.set(team, (shares.get(team) ?? 0) + customers);
    }
    const leaders = [...shares].sort((a, b) => b[1] - a[1]);
    const total = leaders.reduce((sum, [, count]) => sum + count, 0);
    if (!total || leaders[0][1] === leaders[1]?.[1]) return { ...zone, c: NEUTRAL };
    const [leader, customers] = leaders[0], share = customers / total;
    if (share <= 0.55) return { ...zone, c: NEUTRAL };
    const color = getTeamColor(leader, { palette, state });
    // Light above 55%, medium from 65%, dark from 75%.
    const tint = share >= 0.75 ? -0.35 : share >= 0.65 ? 0.3 : 0.5;
    return { ...zone, c: shade(color, tint) };
  }) };
}

function stockFraction(marker, state) {
  const live = state.storesByName?.[marker.name] ?? {};
  const mine = !!state.team && live.owner === state.team;
  const market = mine ? state.myStores?.find(store => store.storeId === live.id) : null;
  const fetched = state.storeDetailsById?.[live.id];
  const snapshot = market ?? (fetched && fetched.owner === live.owner ? fetched : null);
  if (!snapshot) return null;
  const capacity = snapshot.shelfCapacity ?? marker.shelfCapacity;
  const used = finite(snapshot.usedShelfSpace) ? snapshot.usedShelfSpace
    : Array.isArray(snapshot.inventory) && snapshot.inventory.every(item => finite(item.quantity) && item.quantity >= 0)
      ? snapshot.inventory.reduce((sum, item) => sum + item.quantity, 0) : null;
  return finite(capacity) && capacity > 0 && finite(used) && used >= 0 ? Math.min(1, used / capacity) : null;
}

export function paintConsoleScene(ctx, data, state, projection, presentation) {
  const theme = { ...DEFAULT_THEME, ...presentation.theme };
  const baseRadius = 4.5; // Keep Orbital Tactical's store size across console themes.
  const zoom = finite(projection.metersPerCssPixel) && projection.metersPerCssPixel > 0
    ? fitViewport(data.outline.bbox, presentation.width, presentation.height).metersPerCssPixel
      / projection.metersPerCssPixel : 1;
  // Keep indicators readable when fitted; grow with zoom without overwhelming the map.
  theme.markerRadius = baseRadius * Math.min(2, Math.max(1, Math.sqrt(zoom)));
  let colored = colorConsoleZones(data, state, theme);
  const overrides = data.outline.sceneryThemeOverrides;
  const sceneryOverrides = overrides && Object.hasOwn(overrides, theme.id) ? overrides[theme.id] : undefined;
  if (data.outline.scenery && [...SCENERY_STROKE_FIELDS.values()].some(key => theme[key])) {
    colored = { ...colored, outline: { ...colored.outline, scenery: data.outline.scenery.map(item => {
      const key = SCENERY_STROKE_FIELDS.get(item.stroke), stroke = key && theme[key];
      return stroke && !(sceneryOverrides && Object.hasOwn(sceneryOverrides, item.stroke))
        ? { ...item, stroke } : item;
    }) } };
  }
  const index = paintScene(ctx, colored, state, projection, { ...presentation,
    layers: { ...presentation.layers, ratings: false },
    theme: { ...theme, labelBackground: 'transparent', zoneFill: undefined, zoneStroke: undefined,
      nameColor: theme.nameColor ?? theme.foreground, zoneFillOpacity: 0.22 } });
  const focus = getFocusSets(data, presentation.interaction, state);
  const halo = presentation.revenueHalo ?? REVENUE_HALO;
  const haloRadius = marker => {
    const live = state.storesByName?.[marker.name], fetched = state.storeDetailsById?.[live?.id];
    const financials = live && Object.hasOwn(live, 'financials') ? live.financials
      : fetched?.owner === live?.owner ? fetched?.financials : null;
    const revenue = financials?.recentRevenue;
    if (presentation.layers.halo === false || state.phase !== 'PLAYING' || !finite(revenue) || revenue <= 0) return marker.r;
    const step = [...halo.steps].filter(step => finite(step.revenue) && step.revenue >= 0
      && finite(step.radiusMultiplier) && step.radiusMultiplier > 1 && step.revenue <= revenue)
      .sort((a, b) => a.revenue - b.revenue).at(-1);
    return marker.r * (step?.radiusMultiplier ?? 1);
  };
  // Finish every halo before painting any stock or rating indicators.
  for (const pass of ['halo', 'indicators']) {
    for (const marker of index.markers) {
      const style = getMarkerStyle(marker, state, 'live', theme), r = style.radius;
      const outer = haloRadius(marker), bounds = Math.max(r * 2, outer);
      ctx.save();
      ctx.globalAlpha = !focus.active || focus.stores.has(marker.name) ? 1 : theme.dimOpacity;
      // Keep zone label text readable when indicators overlap it.
      for (const { rect } of index.labels) {
        if (rect.x > marker.x + bounds || rect.x + rect.width < marker.x - bounds
          || rect.y > marker.y + bounds || rect.y + rect.height < marker.y - bounds) continue;
        ctx.beginPath(); ctx.rect(0, 0, presentation.width, presentation.height);
        ctx.rect(rect.x, rect.y, rect.width, rect.height); ctx.clip('evenodd');
      }
      if (pass === 'halo') {
        if (outer > r) {
          ctx.globalAlpha *= finite(halo.opacity) ? Math.max(0, Math.min(1, halo.opacity)) : REVENUE_HALO.opacity;
          const gradient = ctx.createRadialGradient(marker.x, marker.y, r, marker.x, marker.y, outer);
          gradient.addColorStop(0, style.fill); gradient.addColorStop(0.8, style.fill);
          gradient.addColorStop(1, 'transparent');
          ctx.fillStyle = gradient; ctx.beginPath();
          ctx.arc(marker.x, marker.y, outer, 0, Math.PI * 2);
          ctx.arc(marker.x, marker.y, r, 0, Math.PI * 2, true);
          ctx.fill('evenodd');
          ctx.strokeStyle = style.fill; ctx.lineWidth = 1; ctx.beginPath();
          ctx.arc(marker.x, marker.y, outer * 0.92, 0, Math.PI * 2); ctx.stroke();
        }
        ctx.restore(); continue;
      }
      if (presentation.layers.ratings && style.rating !== null) {
        for (let i = 0; i < 5; i++) {
          const angle = (210 + i * 30) * Math.PI / 180, ring = r * 1.37;
          const width = r * 0.57, height = Math.max(3, r * 0.24);
          ctx.save(); ctx.translate(marker.x + Math.cos(angle) * ring, marker.y + Math.sin(angle) * ring);
          ctx.rotate(angle + Math.PI / 2); ctx.beginPath();
          ctx.roundRect(-width / 2, -height / 2, width, height, height / 3);
          ctx.fillStyle = theme.ratingEmpty ?? EMPTY; ctx.fill(); ctx.clip();
          const fraction = Math.max(0, Math.min(1, style.rating - i));
          if (fraction > 0) { ctx.fillStyle = theme.ratingFill ?? RATING; ctx.fillRect(-width / 2, -height / 2, width * fraction, height); }
          ctx.restore();
        }
      }
      const stock = stockFraction(marker, state);
      if (stock !== null) {
        const y = r + 2, height = Math.max(3, r * 0.24);
        ctx.translate(marker.x, marker.y); ctx.beginPath(); ctx.roundRect(-r, y, r * 2, height, height / 3);
        ctx.fillStyle = EMPTY; ctx.fill(); ctx.clip();
        if (stock > 0) { ctx.fillStyle = STOCK; ctx.fillRect(-r, y, r * 2 * stock, height); }
      }
      ctx.restore();
    }
  }
  return index;
}
