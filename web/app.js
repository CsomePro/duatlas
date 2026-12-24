import { icon, glyph } from './icons.js'
import { bytes, drawMap, label, accent } from './treemap.js'

const $ = (id) => document.getElementById(id)
const esc = (text) =>
  String(text)
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
const count = (num) => num.toLocaleString('zh-CN')
const time = (unix) => new Date(unix * 1000).toLocaleString('zh-CN', { hour12: false })
const elapsed = (ms) => (ms < 1000 ? ms + ' ms' : (ms / 1000).toFixed(2) + ' s')
const pct = (a, b) => (!b || !a ? '0%' : a / b < 0.001 ? '<0.1%' : ((100 * a) / b).toFixed(1) + '%')
const join = (base, name) => base.replace(/\/$/, '') + '/' + name
const size = (n) => n[metric]
const current = () => data.crumbs.at(-1)
const locationPath = () => data.crumbs.reduce((s, n) => (s ? join(s, n.name) : n.name), '')
const kinds = {
  file: '文件',
  dir: '目录',
  link: '符号链接',
  hardlink: '硬链接（已计入其他路径）',
  special: '特殊文件',
}

let key = location.hash.slice(1) || sessionStorage.getItem('key') || ''
if (location.hash) {
  history.replaceState(null, '', location.pathname)
}
// Pasting a launch link into an already open tab changes only the fragment.
window.addEventListener('hashchange', () => {
  if (location.hash) location.reload()
})
let status,
  data,
  version = 0,
  revision = 0,
  selected = null,
  historyIDs = [],
  cursor = -1
let metric = 'disk',
  depth = 3,
  mode = 'map',
  tab = 'parts',
  sort = 'size',
  reverse = false,
  page = 0
let pendingStatus,
  pendingView,
  pollTimer,
  tooltipTimer,
  toastTimer,
  pendingSearch,
  pendingLargest,
  searchTimer
let results = [],
  activeResult = 0,
  byKey = new Map(),
  largeFiles = null
let lastHover = null
let expiryTimer,
  localDeadline = Infinity,
  expired = false

// The server supplies the remaining lifetime, so a clock offset between the
// browser and the server does not leave the last snapshot visible after exit.
function checkDeadline() {
  clearTimeout(expiryTimer)
  if (expired || !Number.isFinite(localDeadline)) return
  const left = localDeadline - Date.now()
  if (left <= 0) return locked(410)
  expiryTimer = setTimeout(checkDeadline, Math.min(left, 2147483647))
}
document.addEventListener('visibilitychange', checkDeadline)
window.addEventListener('pageshow', checkDeadline)

document.querySelectorAll('[data-icon]').forEach((e) => (e.outerHTML = icon(e.dataset.icon)))
document.querySelectorAll('button[title]').forEach((e) => e.setAttribute('aria-label', e.title))

function toast(text) {
  $('toast').textContent = text
  $('toast').hidden = false
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => ($('toast').hidden = true), 2200)
}

function modal(title, html) {
  $('modal').querySelector('h2').textContent = title
  $('content').innerHTML = html
  if (!$('modal').open) $('modal').showModal()
}
$('close').onclick = () => $('modal').close()
$('modal').onclick = (e) => {
  if (e.target === $('modal')) $('modal').close()
}
$('help').onclick = () =>
  modal(
    '操作与快捷键',
    '<div class="keys">' +
      [
        ['选中并查看详情', '单击'],
        ['进入目录', '双击', 'Enter'],
        ['返回上级', '右键', 'Backspace'],
        ['后退 / 前进', 'Alt', '← / →'],
        ['搜索全部文件和目录', '/'],
        ['树图 / 列表', 'M', 'L'],
        ['减少 / 增加层级', '−', '+'],
        ['专注模式', 'F'],
        ['重新扫描', 'R'],
        ['取消选择', 'Esc'],
      ]
        .map(
          ([name, ...keys]) =>
            '<div><span>' + name + '</span>' + keys.map((k) => '<kbd>' + k + '</kbd>').join('') + '</div>',
        )
        .join('') +
      '</div><p>矩形面积表示所选的大小，同一颜色代表同一分支。小项目可能折叠或省略，列表中可查看全部条目。</p><p>磁盘占用按已分配的块统计，包含目录自身的占用。文件大小只统计普通文件和符号链接的逻辑长度。硬链接仅计入首次遇到的路径，符号链接只统计链接本身。</p>',
  )
