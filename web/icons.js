const shapes = {
  activity: '<path d="M2 12h4l3-8 5 16 3-8h5"/>',
  folder:
    '<path d="M3 7V5a1 1 0 0 1 1-1h5l2.3 2.4a2 2 0 0 0 1.4.6H20a1.5 1.5 0 0 1 1.5 1.5V18a2 2 0 0 1-2 2h-15a2 2 0 0 1-2-2V7z"/>',
  file: '<path d="M14 2.5H6a2 2 0 0 0-2 2v15a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8.5z"/><path d="M14 3v6h6"/>',
  link: '<path d="M10 13a4.7 4.7 0 0 0 7 .4l3-3a4.8 4.8 0 0 0-6.8-6.8l-1.7 1.7M14 11a4.7 4.7 0 0 0-7-.4l-3 3a4.8 4.8 0 0 0 6.8 6.8l1.7-1.7"/>',
  server:
    '<rect x="2.5" y="3" width="19" height="7" rx="2"/><rect x="2.5" y="14" width="19" height="7" rx="2"/><path d="M6.5 6.5h.1M6.5 17.5h.1"/>',
  disk: '<path d="m3 13 3-8h12l3 8"/><rect x="2" y="12" width="20" height="7.5" rx="2"/><path d="M6 16h.1M10 16h.1"/>',
  search: '<circle cx="10.8" cy="10.8" r="7.5"/><path d="m16.5 16.5 4.5 4.5"/>',
  help: '<circle cx="12" cy="12" r="9.5"/><path d="M9.4 9a2.7 2.7 0 1 1 4.2 2.2c-1.2.8-1.6 1-1.6 2.3m0 3.4h.01"/>',
  refresh: '<path d="M20 4v5h-5m-11 11v-5h5M4 9a8.5 8.5 0 0 1 14-3l2 3M4 15l2 3a8.5 8.5 0 0 0 14-3"/>',
  copy: '<rect x="8" y="8" width="12.5" height="13" rx="2"/><path d="M4.5 15H4a1.5 1.5 0 0 1-1.5-1.5v-9a2 2 0 0 1 2-2h9A1.5 1.5 0 0 1 15 4v.5"/>',
  left: '<path d="M20 12H4m7-7-7 7 7 7"/>',
  right: '<path d="M4 12h16m-7-7 7 7-7 7"/>',
  up: '<path d="M12 20V4m-7 7 7-7 7 7"/>',
  chevron: '<path d="m9 6 6 6-6 6"/>',
  down: '<path d="m6 9 6 6 6-6"/>',
  minus: '<path d="M5 12h14"/>',
  plus: '<path d="M5 12h14M12 5v14"/>',
  x: '<path d="m6 6 12 12M18 6 6 18"/>',
  map: '<rect x="3" y="3" width="18" height="18" rx="2"/><path d="M13 3v18m0-10h8"/>',
  list: '<path d="M8 5h13M8 12h13M8 19h13M3 5h.3M3 12h.3M3 19h.3"/>',
  expand: '<path d="M4 9V4h5m6 0h5v5m0 6v5h-5m-6 0H4v-5"/>',
  shrink: '<path d="M9 4v5H4m16 0h-5V4m0 16v-5h5M4 15h5v5"/>',
  check: '<circle cx="12" cy="12" r="9.5"/><path d="m8 12 2.8 2.8L16 9.5"/>',
  shield: '<path d="M12 2 3.8 5v6q0 7 8.2 11 8.2-4 8.2-11V5z"/><path d="m8.7 11.8 2.3 2.4 4.5-4.6"/>',
  warn: '<path d="m10.5 4-8 14A1.7 1.7 0 0 0 4 20.5h16a1.7 1.7 0 0 0 1.5-2.5l-8-14a1.7 1.7 0 0 0-3 0ZM12 9v4m0 3.5h.1"/>',
  mouse: '<rect x="5" y="2" width="14" height="20" rx="7"/><path d="M12 6v3"/>',
  more: '<path d="M5 12h.1M12 12h.1M19 12h.1" stroke-width="3.5"/>',
  enter: '<path d="M20 5v10H4m6-6-6 6 6 6"/>',
}
export function icon(name) {
  return (
    '<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' +
    shapes[name] +
    '</svg>'
  )
}
export function glyph(node) {
  return icon({ dir: 'folder', more: 'more', hardlink: 'link', link: 'link' }[node.kind] || 'file')
}
