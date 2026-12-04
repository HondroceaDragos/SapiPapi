import { worldLabel, productLabel } from '../../../map-renderer/story.mjs';
// Supplier links come from the team's contracts or the analytics endpoint when permitted.
import { getTeamColor } from '../../../map-renderer/theme.mjs';
import { normalizeTeamName } from '../../../map-renderer/data.mjs';
import { teamLabel } from '../ui/viewState.mjs';
import { dockCollapse, helpPin } from '../ui/dom.mjs';
import { isSpectator } from '../ui/sidePanel.mjs';

export function createSupplierMarkers(canvas, stores, onActivate = () => {}) {
  const parent = canvas.parentElement;
  if (!parent) return { render() {}, destroy() {} };
  const document = canvas.ownerDocument, namespace = 'http://www.w3.org/2000/svg';
  const layer = document.createElement('div'), dock = document.createElement('aside'), list = document.createElement('div');
  const connections = document.createElementNS(namespace, 'svg');
  layer.className = 'supplier-marker-layer'; layer.hidden = true;
  dock.className = 'supplier-dock'; dock.setAttribute('data-supplier-dock', ''); dock.setAttribute('aria-label', 'Drills');
  list.className = 'supplier-stack';
  connections.setAttribute('class', 'supplier-connections'); connections.setAttribute('aria-hidden', 'true');
  const header = document.createElement('div'), heading = document.createElement('h3');
  header.className = 'supplier-dock-heading';
  heading.textContent = 'Drills';
  header.append(heading, helpPin('Drill panel help', [
    ['Pins', 'Houses receiving active deliveries, when visible.'],
    ['Capacity bars', 'Free supply per tick relative to total capacity. Hover for exact amounts.'],
    ['Outpost links', 'Hover or focus a drill to show its connected outposts.'],
    ['Active contracts', 'Solid lines; deliver each tick.'],
    ['Queued contracts', 'Dashed lines; wait for capacity.'],
    ['Click', 'Open the drill’s details.'],
  ], { document, attribute: 'data-supplier-help', prefix: 'supplier-panel-help' }));
  dock.append(header, list); layer.append(connections, dock); parent.append(layer);
  const capacityTooltip = document.createElement('span');
  capacityTooltip.className = 'supplier-help-tooltip supplier-capacity-tooltip'; capacityTooltip.hidden = true;
  capacityTooltip.setAttribute('data-supplier-capacity-tooltip', ''); capacityTooltip.setAttribute('role', 'tooltip');
  parent.append(capacityTooltip);
  dockCollapse(dock, header, [list], { label: 'Drills', attribute: 'data-supplier-collapse', document });
  const markers = new Map(), views = new Map();
  let suppliers = [], state = {}, projection = null, storesVisible = true, hovered = null, focused = null, destroyed = false;

  function updateCapacityTooltip() {
    const marker = markers.get(hovered), view = views.get(hovered);
    capacityTooltip.hidden = destroyed || layer.hidden || dock.classList.contains('is-collapsed') || !marker || !view;
    if (capacityTooltip.hidden) return;
    const rect = canvas.getBoundingClientRect(), bounds = marker.getBoundingClientRect(), clip = list.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0 || bounds.width <= 0 || bounds.height <= 0
      || bounds.bottom <= rect.top || bounds.top >= rect.bottom
      || (clip.height > 0 && (bounds.bottom <= clip.top || bounds.top >= clip.bottom))) {
      capacityTooltip.hidden = true; return;
    }
    capacityTooltip.textContent = view.bar.getAttribute('aria-label');
    const width = Math.max(1, Math.min(230, canvas.clientWidth - 16));
    capacityTooltip.style.width = width + 'px';
    const height = capacityTooltip.getBoundingClientRect().height || 42, host = parent.getBoundingClientRect();
    const right = (bounds.right - rect.left) * canvas.clientWidth / rect.width;
    const bottom = (bounds.bottom - rect.top) * canvas.clientHeight / rect.height;
    const top = (bounds.top - rect.top) * canvas.clientHeight / rect.height;
    const y = bottom + 6 + height > canvas.clientHeight - 8 ? top - height - 6 : bottom + 6;
    capacityTooltip.style.left = rect.left - host.left - (parent.clientLeft ?? 0)
      + Math.max(8, Math.min(canvas.clientWidth - width - 8, right - width)) + 'px';
    capacityTooltip.style.top = rect.top - host.top - (parent.clientTop ?? 0)
      + Math.max(8, Math.min(canvas.clientHeight - height - 8, y)) + 'px';
  }

  function drawConnections() {
    if (destroyed) return;
    updateCapacityTooltip();
    connections.replaceChildren();
    const selected = hovered ?? focused;
    for (const [id, marker] of markers) marker.classList.toggle('is-highlighted', !layer.hidden && id === selected);
    const marker = markers.get(selected);
    if (layer.hidden || dock.classList.contains('is-collapsed') || !projection || !storesVisible || !marker) return;
    const rect = canvas.getBoundingClientRect(), source = marker.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0 || source.width <= 0 || source.height <= 0) return;
    const x = (source.left - rect.left) * canvas.clientWidth / rect.width;
    const y = ((source.top + source.bottom) / 2 - rect.top) * canvas.clientHeight / rect.height;
    if (y < 0 || y > canvas.clientHeight) return;
    const links = isSpectator(state) || state.supplierAssociationsVisible ? state.supplierLinks ?? [] : state.contracts ?? [];
    for (const contract of links) {
      if (contract.supplierId !== selected || !['ACTIVE', 'QUEUED'].includes(contract.status)) continue;
      const store = stores.find(st => (state.storesByName?.[st.name]?.id
        ?? state.myStores?.find(owned => owned.storeName === st.name)?.storeId) === contract.storeId);
      if (!store) continue;
      const point = projection.project([store.lng, store.lat]);
      const line = document.createElementNS(namespace, 'path');
      line.setAttribute('class', 'supplier-link'); line.setAttribute('data-supplier-link', contract.storeId);
      line.setAttribute('data-contract-status', contract.status);
      const bend = (point.x - x) * 0.45;
      line.setAttribute('d', 'M ' + x + ' ' + y + ' C ' + (x + bend) + ' ' + y
        + ', ' + (point.x - bend) + ' ' + point.y + ', ' + point.x + ' ' + point.y);
      connections.append(line);
    }
  }
  list.addEventListener('scroll', drawConnections);
  header.querySelector('[data-supplier-collapse]').addEventListener('click', drawConnections);
  return {
    render(nextProjection, nextState, visible = true) {
      if (destroyed) return;
      projection = nextProjection; state = nextState ?? {}; storesVisible = visible; suppliers = state.suppliers ?? [];
      const remaining = new Set(suppliers.map(su => su.id));
      for (const [id, marker] of markers) if (!remaining.has(id)) { marker.remove(); markers.delete(id); views.delete(id); }
      if (!remaining.has(hovered)) hovered = null; if (!remaining.has(focused)) focused = null;
      layer.hidden = !projection || state.phase !== 'PLAYING' || !suppliers.length || canvas.clientWidth <= 0 || canvas.clientHeight <= 0;
      if (layer.hidden) hovered = focused = null;
      if (!layer.hidden) {
        const rect = canvas.getBoundingClientRect(), host = parent.getBoundingClientRect();
        layer.style.left = rect.left - host.left - (parent.clientLeft ?? 0) + 'px';
        layer.style.top = rect.top - host.top - (parent.clientTop ?? 0) + 'px';
        layer.style.width = canvas.clientWidth + 'px'; layer.style.height = canvas.clientHeight + 'px';
        connections.setAttribute('viewBox', '0 0 ' + canvas.clientWidth + ' ' + canvas.clientHeight);
        const ordered = [...suppliers].sort((a, b) => String(a.id).localeCompare(String(b.id), undefined, { numeric: true }));
        ordered.forEach((su, index) => {
          let marker = markers.get(su.id);
          if (!marker) {
            marker = document.createElement('button'); marker.type = 'button'; marker.className = 'supplier-marker';
            marker.setAttribute('data-supplier-marker', su.id);
            const heading = document.createElement('span'), name = document.createElement('span'), pins = document.createElement('span');
            heading.className = 'supplier-marker-heading'; name.className = 'supplier-marker-name'; pins.className = 'supplier-team-pins';
            const icon = document.createElementNS(namespace, 'svg'), outline = document.createElementNS(namespace, 'path');
            icon.setAttribute('class', 'supplier-marker-icon'); icon.setAttribute('viewBox', '0 0 24 24');
            icon.setAttribute('aria-hidden', 'true'); icon.setAttribute('focusable', 'false');
            icon.setAttribute('fill', 'none'); icon.setAttribute('stroke', 'currentColor'); icon.setAttribute('stroke-width', '1.5');
            icon.setAttribute('stroke-linecap', 'round'); icon.setAttribute('stroke-linejoin', 'round');
            outline.setAttribute('d', 'M4 21h16 M8 21 11 3h2l3 18 M9 15h6 M10 9h4 M8 21l7-6 M9 15l5-6 M12 3V1'); icon.append(outline);
            const bar = document.createElement('span'), fill = document.createElement('span');
            bar.className = 'supplier-availability'; bar.setAttribute('data-supplier-availability', '');
            fill.className = 'supplier-availability-fill'; bar.append(fill);
            heading.append(icon, name); marker.append(heading, pins, bar);
            views.set(su.id, { name, pins, bar, fill, teamSignature: null });
            marker.addEventListener('click', () => {
              const latest = suppliers.find(supplier => supplier.id === su.id);
              if (!destroyed && !layer.hidden && latest) onActivate(latest);
            });
            marker.addEventListener('pointerenter', () => { hovered = su.id; drawConnections(); });
            marker.addEventListener('pointerleave', () => { if (hovered === su.id) hovered = null; drawConnections(); });
            marker.addEventListener('focus', () => { focused = su.id; drawConnections(); });
            marker.addEventListener('blur', () => { if (focused === su.id) focused = null; drawConnections(); });
            list.append(marker); markers.set(su.id, marker);
          }
          marker.style.order = String(index);
          const view = views.get(su.id), label = worldLabel(su.name);
          if (view.name.textContent !== label) view.name.textContent = label;
          const teams = [...new Set((Array.isArray(su.activeTeams) ? su.activeTeams : []).filter(team => typeof team === 'string' && team.trim()))].sort((a, b) => a.localeCompare(b));
          const teamSignature = JSON.stringify(teams.map(team => [team, teamLabel(state, team), getTeamColor(team, { state })]));
          if (view.teamSignature !== teamSignature) {
            view.pins.replaceChildren(...teams.map(team => {
              const pin = document.createElement('span'), label = teamLabel(state, team);
              pin.className = 'supplier-team-pin'; pin.setAttribute('data-supplier-team', team);
              pin.textContent = Array.from(normalizeTeamName(label))[0]?.toUpperCase() ?? '?';
              pin.style.backgroundColor = getTeamColor(team, { state });
              pin.title = 'Currently supplying ' + label; pin.setAttribute('role', 'img'); pin.setAttribute('aria-label', pin.title);
              return pin;
            }));
            view.teamSignature = teamSignature;
          }
          const knownCapacity = Number.isFinite(su.capacityPerTick) && su.capacityPerTick >= 0 && Number.isFinite(su.usedCapacity) && su.usedCapacity >= 0;
          const available = knownCapacity ? Math.max(0, su.capacityPerTick - su.usedCapacity) : null;
          const capacityLabel = available == null ? 'Available supply: Unavailable' : 'Available supply: ' + available + ' / ' + su.capacityPerTick + ' units per tick';
          view.bar.title = ''; view.bar.setAttribute('aria-label', capacityLabel);
          view.bar.setAttribute('role', knownCapacity ? 'meter' : 'img');
          view.bar.classList.toggle('is-unavailable', !knownCapacity); view.fill.hidden = !knownCapacity;
          view.fill.style.width = (knownCapacity && su.capacityPerTick > 0 ? available / su.capacityPerTick * 100 : 0) + '%';
          if (knownCapacity) {
            view.bar.setAttribute('aria-valuemin', '0'); view.bar.setAttribute('aria-valuemax', su.capacityPerTick); view.bar.setAttribute('aria-valuenow', available);
          } else for (const attribute of ['aria-valuemin', 'aria-valuemax', 'aria-valuenow']) view.bar.removeAttribute(attribute);
          const recipients = teams.length ? 'Currently supplying: ' + teams.map(team => teamLabel(state, team)).join(', ') : Array.isArray(su.activeTeams) ? 'No active deliveries' : 'Active delivery houses unavailable';
          const description = worldLabel(su.name) + ' · ' + (productLabel(su.productCategory) ?? '') + ' — Drill details. ' + recipients + '. ' + capacityLabel;
          marker.setAttribute('aria-label', description);
        });
      }
      drawConnections();
    },
    destroy() { destroyed = true; list.removeEventListener('scroll', drawConnections); layer.remove(); capacityTooltip.remove(); markers.clear(); views.clear(); },
  };
}