$('status').onclick = () => {
  if (!status) return
  const s = status
  modal(
    '扫描详情',
    '<div class="info">' +
      [
        ['扫描根目录', s.root],
        ['自动退出', new Date(s.expiresAt).toLocaleString('zh-CN', { hour12: false })],
        ...(s.cidr ? [['允许访问的网段', s.cidr]] : []),
        ['扫描范围', s.cross ? '跨文件系统' : '同一文件系统'],
        ['扫描并发上限', s.workers + ' 路'],
        ...(s.watch
          ? [
              ['实时监听', s.watchWarning ? '已降级' : count(s.watchedDirs || 0) + ' 个目录'],
              ['最近更新', s.updated ? time(s.updated / 1000) : '尚无变化'],
            ]
          : []),
        ['已扫描', count(s.count || 0) + ' 项'],
        ['耗时', elapsed(s.elapsed || 0)],
        [
          '状态',
          s.scanning
            ? s.live?.indexing
              ? '正在整理索引'
              : '正在扫描'
            : s.error
              ? '扫描失败'
              : time(s.finished),
        ],
        ...(s.scanning
          ? []
          : [
              ['跨设备或重复目录', count(s.skipped || 0) + ' 项'],
              ['读取错误', count(s.errors || 0) + ' 项'],
            ]),
      ]
        .map(([k, v]) => '<div><span>' + k + '</span><b>' + esc(v) + '</b></div>')
        .join('') +
      '</div>' +
      (s.watchWarning ? '<p class="warning">' + esc(s.watchWarning) + '</p>' : '') +
      (s.error ? '<p>' + esc(s.error) + '</p>' : '') +
      (s.errors
        ? '<p>部分目录无法完整读取，统计结果可能偏小。下方最多显示 20 条记录。</p><pre>' +
          esc(s.issues.join('\n')) +
          '</pre>'
        : ''),
  )
}

function locked(code) {
  if (expired) return
  expired = code === 410
  clearTimeout(expiryTimer)
  localDeadline = Infinity
  const denied = code === 403
  const invalid = !!key && !denied && !expired
  key = ''
  sessionStorage.removeItem('key')
  version = revision = 0
  pendingStatus?.abort()
  pendingView?.abort()
  pendingLargest?.abort()
  $('lock').hidden = true
  $('items').textContent = ''
  $('empty').hidden = true
  $('results').replaceChildren()
  $('content').replaceChildren()
  $('tip').replaceChildren()
  clearTimeout(pollTimer)
  $('loading').hidden = false
  clearLive()
  status = null
  data = null
  selected = null
  largeFiles = null
  byKey.clear()
  historyIDs = []
  $('modal').close()
  closeSearch()
  clearHover()
  for (const id of ['summary', 'rank', 'crumbs', 'map', 'listing', 'status']) $(id).replaceChildren()
  $('hostname').textContent = 'Linux'
  $('loading').innerHTML = '<div class="spinner"></div><strong>正在连接</strong>'
  $('accessTitle').textContent = denied ? '无法验证访问权限' : '输入访问密钥'
  $('accessHint').textContent = denied
    ? '请确认当前设备的来源地址或 Tailscale 账号符合服务器的访问规则。'
    : '输入服务器密钥，或打开终端显示的完整链接。'
  if (expired) {
    $('accessTitle').textContent = '本次服务已到期'
    $('accessHint').textContent = '已达到运行时限，扫描结果已清除。请在服务器上重新启动 DuAtlas。'
  }
  $('signin').hidden = denied || expired
  $('retry').hidden = !denied
  $('accessError').hidden = !invalid
  $('accessError').textContent = invalid ? '密钥无效或已过期，请重新输入。' : ''
  $('token').value = ''
  if (!$('access').open) $('access').showModal()
  if (!denied && !expired) $('token').focus()
}
$('access').oncancel = (e) => e.preventDefault()
$('signin').onsubmit = async (e) => {
  e.preventDefault()
  const value = $('token').value.trim()
  if (!/^[!-~]{1,1024}$/.test(value)) {
    $('accessError').textContent = '请检查访问密钥的格式。'
    $('accessError').hidden = false
    return
  }
  key = value
  $('unlock').disabled = true
  try {
    await poll()
  } finally {
    $('unlock').disabled = false
  }
}
$('retry').onclick = poll
$('lock').onclick = () => {
  sessionStorage.removeItem('key')
  location.reload()
}

async function api(resource, params = {}, options = {}) {
  const response = await fetch('/api/' + resource + '?' + new URLSearchParams(params), {
    ...options,
    headers: { 'X-DuAtlas': '1', ...(key ? { Authorization: 'Bearer ' + key } : {}) },
  })
  if ([401, 403, 410].includes(response.status)) {
    locked(response.status)
    throw new Error('访问未通过验证', { cause: response.status })
  }
  if (response.status === 409) {
    setTimeout(poll, 30)
    throw new Error('正在更新扫描结果')
  }
  if (!response.ok) throw new Error('请求失败 (' + response.status + ')')
  const result = response.status === 202 ? undefined : await response.json()
  if (expired) throw new DOMException('Session expired', 'AbortError')
  return result
}
function failure(e) {
  if (e.name !== 'AbortError') toast(e.message)
}

