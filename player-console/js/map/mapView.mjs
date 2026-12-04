import { worldLabel } from '../../../map-renderer/story.mjs';
import { loadMapData } from '../../../map-renderer/loadData.mjs';
import { normalizeMapData } from '../../../map-renderer/data.mjs';
import { createMapRenderer } from '../../../map-renderer/renderer.mjs';
import { TOP_DOWN_PROJECTION } from '../../../map-renderer/projection.mjs';
import { createAuctionHighlight } from './auctionHighlight.mjs';
import { createSupplierMarkers } from './supplierMarkers.mjs';
import { createFinancialOverlay } from './financialOverlay.mjs';
import { paintConsoleScene, colorConsoleZones } from './paint.mjs';
import { DEFAULT_THEME, readCanvasTheme } from '../../../map-renderer/theme.mjs';

function themeForOutline(outline) {
  const name = typeof outline?.name === 'string' ? outline.name.trim().toLowerCase() : '';
  const identity = [name, outline?.description].filter(value => typeof value === 'string').join(' ').toLowerCase();
  if (/\b(desert-planet|spice basin)\b/.test(identity)) return 'desert-planet';
  if (/\bthe descent\b/.test(identity) || name === 'the eye') return 'descent';
  return 'city';
}

export async function createMap(canvas, opts = {}) {
  const outlinePath = opts.outline ?? 'assets/outline.json';
  const fetchImpl = opts.fetchImpl ?? globalThis.fetch;
  let storyTheme = opts.data ? themeForOutline(opts.data.outline) : 'city';
  const data = opts.data ? normalizeMapData(opts.data) : await loadMapData({
    outline: outlinePath,
    zones: opts.zones ?? 'assets/zones-geo.json',
    stores: opts.stores ?? 'assets/stores-geo.json',
  }, { fetchImpl: async path => {
    const response = await fetchImpl(path);
    if (path !== outlinePath || !response.ok) return response;
    // Retain story identity before shared normalization removes outline metadata.
    return { ok: response.ok, json: async () => {
      const outline = await response.json();
      storyTheme = themeForOutline(outline);
      return outline;
    } };
  } });
  data.zones = data.zones.map(zone => ({ ...zone, displayName: worldLabel(zone.name) }));
  const strategy = opts.projectionStrategy ?? TOP_DOWN_PROJECTION;
  let renderer, highlight, supplierMarkers, financialOverlay, liveState = {}, haloVisible = true;
  let initialFitPending = opts.fitStoresInitially === true;
  function fitInitialStores() {
    const width = canvas.clientWidth, height = canvas.clientHeight;
    if (!initialFitPending || width <= 0 || height <= 0) return;
    initialFitPending = false;
    if (!data.stores.length) return;
    const fitted = strategy.fit(data.outline.bbox, width, height, 36);
    const projection = strategy.create(data.outline.bbox, width, height, fitted);
    const points = data.stores.map(store => projection.project([store.lng, store.lat]));
    const minX = Math.min(...points.map(point => point.x)), maxX = Math.max(...points.map(point => point.x));
    const minY = Math.min(...points.map(point => point.y)), maxY = Math.max(...points.map(point => point.y));
    const padding = Math.min(36, width / 4, height / 4);
    // Add 20% on each side; keep tiny or single-store layouts within the normal zoom range.
    const scale = Math.max((maxX - minX) * 1.4 / (width - 2 * padding),
      (maxY - minY) * 1.4 / (height - 2 * padding), 1 / 16);
    renderer.setViewport({ center: projection.unproject((minX + maxX) / 2, (minY + maxY) / 2),
      metersPerCssPixel: fitted.metersPerCssPixel * scale });
  }
  renderer = createMapRenderer(canvas, { data, mode: 'live', painter: (ctx, data, state, projection, presentation) =>
    paintConsoleScene(ctx, data, state, projection, { ...presentation,
      theme: { ...presentation.theme, id: canvas.ownerDocument?.body?.dataset.theme === 'desert-planet'
        ? 'imperial-atlas' : canvas.ownerDocument?.body?.dataset.theme },
      furniture: { northAnchor: ['desert-planet', 'descent'].includes(canvas.ownerDocument?.body?.dataset.theme)
        ? null : { x: presentation.width - 44, y: presentation.height - 60 } },
      layers: { ...presentation.layers, halo: haloVisible }, revenueHalo: opts.revenueHalo }),
    projectionStrategy: { fit: (...args) => strategy.fit(...args), zoom: (...args) => strategy.zoom(...args), pan: (...args) => strategy.pan(...args), create(...args) {
      const projection = strategy.create(...args);
      highlight?.render(projection, liveState, renderer?.getLayers().stores ?? true);
      supplierMarkers?.render(projection, liveState, renderer?.getLayers().stores ?? true);
      financialOverlay?.render(projection, liveState, renderer?.getLayers().stores ?? true, renderer?.getInteraction());
      return projection;
    } }, onViewportChange: opts.onViewportChange });
  highlight = createAuctionHighlight(canvas, data.stores);
  supplierMarkers = createSupplierMarkers(canvas, data.stores, opts.onSupplierActivate);
  financialOverlay = createFinancialOverlay(canvas, data.stores, { ...opts,
    onTeamHoverChange: hover => renderer.setInteraction({ hover }),
    onTeamSelectionChange: selectedTeamName => renderer.setInteraction({ selectedTeamName, hover: null }) });
  fitInitialStores();
  return { ...renderer, storyTheme,
    setViewport(viewport, options) { initialFitPending = false; return renderer.setViewport(viewport, options); },
    fitToOutline(options) { initialFitPending = false; return renderer.fitToOutline(options); },
    getLayers: () => ({ ...renderer.getLayers(), halo: haloVisible }),
    setLayers(partial) {
      const { halo, ...shared } = partial;
      if (halo !== undefined) { if (typeof halo !== 'boolean') throw new TypeError('Invalid halo layer'); haloVisible = halo; }
      renderer.setLayers(shared); return { ...renderer.getLayers(), halo: haloVisible };
    },
    getData() { return colorConsoleZones(renderer.getData(), liveState, { ...DEFAULT_THEME, ...readCanvasTheme(canvas) }); },
    getFinancialOptions: () => financialOverlay.getOptions(),
    getFinancialControls: () => financialOverlay.getControls?.(),
    setFinancialOptions: options => financialOverlay.setOptions(options),
    setFinancialHoverSuspended: value => financialOverlay.setSuspended(value),
    render(state) { if (state !== undefined) liveState = structuredClone(state ?? {}); highlight.render(null, liveState, false); if (canvas.clientWidth <= 0 || canvas.clientHeight <= 0) { supplierMarkers.render(null, liveState); financialOverlay.render(null, liveState); } fitInitialStores(); renderer.render(state); },
    destroy() { financialOverlay.destroy(); supplierMarkers.destroy(); highlight.destroy(); renderer.destroy(); },
  };
}
