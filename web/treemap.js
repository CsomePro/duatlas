import { glyph } from './icons.js'

const palette = [
  [169, 65, 37],
  [215, 72, 54],
  [258, 62, 58],
  [34, 79, 48],
  [346, 66, 54],
  [192, 71, 44],
  [97, 41, 44],
  [233, 52, 59],
  [17, 74, 52],
  [299, 47, 51],
]
export function accent(rank) {
  if (rank < 0) return '#83909f'
  const [h, s, l] = palette[rank % palette.length]
  return 'hsl(' + h + ' ' + (s + 5) + '% ' + Math.max(61, l + 11) + '%)'
}

export function bytes(value, precision = 2) {
  const scale = Math.min(6, Math.max(0, Math.floor(Math.log2(value || 1) / 10)))
  const digits = scale ? precision : 0
  return (
    (value / 1024 ** scale).toFixed(digits).replace(/\.0+$|(?<=\.\d)0$/, '') +
    ' ' +
    ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB', 'EiB'][scale]
  )
}
export function label(n) {
  return n.kind === 'more' ? '其他 ' + n.count.toLocaleString() + ' 项' : n.name
}

// Grow strips along the short side while the worst aspect ratio improves.
// All positions are absolute, rounded only at shared edges when drawing.
export function layout(nodes, width, height, metric) {
  const total = nodes.reduce((sum, n) => sum + n[metric], 0)
  if (!total || width <= 0 || height <= 0) return []
  const unit = (width * height) / total
  const items = nodes.filter((n) => n[metric] > 0).map((n) => ({ n, area: n[metric] * unit }))
  items.sort((a, b) => b.area - a.area)
  let x = 0,
    y = 0,
    w = width,
    h = height
  for (let start = 0; start < items.length;) {
    const vertical = w >= h,
      side = vertical ? h : w
    let end = start,
      sum = 0,
      ratio = Infinity
    while (end < items.length) {
      const next = sum + items[end].area
      const strip = next / side
      const score = Math.max(items[start].area / (strip * strip), (strip * strip) / items[end].area)
      if (score > ratio && end > start) break
      sum = next
      ratio = score
      end++
    }
    const thickness = sum / side
    let pos = vertical ? y : x
    for (let k = start; k < end; k++) {
      const item = items[k]
      const span = item.area / thickness
      Object.assign(
        item,
        vertical ? { x, y: pos, w: thickness, h: span } : { x: pos, y, w: span, h: thickness },
      )
      pos += span
    }
    if (vertical) {
      x += thickness
      w -= thickness
    } else {
      y += thickness
      h -= thickness
    }
    start = end
  }
  return items
}

export function drawMap(container, nodes, metric, animate = false) {
  const previous = new Map()
  if (animate && !matchMedia('(prefers-reduced-motion: reduce)').matches) {
    for (const tile of container.querySelectorAll('.tile')) {
      const { left, top, width, height } = tile.style
      previous.set(tile.dataset.key, { left, top, width, height })
    }
  }
  const width = container.clientWidth,
    height = container.clientHeight
  const frag = document.createDocumentFragment()
  function draw(parent, items, w, h, level, offsetX, offsetY) {
    const gap = level === 0 ? 5 : level === 1 ? 3 : 2
    for (const [index, box] of layout(items, w + gap, h + gap, metric).entries()) {
      const { n, x, y } = box
      const a = Math.round(x),
        b = Math.round(y)
      const tw = Math.round(x + box.w) - a - gap,
        th = Math.round(y + box.h) - b - gap
      if (tw < 2 || th < 2) continue
      const tile = document.createElement('div')
      tile.className = 'tile depth' + level
      tile.dataset.key = n.key
      if (n.title) tile.title = n.title
      tile.dataset.branch = n.branch
      const [hue, sat, light] = palette[n.branch % palette.length] || [211, 12, 40]
      const pad = level === 0 ? 5 : 3
      const heading = level === 0 ? 36 : 28
      const nested = tw >= 106 && th >= heading + 38 && n.children?.some((c) => c[metric] > 0)
      const tone = nested
        ? light - 14 + level * 3
        : light + [0, -5, 4, -2, 6, -4, 2, -7][index % 8] + (level - 1) * 1.2
      const shift = level ? ((index * 7) % 15) - 7 : 0
      const color = (dl) =>
        'hsl(' + (hue + shift) + ' ' + (sat - (nested ? 9 : 0)) + '% ' + (tone + dl) + '%)'
      Object.assign(tile.style, {
        left: offsetX + a + 'px',
        top: offsetY + b + 'px',
        width: tw + 'px',
        height: th + 'px',
        borderRadius: Math.min(level === 0 ? 8 : 4, tw * 0.12, th * 0.12) + 'px',
        backgroundImage: 'linear-gradient(132deg,' + color(3) + ',' + color(-3) + ')',
      })
      const from = previous.get(n.key)
      if (from)
        tile.animate(
          [
            from,
            {
              left: tile.style.left,
              top: tile.style.top,
              width: tile.style.width,
              height: tile.style.height,
            },
          ],
          { duration: 115, easing: 'ease-out' },
        )
      if (n.kind === 'more') tile.classList.add('aggregate')
      const roomy = tw > 115 && th > 72
      if (tw >= 43 && th >= 18) {
        const line = document.createElement('div')
        line.className = nested ? 'tile-title' : 'tile-label'
        const name = document.createElement('span')
        name.className = 'tile-name'
        name.textContent = label(n)
        if ((nested || (roomy && n.kind === 'dir')) && tw > 78) line.innerHTML = glyph(n)
        line.append(name)
        if (nested ? tw > 171 : th >= 45 && tw >= 72) {
          const size = document.createElement('span')
          size.className = 'tile-size'
          size.textContent = bytes(n[metric], tw > 150 ? 2 : 1)
          line.append(size)
        }
        if (tw < 100 || th < 33) line.classList.add('mini')
        else if (!nested && tw > 195 && th > 120) line.classList.add('big')
        tile.append(line)
      }
      if (nested) {
        tile.classList.add('group')
        draw(tile, n.children, tw - 2 * pad, th - heading - pad, level + 1, pad, heading)
      }
      parent.append(tile)
    }
  }
  draw(frag, nodes, width, height, 0, 0, 0)
  container.replaceChildren(frag)
}