// Live tiles never share IDs with the searchable, completed snapshot.
let showPrevious = false
let liveColors = new Map()
const isLive = () => document.body.classList.contains('live')

function clearLive() {
  document.body.classList.remove('live')
  for (const id of ['liveMap', 'liveSummary', 'liveRank', 'recentDir', 'pace']) $(id).replaceChildren()
  if (data) $('loading').hidden = true
  liveColors.clear()
  $('switchView').hidden = true
  showPrevious = false
}

function updateLive(s) {
  $('switchView').hidden = !data
  $('switchView').textContent = showPrevious ? '查看扫描进度' : '查看上次结果'
  if (showPrevious) {
    document.body.classList.remove('live')
    $('loading').hidden = true
    return
  }
  if (!isLive()) {
    closeSearch()
    clearHover()
    document.body.classList.add('live')
  }
  const f = s.live
  const nodes = f.nodes || []
  const rate = Math.round((s.count * 1000) / Math.max(1, s.elapsed))
  $('pace').textContent = count(rate) + ' 项/秒'
  $('recentDir').textContent = f.indexing ? '正在整理索引' : f.path || s.root
  const [value, unit] = bytes(f.disk).split(' ')
  // Keep each visible branch's color and animation key as sizes change.
  const used = new Set(nodes.map((n) => liveColors.get(n.name)))
  const nextColors = new Map()
  let next = 0
  function prepare(n, path, branch) {
    n.branch = branch
    n.path = n.kind === 'more' ? path : join(path, n.name)
    n.key = 'live/' + encodeURIComponent(n.path) + (n.kind === 'more' ? '/' : '')
    n.title = n.path + ' · ' + bytes(n.disk)
    n.children?.forEach((c) => prepare(c, n.path, branch))
  }
  for (const n of nodes) {
    while (used.has(next)) next++
    const branch = n.kind === 'more' ? -1 : (liveColors.get(n.name) ?? next++)
    nextColors.set(n.name, branch)
    prepare(n, s.root, branch)
  }
  liveColors = nextColors
  const ranked = [...nodes].sort((a, b) => b.disk - a.disk)
  $('liveSummary').innerHTML =
    '<div class="summary-title">' +
    icon('folder') +
    '<bdi>' +
    esc(s.root) +
    '</bdi></div><div class="usage"><strong>' +
    value +
    ' <small>' +
    unit +
    '</small></strong><span>已统计占用</span></div><div class="counts">' +
    icon('file') +
    count(f.files) +
    ' 个文件 ' +
    icon('folder') +
    count(f.dirs) +
    ' 个目录</div>' +
    stack(ranked, 'disk')
  $('liveRank').innerHTML = ranked.map((n) => rankRow(n, f.disk, 'disk', true)).join('')
  $('loading').hidden = nodes.some((n) => n.disk > 0)
  if (!$('loading').hidden)
    $('loading').innerHTML = '<div class="spinner"></div><strong>正在读取目录</strong>'
  drawMap($('liveMap'), nodes, 'disk', true)
}

$('switchView').onclick = () => {
  if (!status?.scanning || !data) return
  showPrevious = !showPrevious
  updateLive(status)
}
new ResizeObserver(() => {
  if (isLive() && status?.live) drawMap($('liveMap'), status.live.nodes || [], 'disk')
}).observe($('liveMap'))

