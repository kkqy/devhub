export const ui = {
  data: null,
  page: 'overview',
  listOnly: false,
  settingsNode: 'local',
  settingsTab: 'hosts',
  imageTab: 'disks',
  delay: +(localStorage.getItem('refresh') ?? 5000),
  range: 15,
  search: '',
  filter: '',
  kind: '',
  pageNo: 1,
  pageSize: 10,
  menu: null,
  detail: null,
  tab: 'info',
  theme: localStorage.getItem('theme') || 'light',
}
export const pages = {
  overview: ['资源总览', 'LayoutDashboard'],
  environments: ['测试环境', 'Layers'],
  containers: ['容器', 'Container'],
  vms: ['虚拟机', 'Monitor'],
  images: ['镜像中心', 'HardDrive'],
  snapshots: ['环境快照', 'FileClock'],
  nodes: ['宿主机与队列', 'Server'],
  templates: ['环境模板', 'Boxes'],
  activity: ['操作记录', 'History'],
  mcp: ['MCP 接入', 'Plug'],
  settings: ['系统设置', 'Settings'],
}
export const actions = {
  start: ['启动', 'Play'],
  stop: ['停止', 'Square'],
  restart: ['重启', 'RotateCw'],
  pause: ['暂停', 'Pause'],
  unpause: ['恢复运行', 'Play'],
  delete: ['移除', 'Trash2'],
  reset: ['重置环境', 'RefreshCcw'],
  release: ['释放环境', 'Trash2'],
  cancel: ['取消创建', 'CircleX'],
  retry: ['重试创建', 'RefreshCw'],
}
export const groups = {
  running: '运行中',
  paused: '已暂停',
  stopped: '已停止',
  starting: '启动中',
  error: '异常',
}
export function status(m) {
  if (m.state === 'running')
    return m.health === 'unhealthy' ? 'error' : m.health === 'starting' ? 'starting' : 'running'
  if (m.state === 'paused') return 'paused'
  if (m.state === 'restarting' || m.state === 'created') return 'starting'
  if (m.state === 'exited' && !/Exited \((?!0\)|143\)|137\))/.test(m.status)) return 'stopped'
  return m.state === 'stopped' ? 'stopped' : 'error'
}
export const esc = (s) =>
  String(s ?? '').replace(
    /[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
  )
export const icon = (name, size = 18) =>
  `<svg class="ico" width="${size}" height="${size}" aria-hidden="true"><use href="./icons.svg#${name}"/></svg>`
export const button = (action, glyph, label, extra = '') =>
  `<button type="button" class="icon-btn" aria-label="${esc(label)}" title="${esc(label)}" data-act="${action}" ${extra}>${icon(glyph, 18)}</button>`
export const tag = (label, state) => `<span class="tag ${state}"><i></i>${esc(label)}</span>`
export function pageTabs(action, label, tabs, selected) {
  return `<div role="group" class="segmented page-tabs" aria-label="${label}">
    ${Object.entries(tabs)
      .map(
        ([id, title]) =>
          `<button data-act="${action}" data-id="${id}" aria-pressed="${id === selected}">${title}</button>`,
      )
      .join('')}
  </div>`
}
export const bytes = (n) => {
  if (n == null) return '—'
  const unit = Math.max(0, Math.min(4, Math.floor(Math.log(n || 1) / Math.log(1024))))
  return `${+(n / 1024 ** unit).toFixed(unit > 2 ? 1 : 0)} ${['B', 'KiB', 'MiB', 'GiB', 'TiB'][unit]}`
}
export const pct = (n) => (n == null ? '—' : n.toFixed(1) + '%')
export const ago = (at) => {
  const age = Math.max(0, (Date.now() - Date.parse(at)) / 1000)
  if (age < 60) return '刚刚'
  if (age < 3600) return Math.floor(age / 60) + ' 分钟前'
  if (age < 86400) return Math.floor(age / 3600) + ' 小时前'
  return Math.floor(age / 86400) + ' 天前'
}
export const clock = (at) => new Date(at).toLocaleTimeString('zh-CN', { hour12: false })
export const date = (at) => new Date(at).toLocaleString('zh-CN', { hour12: false })
export const machine = (id) => ui.data.machines.find((m) => m.id === id)
export const env = (id) => ui.data.environments.find((e) => e.id === id)
export const label = (m) => (m.managed ? m.role : m.name)
export const empty = (glyph, title, desc = '', extra = '') =>
  `<div class="empty">${icon(glyph, 32)}<strong>${esc(title)}</strong>${desc ? `<p>${esc(desc)}</p>` : ''}${extra}</div>`
export const tplName = (id) => ui.data.templates.find((t) => t.id === id)?.name || id || '自定义'
export function leaseStatus(e) {
  if (e.phase === 'queued') return '等待分配'
  if (!e.network) return '—'
  if (e.pinned) return '已固定'
  return e.expires_at ? date(e.expires_at) : '长期保留'
}
export function envTag(e) {
  if (e.phase === 'queued') return tag('排队中', 'paused')
  if (e.phase === 'expired') return tag('租约到期', 'stopped')
  if (e.phase === 'cancelled') return tag('已取消', 'stopped')
  const flags = {
    restoring: '恢复中',
    snapshotting: '保存中',
    exporting: '另存中',
    creating: '创建中',
    changing: '变更中',
    resetting: '重置中',
    releasing: '释放中',
  }
  if (flags[e.phase]) return tag(flags[e.phase], 'starting')
  if (e.phase === 'failed') return tag('操作失败', 'error')
  if (ui.data.nodes.find((n) => n.name === e.node)?.error) return tag('未连接', 'stopped')
  const ms = ui.data.machines.filter((m) => m.environment === e.id)
  if (ms.length !== e.machines.length) return tag('资源缺失', 'error')
  if (ms.every((m) => status(m) === 'running')) return tag('运行中', 'running')
  if (ms.some((m) => status(m) === 'error')) return tag('异常', 'error')
  if (ms.some((m) => status(m) === 'starting')) return tag('启动中', 'starting')
  if (ms.every((m) => status(m) === 'stopped')) return tag('已停止', 'stopped')
  return tag('部分运行', 'paused')
}

export function machineIcon(m) {
  if (m.kind !== 'vm') return `<span class="resource-icon">${icon('Container', 19)}</span>`
  return `<span class="resource-icon vm">${icon('Monitor', 18)}</span>`
}

export function frame() {
  const nav = (key) =>
    `<a href="#${key}" class="nav-item" title="${pages[key][0]}" data-nav="${key}">${icon(pages[key][1], 19)}<span>${pages[key][0]}</span><b id="count-${key}"></b></a>`
  return `<div class="veil" data-act="menu"></div>
 <aside class="sidebar">
   <a href="#overview" class="brand"><img src="./logo.svg" alt="" width="35" height="35"><span>DevHub</span></a>
   <nav aria-label="主导航">
    <p>工作空间</p>
    ${['overview', 'environments', 'containers', 'vms'].map(nav).join('')}
    <p>管理</p>
    ${['nodes', 'images', 'snapshots', 'templates', 'activity', 'mcp'].map(nav).join('')}
    ${ui.data.user.role === 'admin' ? nav('settings') : ''}
   </nav>
   <div id="host-card"></div>
 </aside>
 <section class="workspace">
   <header>
     ${button('menu', 'PanelLeft', '切换侧边栏')}
     <span class="sep"></span>
     <div class="crumb"><span>控制台</span>${icon('ChevronRight', 14)}<strong id="crumb"></strong></div>
     <div id="connection"></div>
     <div class="top-tools">
       ${button('theme', 'Moon', '切换深色模式')}${button('notices', 'Bell', '最近操作')}
       <span class="sep"></span><button class="avatar" data-act="account" title="访问设置" aria-label="访问设置">DH</button>
     </div>
   </header>
   <main id="main" tabindex="-1">
    <div class="heading">
     <h1 id="heading"></h1>
     <div class="heading-tools">
       <span id="last-update"></span>
       <div class="refresh group">
         ${button('refresh', 'RefreshCw', '刷新')}
         <label class="choose"><select id="refresh" aria-label="自动刷新间隔">
           ${[0, 5000, 10000, 30000, 60000].map((v) => `<option value="${v}" ${v === ui.delay ? 'selected' : ''}>${v ? v / 1000 + ' 秒' : '手动'}</option>`).join('')}
         </select>${icon('ChevronDown', 14)}</label>
       </div>
       <button class="primary" id="primary-action"></button>
     </div>
    </div>
    <div id="offline"></div>
    <div id="content"></div>
   </main>
 </section>`
}

export function chrome() {
  const d = ui.data
  const name = pages[ui.page][0]
  const content = document.getElementById('content')
  content.dataset.page = ui.page
  content.classList.toggle('list-only', ui.page === 'overview' && ui.listOnly)
  document.title = name + ' · DevHub'
  for (const node of document.querySelectorAll('[data-nav]')) {
    node.classList.toggle('current', node.dataset.nav === ui.page)
    if (node.dataset.nav === ui.page) node.setAttribute('aria-current', 'page')
    else node.removeAttribute('aria-current')
  }
  for (const id of ['heading', 'crumb']) document.getElementById(id).textContent = name
  document.getElementById('count-containers').textContent = d.error
    ? ''
    : d.machines.filter((m) => m.kind === 'container').length
  document.getElementById('count-vms').textContent = d.error
    ? ''
    : d.machines.filter((m) => m.kind === 'vm').length
  document.getElementById('host-card').innerHTML =
    `<button data-act="host" class="host-button" aria-label="主机详情">
  <span class="host-icon">${icon('Server', 19)}<i class="${d.nodes[0].error ? 'error' : 'running'}"></i></span>
  <span><strong>${esc(d.host.name || '宿主机')}</strong><small>${d.host.version ? 'Docker ' + esc(d.host.version) : '引擎未连接'}</small></span>
  ${icon('ChevronRight', 15)}</button>`
  document.getElementById('last-update').textContent =
    d.error || !Date.parse(d.updated) || Date.parse(d.updated) < 0
      ? ''
      : '更新于 ' + clock(d.updated)
  document.getElementById('connection').innerHTML =
    `${d.demo ? '<span class="demo">演示模式</span>' : ''}<span class="connection ${d.error ? 'error' : 'running'}"><i></i>${d.nodes.length > 1 ? d.nodes.filter((n) => !n.error).length + ' / ' + d.nodes.length + ' 节点在线' : d.error ? '引擎离线' : '引擎在线'}</span>`
  document.getElementById('offline').innerHTML = d.error
    ? `<div class="alert">${icon('CircleAlert')}${esc(d.error)}<button class="link" data-act="refresh">重试</button></div>`
    : ''
  const queue = d.nodes.reduce((sum, n) => sum + n.queued, 0)
  document.getElementById('count-nodes').textContent = queue || ''
  if (ui.page === 'overview' && (d.alerts.length || queue) && !d.error) {
    document.getElementById('offline').innerHTML =
      `<div class="capacity-note">${icon('Activity', 18)}<span>${esc(d.alerts[0] || '等待分配资源')}${queue ? ' · ' + queue + ' 个任务排队中' : ''}</span><button class="link" data-act="nodes">查看调度</button></div>`
  }
  const primary = document.getElementById('primary-action')
  const images = ui.page === 'images'
  primary.dataset.act = images ? 'imgBuild' : 'create'
  primary.innerHTML =
    icon('Plus', 18) +
    (images ? '<span>制作<span class="wide-label"> Windows </span>基盘</span>' : '创建环境')
  primary.disabled =
    (images && !!(d.images.error || d.nodes[0].error)) || d.nodes.every((n) => n.error)
  primary.hidden =
    ui.page === 'settings' || d.user.role === 'viewer' || (images && d.user.role !== 'admin')
  if (ui.page === 'templates' && d.user.role === 'admin') {
    primary.dataset.act = 'wb-edit'
    primary.innerHTML = icon('Plus', 18) + '新建模板'
    primary.disabled = false
  }
  document.querySelector('[data-act="theme"]').innerHTML = icon(
    ui.theme === 'dark' ? 'Sun' : 'Moon',
  )
  document
    .querySelector('[data-act="theme"]')
    .setAttribute('aria-label', ui.theme === 'dark' ? '切换浅色模式' : '切换深色模式')
}

function stats() {
  const d = ui.data,
    h = d.host
  const card = (
    title,
    value,
    text,
    fig,
    action,
  ) => `<button class="stat panel" data-act="${action}">
   <span>${title}</span><strong>${value}</strong>
   <small>${text}</small>
   <svg aria-hidden="true" class="figure" viewBox="0 0 116 94"><use href="./figures.svg#${fig}"/></svg>
 </button>`
  const count = (title, kind, fig, act) => {
    const items = d.machines.filter((m) => m.kind === kind)
    const running = items.filter((m) => status(m) === 'running').length
    return card(
      title,
      d.error ? '—' : items.length,
      d.error ? '等待连接' : `<i class="running"></i>${running} 运行中`,
      fig,
      act,
    )
  }
  const active = d.environments.filter((e) => e.phase === 'active').length
  return `<div class="stats">
  ${card('测试环境', d.environments.length, `<i class="starting"></i>${active} 已分配`, 'stack', 'environments')}
  ${count('容器', 'container', 'container', 'containers')}
  ${count('虚拟机', 'vm', 'desktop', 'vms')}
  ${card('磁盘使用率', h.capacity ? pct((h.disk * 100) / h.capacity) : '—', h.capacity ? bytes(h.disk) + ' / ' + bytes(h.capacity) : '等待采集', 'disk', 'host')}
 </div>`
}

export function points() {
  const history = ui.data.history || []
  if (!history.length) return []
  return history.filter((p) => Date.parse(p.at) >= Date.parse(history.at(-1).at) - ui.range * 60000)
}
export function chart() {
  const data = points(),
    host = ui.data.host
  if (!data.length)
    return empty(
      'ChartNoAxesCombined',
      '暂无监测数据',
      ui.data.error ? '连接引擎后开始采集' : '正在等待首次采集',
    )
  const t = Date.parse(data.at(-1).at),
    span = ui.range * 60000
  const x = (p) => Math.round((((Date.parse(p.at) - t + span) * 760) / span) * 10) / 10
  const y = (v) => +(160 - v * 1.6).toFixed(1)
  const curve = (key, color) => {
    const pts = data.filter((p) => p[key] != null).map((p) => [x(p), y(p[key])])
    if (!pts.length) return ''
    const d = pts
      .map(([a, b], i) => {
        if (!i) return `M${a} ${b}`
        return `L${a} ${b}`
      })
      .join(' ')
    return `<defs><linearGradient id="${key}" x1="0" y1="0" x2="0" y2="1"><stop stop-color="${color}" stop-opacity=".18"/><stop offset="1" stop-color="${color}" stop-opacity=".01"/></linearGradient></defs>
   <path d="${d} L${pts.at(-1)[0]} 160 H${pts[0][0]} Z" fill="url(#${key})"/><path d="${d}" stroke="${color}" stroke-width="2" stroke-linecap="round" vector-effect="non-scaling-stroke" fill="none"/>
   <circle cx="${pts.at(-1)[0]}" cy="${pts.at(-1)[1]}" r="3" fill="${color}"/>`
  }
  return `<div class="legend"><span><b class="dot-cpu"></b>CPU <strong>${pct(host.cpu)}</strong></span>
   <span><b class="dot-mem"></b>内存 <strong>${pct(host.total ? (host.memory * 100) / host.total : null)}</strong></span></div>
   <div class="graph" role="img" aria-label="最近 ${ui.range} 分钟 CPU 和内存使用率">
   ${[0, 25, 50, 75, 100].map((n) => `<span class="tick" style="bottom:${n}%">${n}%</span>`).join('')}
   <svg preserveAspectRatio="none" viewBox="0 0 760 160">${curve('memory', 'var(--teal)')}${curve('cpu', 'var(--blue)')}</svg>
   <div class="xaxis">${Array.from({ length: 6 }, (_, i) => `<span>${clock(t - span + (i * span) / 5).slice(0, 5)}</span>`).join('')}</div>
   <div id="guide" hidden></div><div id="tooltip" hidden></div></div>`
}

function doughnut() {
  const nodes = ui.data.machines
  let acc = 0
  const counts = Object.entries(groups).map(([key, title]) => {
    const n = nodes.filter((m) => status(m) === key).length
    const length = (n / Math.max(nodes.length, 1)) * 100
    const offset = acc
    acc += length
    return { key, title, n, offset, length }
  })
  const parts = counts.filter((c) => c.n > 0)
  if (!nodes.length)
    return empty('Gauge', '暂无实例', ui.data.error ? '等待引擎重新连接' : '创建环境后查看状态分布')
  return `<div class="distribution">
   <div class="ring"><svg viewBox="0 0 128 128" aria-hidden="true">
   ${parts.map((c) => `<circle cx="64" cy="64" r="54" pathLength="100" stroke="var(--${c.key})" stroke-width="14" stroke-dasharray="${Math.max(0.1, c.length - (parts.length > 1 ? 0.85 : 0))} 100" stroke-dashoffset="-${c.offset}" fill="none"/>`).join('')}
   </svg><strong>${nodes.length}</strong><span>实例总数</span></div>
   <div class="counts">${counts
     .filter((c) => c.key !== 'starting' || c.n)
     .map(
       (c) =>
         `<button data-act="byStatus" data-id="${c.key}"><i class="${c.key}"></i><span>${c.title}</span><strong>${c.n}</strong></button>`,
     )
     .join('')}</div></div>`
}

export function dashboard() {
  return `${stats()}<div class="viz">
  <section class="panel trend">
   <div class="line"><h2>主机资源趋势</h2>
    <label class="choose small"><select id="range" aria-label="趋势时间范围">
     ${[5, 15, 30, 60].map((n) => `<option value="${n}" ${n === ui.range ? 'selected' : ''}>最近 ${n === 60 ? '1 小时' : n + ' 分钟'}</option>`).join('')}
    </select>${icon('ChevronDown', 13)}</label>
   </div><div id="graph-area">${chart()}</div>
  </section>
  <section class="panel distribution-panel">
   <div class="line"><h2>实例状态</h2>${button('instances', 'ArrowUpRight', '查看所有实例')}</div>
   ${doughnut()}
  </section>
 </div>`
}

function table(rows, heads, cls = '') {
  return `<div class="table-wrap" data-scroll="rows"><table class="${cls}"><thead><tr>${heads.map((h) => `<th>${h}</th>`).join('')}</tr></thead><tbody>${rows}</tbody></table></div>`
}

function pager(total) {
  const num = Math.max(1, Math.ceil(total / ui.pageSize))
  ui.pageNo = Math.min(num, ui.pageNo)
  return `<div class="pager"><span>共 ${total} 条</span>
   <label class="choose small"><select id="page-size" aria-label="每页条数">${[10, 20, 50].map((n) => `<option value="${n}" ${n === ui.pageSize ? 'selected' : ''}>${n} 条 / 页</option>`).join('')}</select>${icon('ChevronDown', 13)}</label>
   ${button('prev', 'ChevronLeft', '上一页', ui.pageNo === 1 ? 'disabled' : '')}<b>${ui.pageNo}</b><span>/ ${num}</span>${button('next', 'ChevronRight', '下一页', ui.pageNo === num ? 'disabled' : '')}</div>`
}
const slice = (rows) => rows.slice((ui.pageNo - 1) * ui.pageSize, ui.pageNo * ui.pageSize)
function includes(...parts) {
  return parts.join(' ').toLowerCase().includes(ui.search.trim().toLowerCase())
}
function option(k, v, current) {
  return `<option value="${esc(k)}" ${k === current ? 'selected' : ''}>${esc(v)}</option>`
}
export function toolbar() {
  const main = ui.page === 'overview',
    activity = ui.page === 'activity',
    environments = ui.page === 'environments'
  const filters = activity
    ? [...new Set(ui.data.events.map((e) => e.source))].map((source) => [source, source])
    : Object.entries(groups)
  return `<div class="toolbar">
   ${
     main
       ? `<div class="list-label"><h2>实例列表</h2>${button('list-mode', ui.listOnly ? 'Minimize2' : 'Maximize2', ui.listOnly ? '显示资源概况' : '展开实例列表')}</div><div class="segmented" role="group" aria-label="筛选实例类型">${[
           ['', '全部'],
           ['container', '容器'],
           ['vm', '虚拟机'],
         ]
           .map(
             ([k, name]) =>
               `<button data-act="kind" data-id="${k}" aria-pressed="${ui.kind === k}">${name}</button>`,
           )
           .join('')}</div>`
       : `<h2>${activity ? '操作历史' : environments ? '环境列表' : ui.page === 'vms' ? '虚拟机列表' : '容器列表'}</h2>`
   }
   <div class="filters">
     <label class="search">${icon('Search', 16)}<input type="search" placeholder="${activity ? '搜索操作或任务' : environments ? '搜索环境' : '搜索名称或 IP'}" aria-label="搜索" id="search" value="${esc(ui.search)}"></label>
     ${
       environments
         ? ''
         : `<label class="choose filter">${icon('ListFilter', 16)}<select id="filter" aria-label="筛选${activity ? '来源' : '状态'}">${option('', activity ? '全部来源' : '全部状态', ui.filter)}
       ${filters
         .map(([k, v]) => option(k, v, ui.filter))
         .join('')}</select>${icon('ChevronDown', 14)}</label>`
     }
   </div></div>`
}
function emptyTable() {
  if (ui.search || ui.filter || ui.kind)
    return empty(
      'SearchX',
      '没有找到匹配结果',
      '',
      '<button class="link" data-act="clear">清除筛选</button>',
    )
  if (ui.page === 'activity') return empty('History', '还没有操作记录')
  if (ui.data.error) return empty('Unplug', '暂时无法获取资源', '请检查 Docker 服务是否可用')
  return empty(
    'Boxes',
    '还没有' + (ui.page === 'overview' ? '实例' : pages[ui.page][0]),
    '创建测试环境后，资源将显示在这里。',
    ui.data.user.role === 'viewer'
      ? ''
      : '<button class="link" data-act="create">创建环境</button>',
  )
}

function useCell(m) {
  if (m.state !== 'running' || m.cpu == null) return '—'
  return `<span class="use"><span>${pct(m.cpu)}</span><meter value="${Math.min(100, m.cpu)}" max="100"></meter></span>`
}
export function machineRows() {
  const kind = ui.page === 'vms' ? 'vm' : ui.page === 'containers' ? 'container' : ui.kind
  const list = ui.data.machines.filter(
    (m) =>
      (!ui.filter || status(m) === ui.filter) &&
      (!kind || m.kind === kind) &&
      includes(m.name, m.ip, m.node, m.image, m.role, m.id, env(m.environment)?.name),
  )
  if (!list.length) return emptyTable()
  const footer = pager(list.length)
  const rows = slice(list)
    .map((m) => {
      const e = env(m.environment)
      const muted = e
        ? `<button class="plain ellip" title="${esc(e.name)}" data-act="env" data-id="${e.id}">${esc(e.name)}</button>`
        : `<span class="readonly">${icon('LockKeyhole', 13)}只读</span>`
      return `<tr data-row="machine" data-id="${m.id}"><td><button class="item-name" data-act="machine" data-id="${m.id}">
     ${machineIcon(m)}<span class="truncate"><strong title="${esc(m.name)}">${esc(label(m))}</strong><small>${esc(m.image)}</small></span></button></td>
    <td>${tag(groups[status(m)], status(m))}</td><td>${muted}</td>
    <td class="mono">${esc(m.ip) || '—'}</td>
    <td>${useCell(m)}</td><td class="numeric">${m.state === 'running' && m.memory ? bytes(m.memory) : '—'}</td>
    <td><div class="row-actions"><button class="link" data-act="machine" data-id="${m.id}">详情</button>
      ${m.managed && ui.data.user.role !== 'viewer' ? button('machineMenu', 'Ellipsis', '更多操作 · ' + label(m), `data-id="${m.id}"`) : '<span class="spacer"></span>'}</div></td></tr>`
    })
    .join('')
  return (
    table(
      rows,
      ['实例名称', '状态', '所属环境', 'IP 地址', 'CPU', '内存', '操作'],
      'machine-table',
    ) + footer
  )
}

export function envRows() {
  const list = ui.data.environments.filter((e) =>
    includes(e.id, e.name, e.template, e.owner, e.project, e.node, e.task_id),
  )
  if (!list.length) return emptyTable()
  const footer = pager(list.length)
  const rows = slice(list)
    .map((e) => {
      const vms = e.machines.filter((a) => a.kind === 'vm').length
      const allocated = e.network || e.machines.some((a) => a.id)
      const counts = allocated ? `${e.machines.length - vms} 容器 · ${vms} 虚拟机` : '未分配资源'
      return `<tr data-row="env" data-id="${e.id}"><td><button class="item-name" data-act="env" data-id="${e.id}"><span class="resource-icon layers">${icon('Layers', 18)}</span>
    <span class="truncate"><strong>${esc(e.name)}</strong><small>${e.id}</small></span></button></td>
    <td>${envTag(e)}</td>
    <td><div class="truncate"><strong>${esc(e.project || tplName(e.template))}</strong><small>${esc(e.owner || 'admin')} · ${esc(e.node || 'local')}</small></div></td><td>${counts}</td>
    <td title="创建于 ${date(e.created)}">${leaseStatus(e)}</td>
    <td><div class="row-actions"><button class="link" data-act="env" data-id="${e.id}">详情</button>${ui.data.user.role === 'viewer' ? '' : button('envMenu', 'Ellipsis', '环境操作 · ' + e.name, `data-id="${e.id}"`)}</div></td></tr>`
    })
    .join('')
  return (
    table(rows, ['名称', '状态', '项目与归属', '资源', '租约到期', '操作'], 'environment-table') +
    footer
  )
}

export function eventRows() {
  const list = ui.data.events.filter(
    (e) => (!ui.filter || e.source === ui.filter) && includes(e.name, e.action, e.error, e.source),
  )
  if (!list.length) return emptyTable()
  const footer = pager(list.length)
  return (
    table(
      slice(list)
        .map(
          (e) =>
            `<tr><td>${date(e.at)}</td><td>${esc(e.action)}</td><td>${esc(e.name)}</td><td>${esc(e.source)}</td><td>${e.error ? tag('失败', 'error') : tag('成功', 'running')}${e.error ? `<p class="muted">${esc(e.error)}</p>` : ''}</td></tr>`,
        )
        .join(''),
      ['操作时间', '操作', '操作对象', '来源', '结果'],
      'activity-table',
    ) + footer
  )
}

export function specs(specs) {
  return specs
    .map(
      (
        s,
      ) => `<li>${machineIcon(s)}<div class="truncate"><strong>${esc(s.role)}</strong><small>${esc(s.image)}</small></div>
 <span>${s.cpu} 核 · ${bytes(s.memory * 1048576)}</span></li>`,
    )
    .join('')
}
export function templates() {
  if (!ui.data.templates.length)
    return `<div class="panel">${empty('Boxes', '还没有可用模板', '可以先创建自定义环境。')}</div>`
  return `<div class="template-grid" data-scroll="templates">${ui.data.templates
    .map(
      (t) => `<section class="panel template">
 <div class="line"><h2>${esc(t.name)}</h2><code>${esc(t.id)}</code></div>
 <p class="muted">${esc(t.description)}</p>
 <ul class="specs">${specs(t.machines)}</ul>
 ${
   ui.data.user.role === 'admin'
     ? `<div class="wb-actions">
   <button class="link" data-act="wb-edit" data-id="${esc(t.id)}">编辑</button>
   <button class="link" data-act="wb-copy" data-id="${esc(t.id)}">复制</button>
   <button class="link" data-act="wb-yaml" data-id="${esc(t.id)}">导出 YAML</button>
   ${ui.data.edited_templates?.includes(t.id) ? button('wb-remove-template', 'Trash2', '删除自定义版本', `data-id="${esc(t.id)}"`) : ''}
   </div>`
     : ''
 }
   ${ui.data.user.role === 'viewer' ? '' : `<button class="outline" data-act="create" data-id="${esc(t.id)}">${icon('Plus', 16)}使用模板</button>`}
 </section>`,
    )
    .join('')}</div>`
}

export function mcpPage() {
  const url = new URL('mcp', document.baseURI).href
  const spec = { mcpServers: { devhub: { type: 'http', url } } }
  if (ui.data.auth) spec.mcpServers.devhub.headers = { Authorization: 'Bearer <访问令牌>' }
  return `<div class="mcp-grid"><section class="panel connect" data-scroll="connection">
  <div class="line"><h2>服务连接</h2><span class="readonly">Streamable HTTP</span></div>
  <p class="muted">在智能体中添加远程 MCP 服务，填入以下地址。${ui.data.auth ? '请同时填写访问令牌。' : ''}</p>
  ${ui.data.auth && ui.data.user.role === 'admin' ? '<p class="muted">在<a href="#settings" class="link" data-act="set-access">系统设置 → 访问管理</a>中为每个 Agent 新建独立的项目账号。</p>' : ''}
  <div class="code-row"><code id="endpoint">${esc(url)}</code>${button('copy', 'Copy', '复制地址', 'data-id="endpoint"')}</div>
  <div class="line"><h3>客户端配置示例</h3>${button('copy', 'Copy', '复制配置', 'data-id="example"')}</div>
  <pre id="example">${esc(JSON.stringify(spec, null, 2))}</pre>
  </section><section class="panel connect" data-scroll="instructions"><h2>使用流程</h2>
  ${
    ui.data.user.role === 'viewer'
      ? '<p class="muted">当前账号为只读账号。使用 env_list 查看项目环境，使用 env_status 查看机器状态。</p>'
      : `<ol><li>用 <code>env_templates</code> 选择模板，<code>host_resources</code> 查看可用资源。需要虚拟机时，用 <code>vm_images</code> 确认目标节点已具备基盘。</li>
  <li>用 <code>env_acquire</code> 申请环境。传入 <code>task_id</code> 后，同一账号在同一项目中重试可以找回原环境。</li>
   <li>使用 <code>env_wait</code> 等待就绪，调用 <code>env_status</code> 查看机器状态。就绪后用环境 ID 和角色名指定目标，例如 <code>env-123/server</code>。</li>
   <li>用 <code>workspace_sync</code> 同步小文件。传输整个项目可在开发机运行 <code>devhubctl sync 环境ID/server . /workspace</code>。</li>
   <li>用 <code>exec</code> 运行命令，借助 <code>window</code> 和 <code>ui</code> 操作 Windows 桌面。长任务用 <code>env_renew</code> 续租。</li>
   <li>用 <code>artifact_collect</code> 打包结果并下载。需要保留现场时用 <code>env_stop</code> 停机，确认不再需要时用 <code>env_release</code> 释放环境。</li></ol>`
  }
 </section></div>`
}
