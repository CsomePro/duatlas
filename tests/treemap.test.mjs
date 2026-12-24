import { test } from 'node:test'
import assert from 'node:assert/strict'
import { layout, bytes } from '../web/treemap.js'

test('treemap stays inside the viewport, preserves area and never overlaps', () => {
  for (const [width, height] of [
    [340, 625],
    [1200, 675],
    [85, 36],
  ]) {
    const nodes = Array.from({ length: 100 }, (_, i) => ({ disk: (i + 1) ** 3, apparent: i }))
    for (const metric of ['disk', 'apparent']) {
      const sum = nodes.reduce((s, n) => s + n[metric], 0)
      const boxes = layout(nodes, width, height, metric)
      assert.equal(boxes.length, metric === 'disk' ? 100 : 99)
      for (const [idx, box] of boxes.entries()) {
        const { x, y, w, h, n } = box
        assert.ok(x >= 0 && y >= 0 && w > 0 && h > 0 && x + w <= width + 1e-7 && y + h <= height + 1e-7)
        assert.ok(Math.abs((w * h) / (width * height) - n[metric] / sum) < 1e-8)
        for (const b of boxes.slice(idx + 1)) {
          assert.ok(
            x + w <= b.x + 1e-7 || b.x + b.w <= x + 1e-7 || y + h <= b.y + 1e-7 || b.y + b.h <= y + 1e-7,
          )
        }
      }
    }
  }
})

test('empty results, tiny views and bytes', () => {
  assert.deepEqual(layout([{ disk: 0 }], 10, 12, 'disk'), [])
  assert.deepEqual(layout([{ disk: 2 }], 0, 12, 'disk'), [])
  assert.equal(bytes(0), '0 B')
  assert.equal(bytes(100), '100 B')
  assert.equal(bytes(1536), '1.5 KiB')
  assert.equal(bytes(2 ** 40), '1 TiB')
})