async function poll(wait = false) {
  clearTimeout(pollTimer)
  if (expired) return
  if (key && !/^[!-~]{1,1024}$/.test(key)) return locked(401)
  pendingStatus?.abort()
  const request = (pendingStatus = new AbortController())
  try {
    const params = { preview: 1 }
    if (wait === true) Object.assign(params, { wait: 1, v: version, rev: revision })
    const s = await api('status', params, { signal: request.signal })
    if (request.signal.aborted) return
    localDeadline = Math.min(localDeadline, Date.now() + s.remainingMs)
    checkDeadline()
    if (expired) return
    sessionStorage.setItem('key', key)
    $('access').close()
    $('token').value = ''
    $('lock').hidden = false
    status = s
    $('hostname').textContent = s.host + (s.tailnet ? ' · Tailnet' : '')
    $('rescan').disabled = s.scanning
    $('rescan').classList.toggle('busy', s.scanning)
    $('rescan').querySelector('span').textContent = s.scanning ? '扫描中' : '重新扫描'
    const watching = s.watch && !s.scanning && !s.error && !s.watchWarning
    const warn = s.error || (!s.scanning && (s.errors || s.watchWarning))
    let state = '扫描完成'
    if (s.scanning) state = '正在扫描'
    else if (s.error) state = '扫描失败'
    else if (s.watchWarning) state = '监听受限'
    else if (watching) state = s.errors ? '监听中，部分未读取' : '实时监听'
    else if (s.errors) state = '扫描完成，' + count(s.errors) + ' 项读取错误'
    $('status').innerHTML =
      '<span class="' +
      (warn ? 'warning' : 'success') +
      '">' +
      icon(s.scanning ? 'refresh' : warn ? 'warn' : watching ? 'activity' : 'check') +
      state +
      '</span>' +
      '<span>' +
      count(s.count || 0) +
      ' 项</span><span>' +
      (watching && s.updated
        ? new Date(s.updated).toLocaleTimeString('zh-CN', { hour12: false }) + ' 更新'
        : elapsed(s.elapsed || 0)) +
      '</span>' +
      '<span title="' +
      esc(new Date(s.expiresAt).toLocaleString('zh-CN', { hour12: false })) +
      '">' +
      new Date(s.expiresAt).toLocaleTimeString('zh-CN', { hour12: false }) +
      ' 自动退出</span>'
    if (s.scanning) updateLive(s)
    else if (!s.version) {
      clearLive()
      $('loading').hidden = false
      $('loading').innerHTML = icon('warn') + '<strong>扫描失败</strong><span>' + esc(s.error) + '</span>'
    }
    const sync = version && s.watch && !s.scanning && version === s.version && revision !== s.revision
    if (s.version && (version !== s.version || sync)) {
      const restore =
        data?.crumbs
          .slice(1)
          .map((n) => n.name)
          .join('/') || ''
      if (sync && pendingView) {
        pollTimer = setTimeout(poll, 100)
        return
      }
      if (!sync) closeSearch()
      await browse(0, sync ? 'sync' : 'replace', { restore, version: s.version })
      if (request.signal.aborted) return
      revision = s.revision || 0
      if (sync && !$('results').hidden) $('query').oninput(true)
    }
    if (!s.scanning && (isLive() || showPrevious)) clearLive()
    if (s.scanning && data) $('switchView').hidden = false
    clearTimeout(pollTimer)
    const interval = document.hidden ? 1000 : s.elapsed < 500 ? 90 : 200
    if (s.watch && !s.error && !s.scanning)
      pollTimer = setTimeout(() => poll(true), document.hidden ? 1000 : 20)
    else pollTimer = setTimeout(poll, s.scanning ? interval : 5500)
  } catch (e) {
    if (request.signal.aborted || expired || e.cause === 401 || e.cause === 403) return
    if ($('access').open) {
      $('accessHint').textContent = '无法连接服务器，请稍后重试。'
      return
    }
    if (e.name === 'AbortError') {
      pollTimer = setTimeout(poll, 400)
      return
    }
    $('status').textContent = '连接中断，正在重试…'
    if (!data) $('loading').innerHTML = '<div class="spinner"></div><strong>正在重新连接</strong>'
    pollTimer = setTimeout(poll, 2000)
  }
}
$('rescan').onclick = async () => {
  $('rescan').disabled = true
  try {
    await api('rescan', {}, { method: 'POST' })
  } catch (e) {
    failure(e)
  }
  poll()
}

