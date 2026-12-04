// Console-only decoration: uses the map's actual projection and never changes picking or selection.
export function createAuctionHighlight(canvas, stores) {
  const parent = canvas.parentElement;
  if (!parent) return { render() {}, destroy() {} };
  const layer = canvas.ownerDocument.createElement('div'), halo = canvas.ownerDocument.createElement('div');
  layer.className = 'auction-highlight-layer'; layer.hidden = true; layer.setAttribute('aria-hidden', 'true');
  halo.className = 'auction-highlight'; halo.setAttribute('data-auction-highlight', '');
  layer.append(halo); parent.append(layer);
  const byName = new Map(stores.map(store => [store.name, store]));
  return {
    render(projection, state, storesVisible = true) {
      const store = state?.phase === 'AUCTION' && storesVisible ? byName.get(state.auction?.storeName) : null;
      layer.hidden = !store || canvas.clientWidth <= 0 || canvas.clientHeight <= 0;
      if (layer.hidden) return;
      const point = projection.project([store.lng, store.lat]), rect = canvas.getBoundingClientRect(), host = parent.getBoundingClientRect();
      layer.style.left = rect.left - host.left - (parent.clientLeft ?? 0) + 'px';
      layer.style.top = rect.top - host.top - (parent.clientTop ?? 0) + 'px';
      layer.style.width = canvas.clientWidth + 'px'; layer.style.height = canvas.clientHeight + 'px';
      halo.style.left = point.x + 'px'; halo.style.top = point.y + 'px';
      halo.setAttribute('data-auction-highlight', store.name);
    },
    destroy() { layer.remove(); },
  };
}
