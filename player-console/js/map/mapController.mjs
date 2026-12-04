import { worldLabel } from '../../../map-renderer/story.mjs';
import { attachMapInteractions } from '../../../map-renderer/interactions.mjs';
import { fitViewport } from '../../../map-renderer/projection.mjs';
import { createMapControls } from '../../../map-renderer/controls.mjs';
import { helpPin } from '../ui/dom.mjs';

export function createPlayerMapController({ canvas, container, controlsContainer, renderer,
  storeDialog, dialogElement, supplierDialog, supplierDialogElement, obscuredElements = [] }) {
  let liveState = {};
  let destroyed = false, expanded = false, expansion = null, persistentSelection = false;
  const document = container.ownerDocument;
  const interactions = attachMapInteractions(canvas, renderer, {
    onStoreActivate(store) {
      if (supplierDialogElement?.open) supplierDialogElement.close();
      renderer.setFinancialHoverSuspended?.(true);
      persistentSelection = false; storeDialog.open(store);
    },
    onSelectionChange(selection) {
      persistentSelection = false;
      if (selection?.kind !== 'store' && dialogElement.open) dialogElement.close();
    },
    onHoverChange(hit) {
      canvas.style.cursor = hit?.kind === 'store' ? 'pointer' : 'grab';
      canvas.title = hit ? worldLabel(hit.name) + (hit.kind === 'store' ? ' — click for details' : '') : '';
    },
  });
  const syncExpansionControl = () => {
    const button = controlsContainer.querySelector('[data-map-action="expand"]');
    if (!button) return;
    button.setAttribute('aria-expanded', String(expanded)); button.setAttribute('aria-pressed', String(expanded));
    button.setAttribute('aria-label', expanded ? 'Restore map size' : 'Expand map'); button.textContent = expanded ? 'Restore' : 'Expand';
  };
  const restoreExpansion = () => {
    if (!expanded) return;
    expanded = false; container.classList.remove('map-expanded');
    for (const [element, inert] of expansion.inert) element.inert = inert;
    expansion.focus?.focus?.({ preventScroll: true });
    expansion = null; syncExpansionControl();
    renderer.render();
  };
  const controls = createMapControls(controlsContainer, renderer, {
    mode: 'live',
    layerLabels: { city: 'Terrain', roads: 'Routes', zones: 'Tribes', stores: 'Outposts' },
    onExpand() {
      if (expanded) restoreExpansion();
      else {
        expansion = { focus: document.activeElement, inert: obscuredElements.map(element => [element, element.inert]) };
        expanded = true; container.classList.add('map-expanded');
        for (const element of obscuredElements) element.inert = true;
        canvas.focus({ preventScroll: true }); renderer.render();
      }
      syncExpansionControl(); return expanded;
    },
  });
  syncExpansionControl();
  const toolbar = controlsContainer.querySelector('.retail-map-toolbar');
  const fitOwned = document.createElement('button');
  fitOwned.className = 'retail-map-button'; fitOwned.type = 'button'; fitOwned.textContent = 'Fit my outposts';
  fitOwned.setAttribute('data-map-action', 'fit-owned'); fitOwned.setAttribute('aria-label', 'Fit your owned outposts on the map');
  const rememberState = state => { liveState = state; fitOwned.disabled = !ownedStores().length; fitOwned.hidden = String(liveState.team).toLowerCase() === 'spectator'; fitOwned.title = ownedStores().length ? liveState.team + ' · Your outposts have a bright outline' : ''; prices.disabled = liveState.phase !== 'PLAYING'; };
  const ownedStores = () => renderer.getData().stores.filter(st => !!liveState.team && liveState.storesByName?.[st.name]?.owner === liveState.team);
  const fitOwnedClick = () => {
    const stores = ownedStores(); if (destroyed || !stores.length || canvas.clientWidth <= 0 || canvas.clientHeight <= 0) return;
    const minLng = Math.min(...stores.map(st => st.lng)), maxLng = Math.max(...stores.map(st => st.lng));
    const minLat = Math.min(...stores.map(st => st.lat)), maxLat = Math.max(...stores.map(st => st.lat));
    const centerLng = (minLng + maxLng) / 2, centerLat = (minLat + maxLat) / 2;
    const lngSpan = Math.max(.01, maxLng - minLng), latSpan = Math.max(.01, maxLat - minLat);
    renderer.setViewport(fitViewport({ minLng: centerLng - lngSpan / 2, maxLng: centerLng + lngSpan / 2,
      minLat: centerLat - latSpan / 2, maxLat: centerLat + latSpan / 2 }, canvas.clientWidth, canvas.clientHeight, 60), { notify: true });
  };
  fitOwned.addEventListener('click', fitOwnedClick); toolbar.append(fitOwned);
  const layers = controlsContainer.querySelector('.retail-map-layers');
  for (const button of layers.querySelectorAll('[data-map-layer]')) {
    if (!['zones', 'labels', 'ratings'].includes(button.getAttribute('data-map-layer'))) button.remove();
  }
  const halo = document.createElement('button'); halo.type = 'button'; halo.className = 'retail-map-button'; halo.textContent = 'Halo';
  halo.setAttribute('data-map-layer', 'halo'); halo.setAttribute('aria-label', 'Show recent sales halos');
  let haloVisible = renderer.getLayers().halo ?? true;
  const toggleHalo = () => { haloVisible = !haloVisible; if ('halo' in renderer.getLayers()) renderer.setLayers({ halo: haloVisible }); halo.setAttribute('aria-pressed', String(haloVisible)); };
  halo.setAttribute('aria-pressed', String(haloVisible));
  halo.addEventListener('click', toggleHalo); layers.append(halo);
  const financialControls = renderer.getFinancialControls?.();
  const prices = financialControls?.toggle ?? document.createElement('button');
  prices.type = 'button'; prices.className = 'retail-map-button'; prices.textContent = 'Prices'; prices.setAttribute('data-price-toggle', '');
  prices.setAttribute('aria-label', 'Show outpost prices'); prices.setAttribute('aria-pressed', String(renderer.getFinancialOptions?.().showPrices ?? false));
  const togglePrices = () => { const show = prices.getAttribute('aria-pressed') !== 'true'; renderer.setFinancialOptions?.({ showPrices: show }); prices.setAttribute('aria-pressed', String(show)); };
  if (!financialControls) prices.addEventListener('click', togglePrices);
  layers.append(prices);
  if (financialControls) { layers.append(financialControls.product); financialControls.container.remove(); }
  toolbar.replaceChildren(layers, ...toolbar.children);
  const indicatorsHelp = helpPin('Map indicators help', [
    ['Ratings', 'Gold bars, 0–5.'],
    ['Stock', 'Storage fill.'],
    ['Halo', 'Sales over five completed ticks — small $1–499, medium $500–1,999, large $2,000+.'],
    ['Prices', 'Price per unit for the selected product.'],
    ['Zone Colors', 'Show the tribal demand share of the leading team. The shade represent the brackets: gray ≤55%, light 55–65%, medium 65–<75%, dark 75%+. Gray also means no owned outposts or missing data.'],
  ], { document });
  controlsContainer.querySelector('.retail-map-legend').remove();
  const legend = document.createElement('div'); legend.className = 'map-indicator-legend'; legend.setAttribute('aria-label', 'Map indicators');
  for (const [key, label] of [['rating', 'Ratings'], ['stock', 'Stock'], ['halo', 'Sales · 5 ticks']]) {
    const item = document.createElement('span'), swatch = document.createElement('i');
    item.setAttribute('data-map-' + key, ''); swatch.className = 'indicator-swatch indicator-' + key; swatch.setAttribute('aria-hidden', 'true');
    item.append(swatch, document.createTextNode(label)); legend.append(item);
  }
  legend.append(indicatorsHelp); container.append(legend);
  const closeSelection = () => {
    renderer.setFinancialHoverSuspended?.(!!dialogElement.open || !!supplierDialogElement?.open);
    if (!persistentSelection && !dialogElement.open && renderer.getInteraction().selectedStoreName) {
      renderer.setInteraction({ selectedStoreName: null, hover: null });
    }
  };
  supplierDialogElement?.addEventListener('close', closeSelection);
  const escapeExpansion = event => {
    if (event.key !== 'Escape' || !expanded || dialogElement.open || supplierDialogElement?.open) return;
    event.preventDefault();
    controlsContainer.querySelector('[data-map-action="expand"]').click();
  };
  dialogElement.addEventListener('close', closeSelection);
  container.addEventListener('keydown', escapeExpansion);
  return {
    selectStore(name) { if (destroyed) return; restoreExpansion(); persistentSelection = true; renderer.setInteraction({ selectedStoreName: name, selectedZoneName: null, hover: null }); },
    render(liveState) {
      if (destroyed) return;
      // Keep last live ownership across standalone countdown/theme redraws.
      if (liveState) rememberState(liveState);
      renderer.setFinancialHoverSuspended?.(!!dialogElement.open || !!supplierDialogElement?.open);
      renderer.render(liveState); controls.refresh(liveState); storeDialog.render(); supplierDialog?.render();
      halo.setAttribute('aria-pressed', String(renderer.getLayers().halo ?? haloVisible));
    },
    destroy() {
      if (destroyed) return;
      destroyed = true;
      restoreExpansion();
      dialogElement.removeEventListener('close', closeSelection);
      supplierDialogElement?.removeEventListener('close', closeSelection);
      container.removeEventListener('keydown', escapeExpansion);
      fitOwned.removeEventListener('click', fitOwnedClick);
      halo.removeEventListener('click', toggleHalo);
      if (!financialControls) prices.removeEventListener('click', togglePrices);
      legend.remove();
      interactions.destroy(); controls.destroy(); renderer.destroy();
      canvas.style.cursor = ''; canvas.title = '';
    },
  };
}