async function browse(id, action = 'push', options = {}) {
  pendingView?.abort()
  const request = (pendingView = new AbortController())
  const v = options.version || version
  const sync = action === 'sync'
  const fresh = !sync && action !== 'stay'
  const params = { id, v, metric, depth }
  if (options.restore) params.restore = options.restore
  if (sync && selected) params.selected = selected.id
  if (options.select && mode === 'list') params.locate = options.select.id
  if (mode === 'list') Object.assign(params, { sort, reverse: reverse ? 1 : 0, page: fresh ? 0 : page })
  let result
  try {
    result = await api('view', params, { signal: pendingView.signal })
  } catch (e) {
    if (action === 'replace' || sync) throw e
    failure(e)
    return
  } finally {
    if (request === pendingView) pendingView = null
  }
  if (action === 'replace') {
    historyIDs = []
    cursor = -1
    version = v
  }
  if (action === 'pop') cursor = options.cursor
  if (action === 'replace' || (action === 'push' && historyIDs[cursor] !== id)) {
    historyIDs.splice(++cursor)
    historyIDs.push(result.crumbs.at(-1).id)
  }
  const previous = selected
  const listTop = sync ? $('listing').querySelector('.rows')?.scrollTop || 0 : 0
  if (sync && result.crumbs.at(-1).id !== current().id) {
    historyIDs = [result.crumbs.at(-1).id]
    cursor = 0
  }
  if (mode === 'map') $('listing').replaceChildren()
  else $('map').replaceChildren()
  data = result
  page = data.page || 0
  clearHover()
  byKey = new Map()
  function index(n, parentPath, branch) {
    n.branch = n.kind === 'more' && n.parent === current().id ? -1 : branch
    n.key = n.id < 0 ? 'other' + n.parent : String(n.id)
    n.path = n.kind === 'more' ? parentPath : join(parentPath, n.name)
    byKey.set(n.key, n)
    n.children?.forEach((c) => index(c, n.path, branch))
  }
  const path = locationPath()
  data.nodes ||= []
  data.nodes.forEach((n, i) => index(n, path, i))
  data.list?.forEach((n, i) => index(n, path, byKey.get(String(n.id))?.branch ?? i + page * data.pageSize))
  selected = sync ? result.selected || null : options.select || (fresh ? null : previous)
  if (sync && selected) selected.branch = data.nodes.findIndex((n) => n.id === selected.branchID)
  if (selected) selected = byKey.get(String(selected.id)) || selected
  $('loading').hidden = true
  renderNav()
  renderMain(sync)
  if (listTop && $('listing').querySelector('.rows')) $('listing').querySelector('.rows').scrollTop = listTop
  if (options.select) document.querySelector('#listing .chosen')?.scrollIntoView({ block: 'center' })
  renderSummary()
  largeFiles = null
  showTab(tab, sync)
  if (fresh) {
    const view = $(mode === 'map' ? 'map' : 'listing')
    if (!matchMedia('(prefers-reduced-motion: reduce)').matches)
      view.animate(
        [
          { opacity: 0.3, transform: 'scale(.989)' },
          { opacity: 1, transform: 'scale(1)' },
        ],
        { duration: 180, easing: 'ease-out' },
      )
  }
}
function refresh() {
  if (data) browse(current().id, 'stay')
}
function renderNav() {
  $('back').disabled = cursor <= 0
  $('forward').disabled = cursor >= historyIDs.length - 1
  $('up').disabled = current().parent === -1
  $('copy').disabled = false
  $('crumbs').innerHTML = data.crumbs
    .map(
      (n, i) =>
        (i ? icon('chevron') : icon('disk')) +
        '<button data-id="' +
        n.id +
        '" title="' +
        esc(n.name) +
        '">' +
        esc(n.name) +
        '</button>',
    )
    .join('')
  $('crumbs').scrollLeft = $('crumbs').scrollWidth
  $('level').textContent = depth
  $('less').disabled = depth <= 1
  $('more').disabled = depth >= 5
  $('mapMode').setAttribute('aria-pressed', mode === 'map')
  $('listMode').setAttribute('aria-pressed', mode === 'list')
  document.querySelector('.level').hidden = mode !== 'map'
}
$('crumbs').onclick = (e) => {
  const button = e.target.closest('button')
  if (button) browse(Number(button.dataset.id))
}
function go(delta) {
  const i = cursor + delta
  if (historyIDs[i] !== undefined) browse(historyIDs[i], 'pop', { cursor: i })
}
$('back').onclick = () => go(-1)
$('forward').onclick = () => go(1)
$('up').onclick = () => {
  if (data && current().parent >= 0) browse(current().parent)
}
$('mapMode').onclick = () => setMode('map')
$('listMode').onclick = () => setMode('list')
function setMode(next) {
  if (!data || mode === next) return
  mode = next
  refresh()
}
function level(delta) {
  if (!data || mode !== 'map') return
  depth = Math.max(1, Math.min(5, depth + delta))
  refresh()
}
$('more').onclick = () => level(1)
$('less').onclick = () => level(-1)
$('expand').onclick = () => {
  const on = document.body.classList.toggle('focus')
  $('expand').innerHTML = icon(on ? 'shrink' : 'expand')
  $('expand').setAttribute('aria-pressed', on)
  $('expand').title = on ? '退出专注模式 (F)' : '专注模式 (F)'
  $('expand').setAttribute('aria-label', $('expand').title)
}
async function copy(text) {
  try {
    await navigator.clipboard.writeText(text)
    toast('路径已复制')
  } catch {
    modal('复制路径', '<input id="manual" readonly value="' + esc(text) + '">')
    $('manual').select()
  }
}
$('copy').onclick = () => copy(locationPath())

function renderMain(animate = false) {
  const isMap = mode === 'map'
  $('map').hidden = !isMap
  $('listing').hidden = isMap
  const empty = !current().count || (isMap && !data.nodes.some((n) => size(n) > 0))
  $('empty').hidden = !empty
  if (empty) {
    $('map').replaceChildren()
    $('listing').replaceChildren()
    $('empty').innerHTML =
      icon('folder') +
      '<strong>' +
      (current().count ? '没有占用空间的条目' : '此目录没有可显示的条目') +
      '</strong>' +
      (current().count
        ? '<button class="primary" id="all">查看列表</button>'
        : current().parent >= 0
          ? '<button class="secondary" id="parent">返回上级</button>'
          : '')
    if ($('all')) $('all').onclick = () => setMode('list')
    if ($('parent')) $('parent').onclick = () => $('up').click()
    return
  }
  if (isMap) drawMap($('map'), data.nodes, metric, animate)
  else drawList()
  highlight()
}
new ResizeObserver(() => {
  if (data && mode === 'map') renderMain()
}).observe($('map'))

function drawList() {
  const total = current().count,
    pages = Math.ceil(total / data.pageSize)
  const column = (id, title) =>
    '<button data-sort="' +
    id +
    '">' +
    title +
    (sort === id ? icon(reverse === (id === 'name') ? 'down' : 'up') : '') +
    '</button>'
  $('listing').innerHTML =
    '<div class="tr head">' +
    column('name', '名称') +
    column('size', metric === 'disk' ? '磁盘占用' : '文件大小') +
    '<span>占比</span>' +
    column('time', '修改时间') +
    '</div><div class="rows">' +
    data.list
      .map(
        (n) =>
          '<button class="tr record" data-key="' +
          n.key +
          '" data-branch="' +
          n.branch +
          '" style="--accent:' +
          accent(n.branch) +
          '">' +
          '<span>' +
          glyph(n) +
          '<bdi>' +
          esc(n.name) +
          '</bdi></span><span>' +
          bytes(size(n)) +
          '</span><span><i class="track"><i style="width:' +
          ((size(n) / size(current())) * 100 || 0) +
          '%"></i></i>' +
          esc(pct(size(n), size(current()))) +
          '</span><span>' +
          time(n.modified) +
          '</span></button>',
      )
      .join('') +
    '</div><div class="pages"><span>共 ' +
    count(total) +
    ' 项</span><span class="spacer"></span><button class="square" id="prevPage" title="上一页" ' +
    (!page ? 'disabled' : '') +
    '>' +
    icon('left') +
    '</button>' +
    (page + 1) +
    ' / ' +
    pages +
    '<button class="square" id="nextPage" title="下一页" ' +
    (page + 1 >= pages ? 'disabled' : '') +
    '>' +
    icon('right') +
    '</button></div>'
  $('listing')
    .querySelectorAll('[data-sort]')
    .forEach(
      (el) =>
        (el.onclick = () => {
          reverse = sort === el.dataset.sort ? !reverse : false
          sort = el.dataset.sort
          page = 0
          refresh()
        }),
    )
  $('prevPage').onclick = () => {
    page--
    refresh()
  }
  $('nextPage').onclick = () => {
    page++
    refresh()
  }
}

function stack(nodes, measure) {
  const bars = nodes.filter((c) => c[measure] > 0).map((c) => ({ branch: c.branch, weight: c[measure] }))
  if (bars.length > 11) bars.push({ branch: -1, weight: bars.splice(10).reduce((s, c) => s + c.weight, 0) })
  const parts = bars
    .map((c) => '<i style="background:' + accent(c.branch) + ';flex:' + c.weight + '"></i>')
    .join('')
  return '<div class="stack">' + parts + '</div>'
}

function renderSummary() {
  const n = selected || current()
  const [value, unit] = bytes(size(n)).split(' ')
  const ratio = pct(size(n), size(current()))
  const title = selected ? n.name : locationPath()
  $('summary').innerHTML =
    '<div class="summary-title">' +
    (selected
      ? '<span class="selected-icon" style="color:' + accent(n.branch ?? 0) + '">' + glyph(n) + '</span>'
      : icon('folder')) +
    '<bdi title="' +
    esc(n.path || title) +
    '">' +
    esc(title) +
    '</bdi><span class="spacer"></span>' +
    (selected
      ? '<button class="square" id="copyItem" title="复制所选路径">' +
        icon('copy') +
        '</button><button class="square" id="deselect" title="取消选择">' +
        icon('x') +
        '</button>'
      : '') +
    '</div><div class="usage"><strong title="' +
    count(size(n)) +
    ' 字节">' +
    value +
    ' <small>' +
    unit +
    '</small></strong>' +
    '<label class="metric"><select id="metric" aria-label="统计方式"><option value="disk">磁盘占用</option><option value="apparent">文件大小</option></select>' +
    icon('down') +
    '</label></div>' +
    (n.kind === 'dir'
      ? '<div class="counts">' +
        icon('file') +
        count(n.files) +
        ' 个文件 ' +
        icon('folder') +
        count(n.dirs) +
        ' 个目录</div>'
      : '<div class="counts">' + esc(kinds[n.kind]) + ' · ' + time(n.modified) + '</div>') +
    (selected
      ? '<div class="selection"><span>占当前目录 ' +
        esc(ratio) +
        '</span><button class="secondary" id="openItem">' +
        (n.kind === 'dir' ? '进入目录' : '定位文件') +
        icon('right') +
        '</button></div>'
      : stack(data.nodes, metric))
  $('metric').value = metric
  $('metric').onchange = (e) => {
    metric = e.target.value
    page = 0
    refresh()
  }
  if (selected) {
    $('copyItem').onclick = () => copy(n.path)
    $('deselect').onclick = () => select(null)
    $('openItem').onclick = () => open(n)
  }
}
function select(n) {
  selected = n
  renderSummary()
  highlight()
}
function highlight() {
  document.querySelectorAll('.chosen').forEach((el) => el.classList.remove('chosen'))
  if (!selected) return
  document.querySelectorAll('[data-key="' + selected.id + '"]').forEach((el) => el.classList.add('chosen'))
}
function open(n) {
  if (n.kind === 'more') {
    mode = 'list'
    page = 0
    browse(n.parent)
  } else if (n.kind === 'dir') browse(n.id)
  else locate(n)
}
function locate(n) {
  mode = 'list'
  browse(n.parent, 'push', { select: n })
}
function rankRow(n, total, measure, live) {
  const tag = live ? 'div' : 'button'
  return (
    '<' +
    tag +
    ' class="rank-row" style="--accent:' +
    accent(n.branch) +
    '" data-key="' +
    n.key +
    '" data-branch="' +
    n.branch +
    '">' +
    glyph(n) +
    '<bdi>' +
    esc(label(n)) +
    '</bdi><span>' +
    bytes(n[measure], 1) +
    '</span><small>' +
    esc(pct(n[measure], total)) +
    '</small></' +
    tag +
    '>'
  )
}

async function showTab(next, sync = false) {
  tab = next
  $('parts').setAttribute('aria-pressed', tab === 'parts')
  $('largest').setAttribute('aria-pressed', tab === 'largest')
  pendingLargest?.abort()
  if (tab === 'largest' && !largeFiles) {
    if (!sync) {
      $('items').textContent = ''
      $('rank').innerHTML = '<div class="muted">正在查找…</div>'
    }
    pendingLargest = new AbortController()
    try {
      const result = await api(
        'search',
        { id: current().id, largest: 1, v: version, metric },
        { signal: pendingLargest.signal },
      )
      largeFiles = result.matches
      for (const n of largeFiles) {
        n.key = String(n.id)
        n.branch = data.nodes.findIndex((c) => c.id === n.branchID)
        if (!byKey.has(n.key)) byKey.set(n.key, n)
      }
    } catch (e) {
      failure(e)
      return
    }
  }
  const items = tab === 'parts' ? data.nodes : largeFiles
  $('items').textContent = tab === 'parts' ? count(current().count) + ' 项' : '前 ' + items.length + ' 项'
  $('rank').innerHTML =
    items.map((n) => rankRow(n, size(current()), metric, false)).join('') ||
    '<div class="muted">没有可显示的项目</div>'
  if (!sync) $('rank').scrollTop = 0
  highlight()
}
$('parts').onclick = () => {
  if (data) showTab('parts')
}
$('largest').onclick = () => {
  if (data) showTab('largest')
}

function clearHover() {
  clearTimeout(tooltipTimer)
  $('tip').hidden = true
  document.querySelectorAll('.hot').forEach((el) => el.classList.remove('hot'))
  lastHover = null
}
function hover(n, e) {
  const tip = $('tip')
  if (n !== lastHover) {
    clearHover()
    if (!n) return
    lastHover = n
    const matching = document.querySelectorAll(
      '#visual [data-key="' + n.key + '"],#rank [data-key="' + n.key + '"]',
    )
    matching.forEach((el) => el.classList.add('hot'))
    if (!document.querySelector('#rank .hot'))
      document.querySelector('#rank [data-branch="' + n.branch + '"]')?.classList.add('hot')
    if (!document.querySelector('#visual .hot'))
      document.querySelector('#visual [data-branch="' + n.branch + '"]')?.classList.add('hot')
    tip.innerHTML =
      '<strong>' +
      glyph(n) +
      esc(label(n)) +
      '</strong><div>' +
      esc(n.path) +
      '</div><span>' +
      bytes(size(n)) +
      ' · ' +
      esc(pct(size(n), size(current()))) +
      (n.kind === 'dir'
        ? ' · ' + count(n.files) + ' 个文件'
        : n.kind === 'more'
          ? ' · 单击查看列表'
          : ' · ' + esc(kinds[n.kind])) +
      '</span>'
    tooltipTimer = setTimeout(() => {
      tip.hidden = false
      positionTip(e)
    }, 270)
  }
  if (!tip.hidden) positionTip(e)
}
function positionTip(e) {
  const tip = $('tip')
  const x = e.clientX + 18,
    y = e.clientY + 20
  tip.style.left =
    Math.max(8, x + tip.offsetWidth + 10 > innerWidth ? e.clientX - tip.offsetWidth - 16 : x) + 'px'
  tip.style.top =
    Math.max(8, y + tip.offsetHeight + 10 > innerHeight ? e.clientY - tip.offsetHeight - 12 : y) + 'px'
}
function eventNode(e) {
  return byKey.get(e.target.closest('[data-key]')?.dataset.key)
}
for (const area of [$('visual'), $('rank')]) {
  area.addEventListener('pointermove', (e) => {
    if (e.pointerType === 'mouse') hover(eventNode(e), e)
  })
  area.addEventListener('pointerleave', clearHover)
  area.addEventListener('scroll', clearHover, true)
  area.addEventListener('click', (e) => {
    const n = eventNode(e)
    if (!n) return
    clearHover()
    if (n.kind === 'more' || e.detail === 0) open(n)
    else select(n)
  })
  area.addEventListener('dblclick', (e) => {
    const n = eventNode(e)
    if (n && n.kind !== 'more') open(n)
  })
}
$('visual').addEventListener('contextmenu', (e) => {
  e.preventDefault()
  if (!isLive()) $('up').click()
})

function closeSearch() {
  pendingSearch?.abort()
  clearTimeout(searchTimer)
  $('results').hidden = true
  $('query').value = ''
  $('query').blur()
  results = []
}
function chooseResult(index) {
  const n = results[index]
  if (!n) return
  closeSearch()
  if (n.kind === 'dir') browse(n.id)
  else locate(n)
}
$('query').oninput = (event) => {
  const sync = event === true
  const q = $('query').value.trim()
  pendingSearch?.abort()
  clearTimeout(searchTimer)
  const panel = $('results')
  panel.hidden = !q || !data
  if (panel.hidden) return
  if (!sync) {
    results = []
    panel.innerHTML = '<div class="muted">正在搜索…</div>'
  }
  searchTimer = setTimeout(
    async () => {
      pendingSearch = new AbortController()
      try {
        const result = await api('search', { q, v: version, id: 0, metric }, { signal: pendingSearch.signal })
        const oldID = sync ? results[activeResult]?.id : null
        results = result.matches
        activeResult = Math.max(
          0,
          results.findIndex((n) => n.id === oldID),
        )
        panel.innerHTML =
          '<div class="result-count">' +
          (result.count
            ? '找到 ' + count(result.count) + ' 项' + (result.count > 50 ? '，按大小显示前 50 项' : '')
            : '未找到匹配项') +
          '</div>' +
          results
            .map(
              (n, i) =>
                '<button data-index="' +
                i +
                '" class="' +
                (i === activeResult ? 'active' : '') +
                '">' +
                glyph(n) +
                '<span><bdi>' +
                esc(n.name) +
                '</bdi><small>' +
                esc(n.path) +
                '</small></span>' +
                bytes(size(n), 1) +
                '</button>',
            )
            .join('')
        if (!sync) panel.scrollTop = 0
      } catch (e) {
        if (e.name !== 'AbortError') panel.textContent = '搜索失败，请重试'
      }
    },
    sync ? 0 : 170,
  )
}
$('results').onclick = (e) => {
  const hit = e.target.closest('[data-index]')
  if (hit) chooseResult(Number(hit.dataset.index))
}
$('query').onkeydown = (e) => {
  if (e.key === 'Escape') {
    e.preventDefault()
    closeSearch()
  }
  if (!results.length || $('results').hidden) return
  if (e.key === 'Enter') chooseResult(activeResult)
  if (['ArrowUp', 'ArrowDown'].includes(e.key)) {
    e.preventDefault()
    activeResult = (activeResult + (e.key === 'ArrowDown' ? 1 : -1) + results.length) % results.length
    $('results').querySelector('.active')?.classList.remove('active')
    const row = $('results').querySelector('[data-index="' + activeResult + '"]')
    row.classList.add('active')
    row.scrollIntoView({ block: 'nearest' })
  }
}
document.addEventListener('pointerdown', (e) => {
  if (!e.target.closest('.searchbox') && !$('results').hidden) closeSearch()
})
document.addEventListener('keydown', (e) => {
  if (
    $('access').open ||
    $('modal').open ||
    /INPUT|SELECT|TEXTAREA/.test(e.target.tagName) ||
    e.ctrlKey ||
    e.metaKey
  )
    return
  const k = e.key.toLowerCase()
  if (isLive() && !['?', 'f', 'escape'].includes(k)) return
  if (e.altKey) {
    if (k === 'arrowleft' || k === 'arrowright') {
      e.preventDefault()
      go(k === 'arrowleft' ? -1 : 1)
    }
    return
  }
  if (k === 'enter' && selected && !e.target.closest('button')) {
    open(selected)
    return
  }
  const actions = {
    '/': () => $('query').focus(),
    '?': () => $('help').click(),
    m: () => setMode('map'),
    l: () => setMode('list'),
    r: () => $('rescan').click(),
    f: () => $('expand').click(),
    '-': () => $('less').click(),
    '+': () => $('more').click(),
    '=': () => $('more').click(),
    backspace: () => $('up').click(),
    escape: () => {
      if (selected && !isLive()) select(null)
      else if (document.body.classList.contains('focus')) $('expand').click()
    },
  }
  if (Object.hasOwn(actions, k)) {
    e.preventDefault()
    actions[k]()
  }
})
poll()
