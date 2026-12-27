import {
  ui,
  actions,
  groups,
  label,
  status,
  tag,
  envTag,
  leaseStatus,
  env,
  machine,
  bytes,
  esc,
  pct,
  date,
  icon,
  button,
  empty,
  machineIcon,
  tplName,
  specs,
} from './view.js'
import { api, toast, operations, refresh } from './app.js'
import { spark, leaseFields } from './workbench.js'

const $ = (id) => document.getElementById(id)
const drawer = $('drawer'),
  dialog = $('dialog')
let previewURL
function pairs(items) {
  return `<dl>${Object.entries(items)
    .map(([title, value]) => `<dt>${title}</dt><dd>${esc(value) || '—'}</dd>`)
    .join('')}</dl>`
}
function hostInfo() {
  const h = ui.data.host
  return `<h3>主机信息</h3>${pairs({
    主机名称: h.name,
    操作系统: h.platform,
    'Docker 版本': h.version,
    硬件虚拟化: h.version ? (h.kvm ? '检测到 KVM' : '未检测到 KVM') : '',
    资源状态: ui.data.nodes[0].error ? '未连接' : '已连接',
  })}<h3>资源使用</h3>${pairs({
    CPU: h.cores ? `${pct(h.cpu)} · ${h.cores} 核` : '—',
    物理内存: h.total ? bytes(h.memory) + ' / ' + bytes(h.total) : '—',
    数据磁盘: h.capacity ? bytes(h.disk) + ' / ' + bytes(h.capacity) : '—',
  })}`
}
function envInfo(e) {
  return `${envTag(e)}${e.problem ? `<p class="alert">${esc(e.problem)}</p>` : ''}
 ${e.queue_reason ? `<p class="capacity-note">${esc(e.queue_reason)}</p>` : ''}
 <h3>环境信息</h3>${pairs({ '环境 ID': e.id, 项目: e.project, 任务标识: e.task_id, 所属账号: e.owner || 'admin', 宿主机: e.node, 租约到期: leaseStatus(e), 最近活动: e.last_active ? date(e.last_active) : '', 来源模板: tplName(e.template), 创建时间: date(e.created), 网络: e.network ? 'devhub-' + e.id : '' })}
 <div class="line"><h3>${e.network ? '机器' : '申请配置'}（${e.machines.length}）</h3></div>
 <div class="node-list">${e.machines
   .map((a) => {
     const m = machine(a.id)
     return `<button ${m ? `data-act="machine" data-id="${m.id}"` : 'disabled'}>${machineIcon(a)}<span class="truncate"><strong>${esc(a.role)}</strong><small>${esc(a.image)}</small></span>${m ? tag(groups[status(m)], status(m)) : tag(e.phase === 'creating' ? '创建中' : a.id ? '未连接' : '未分配', 'stopped')}${icon('ChevronRight', 15)}</button>`
   })
   .join('')}</div>
 <div class="bulk">${operations('env', e.id)}</div>`
}

function machineInfo(m) {
  const e = env(m.environment),
    info = {
      类型: m.kind === 'vm' ? '虚拟机' : 'Docker 容器',
      实例名称: m.name,
      宿主机: m.node,
      镜像: m.image,
      '实例 ID': m.id,
      创建时间: date(m.created),
      [m.kind === 'vm' ? '承载容器 IP' : 'IP 地址']: m.ip,
      网络: m.network,
      端口: m.ports?.join('，') || '未发布',
    }
  if (e) info['机器标识'] = e.id + '/' + m.role
  if (m.worker)
    info['Worker'] =
      m.state === 'running'
        ? { healthy: '已连接', unhealthy: '未就绪', starting: '正在连接' }[m.health] || '等待检测'
        : '未连接'
  const active = m.state === 'running'
  return `<div class="line">${tag(groups[status(m)], status(m))}
 ${e ? `<button class="link" data-act="env" data-id="${e.id}">${esc(e.name)} ${icon('ChevronRight', 14)}</button>` : '<span class="readonly">外部容器 · 只读</span>'}</div>
 <div class="readings"><div>CPU 使用率<strong>${active ? pct(m.cpu) : '—'}</strong></div><div>内存用量<strong>${active && m.memory ? bytes(m.memory) : '—'}</strong></div></div>
 ${pairs(info)}
 <h3>资源与流量</h3>${spark(m.history)}
 ${pairs({ 'CPU 配额': m.cores ? m.cores + ' 核' : '—', 内存上限: m.limit ? bytes(m.limit) : '—', 网络接收: active ? bytes(m.rx) : '—', 网络发送: active ? bytes(m.tx) : '—' })}
 ${m.managed && ui.data.user.role !== 'viewer' ? `<div class="bulk">${operations('machine', m.id)}${ui.data.demo ? '' : `<button data-act="wb-usage" data-id="${m.id}">${icon('HardDrive', 16)}统计用量</button>`}</div>` : ''}
 ${
   m.worker && active && !ui.data.demo && ui.data.user.role !== 'viewer'
     ? `<div class="bulk files">
   ${m.kind === 'vm' ? `<button data-act="wb-console" data-id="${m.id}">${icon('Monitor', 16)}进入桌面</button>` : ''}
   <button data-act="wb-shell" data-id="${m.id}">${icon('Terminal', 16)}命令行</button>
   <button data-act="wb-files" data-id="${m.id}">${icon('FolderOpen', 16)}文件管理</button>
   <button data-act="wb-version" data-id="${m.id}">${icon('Info', 16)}Worker 版本</button>
   <button data-act="transfer" data-op="upload" data-id="${m.id}">${icon('Upload', 16)}上传文件</button>
  <button data-act="transfer" data-op="download" data-id="${m.id}">${icon('Download', 16)}下载文件</button></div>`
     : ''
 }
 ${m.managed && m.kind === 'vm' && m.state === 'exited' && m.node === 'local' && ui.data.user.role === 'admin' && !ui.data.demo ? `<div class="bulk files"><button data-act="wb-export" data-id="${m.id}">${icon('HardDrive', 16)}另存为基盘</button></div>` : ''}`
}

export function closeDetail() {
  drawer.close()
  ui.detail = null
}
export async function showDetail(detail, trigger = true) {
  const { type, id } = detail
  const m = type === 'machine' ? machine(id) : null,
    e = type === 'env' ? env(id) : null
  if (!m && !e && type !== 'host') {
    closeDetail()
    return
  }
  ui.detail = detail
  const tabs = [
    ['info', '概览'],
    ['logs', '运行日志'],
  ]
  if (m?.os === 'windows' && m.worker && !ui.data.demo) tabs.push(['screen', '桌面截图'])
  const title = m ? label(m) : e?.name || '主机详情'
  const scroll = drawer.querySelector('.drawer-body')?.scrollTop || 0
  drawer.innerHTML = `<div class="dialog-top">
  <h2 id="drawer-title">${m ? machineIcon(m) : icon(e ? 'Layers' : 'Server', 20)}${esc(title)}</h2>
  ${button('closeDrawer', 'X', '关闭详情')}</div>
  ${m?.managed && ui.data.user.role !== 'viewer' ? `<div class="tabs">${tabs.map(([k, v]) => `<button class="${ui.tab === k ? 'active' : ''}" data-act="tab" data-id="${k}">${v}</button>`).join('')}</div>` : ''}
  <div class="drawer-body">${ui.tab === 'info' ? (m ? machineInfo(m) : e ? envInfo(e) : hostInfo()) : '<p class="muted">加载中…</p>'}</div>`
  if (!drawer.open) drawer.showModal()
  const body = drawer.querySelector('.drawer-body')
  if (!trigger) body.scrollTop = scroll
  if (!m || ui.tab === 'info') return
  try {
    if (ui.tab === 'logs') {
      const { logs } = await api('machines/' + m.id + '/logs')
      body.innerHTML = `<div class="line"><small>最近 200 行</small>${button('tab', 'RefreshCw', '刷新日志', 'data-id="logs"')}</div><pre class="logs">${esc(logs) || '暂无日志'}</pre>`
    } else {
      body.innerHTML = `<div class="line"><small>Windows 主屏幕</small>${button('screenshot', 'RefreshCw', '重新截图', `data-id="${m.id}"`)}</div><div id="shot"></div>`
      await downloadShot(m.id)
    }
  } catch (err) {
    body.innerHTML = `<p class="alert">${esc(err.message)}</p><button class="link" data-act="tab" data-id="${ui.tab}">重试</button>`
  }
}
export async function downloadShot(id) {
  const blob = await api('machines/' + id + '/screenshot', { binary: true })
  if (previewURL) URL.revokeObjectURL(previewURL)
  previewURL = URL.createObjectURL(blob)
  if ($('shot'))
    $('shot').innerHTML =
      `<a href="${previewURL}" target="_blank" rel="noopener"><img alt="桌面截图" src="${previewURL}"></a>`
}

export function formDialog(title, body, submit, formID, destructive = false) {
  dialog.innerHTML = `<form id="${formID}">
 <div class="dialog-top"><h2 id="dialog-title">${esc(title)}</h2>${button('dismiss', 'X', '关闭')}</div>
 <div class="form-body">${body}<div class="form-error" role="alert"></div></div>
 <div class="dialog-footer"><button type="button" class="outline" data-act="dismiss">取消</button>
 <button class="${destructive ? 'destructive' : 'primary'}" type="submit">${submit}</button></div>
 </form>`
  if (!dialog.open) dialog.showModal()
}
export function openTransfer(id, op) {
  const up = op === 'upload'
  formDialog(
    up ? '上传文件' : '下载文件',
    `<input type="hidden" name="resource" value="${id}"><input type="hidden" name="op" value="${op}">
 ${up ? '<label>本地文件<input type="file" name="file" required></label>' : ''}
 <label>目标机器上的文件路径<input required name="path" placeholder="${machine(id).os === 'windows' ? 'C:\\App\\client.exe' : '/workspace/server'}"></label>
 ${up ? '<p class="muted">上传会覆盖目标位置的同名文件。</p>' : ''}`,
    up ? '上传' : '下载',
    'transfer-form',
  )
}
export async function runTransfer(form) {
  const inputs = new FormData(form),
    path = inputs.get('path')
  const url = 'machines/' + inputs.get('resource') + '/file?path=' + encodeURIComponent(path)
  if (inputs.get('op') === 'upload') {
    await api(url, { method: 'PUT', body: inputs.get('file') })
    toast('文件已上传')
  } else {
    const blob = await api(url, { binary: true }),
      a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = path.split(/[\\/]/).at(-1)
    a.click()
    setTimeout(() => URL.revokeObjectURL(a.href), 1000)
  }
  dialog.close()
}

function disksOn(node) {
  return node.name === 'local' ? ui.data.images.disks : node.disks || []
}

let draftIndex = 0
function machineForm(kind = 'container', role = 'server', disk = 'windows.qcow2') {
  const vm = kind === 'vm'
  const i = draftIndex++
  return `<fieldset class="draft">
  <div class="line"><strong>${icon(vm ? 'Monitor' : 'Container', 17)}机器配置</strong>${button('dropSpec', 'Trash2', '移除配置')}</div>
  <div class="pair"><label>角色名<input name="role${i}" required value="${esc(role)}" placeholder="例 server" maxlength="40" pattern="[a-z][a-z0-9\\-]*" title="以小写字母开头，可使用小写字母、数字和连字符"></label>
  <label>类型<select data-type name="kind${i}"><option value="container" ${vm ? '' : 'selected'}>容器</option><option value="vm" ${vm ? 'selected' : ''}>虚拟机</option></select></label></div>
  <label>${vm ? '磁盘镜像文件' : 'Docker 镜像'}<input name="image${i}" required value="${vm ? esc(disk) : 'ubuntu:24.04'}" ${vm ? 'list="disks' + i + '"' : ''}></label>
  ${vm ? `<datalist id="disks${i}">${[...new Set(ui.data.nodes.flatMap(disksOn).map((d) => d.name))].map((name) => `<option value="${esc(name)}"></option>`).join('')}</datalist>` : ''}
  ${
    vm
      ? `<div class="pair"><label>系统<select name="os"><option value="windows">Windows</option><option value="linux">Linux</option></select></label>
   <label>固件<select name="firmware"><option value="uefi">UEFI</option><option value="bios">BIOS</option></select></label></div>
   <label>允许同环境访问的 TCP 端口（可选）<input name="ports" placeholder="例如 9001, 9002"></label>`
      : `<label>启动方式<select name="boot"><option value="worker">开发容器 · 启用 Worker</option><option value="native">使用镜像默认命令</option></select></label>`
  }
  <div class="pair"><label>CPU 核心数<input type="number" min="1" name="cpu" required value="${vm ? 4 : 2}"></label>
  <label>内存 (MiB)<input type="number" min="64" name="memory" required value="${vm ? 8192 : 2048}"></label></div>
 <details class="draft-more"><summary>启动配置与端口</summary>
 ${vm ? '' : `<label>环境变量（每行一个）<textarea name="env" rows="2" placeholder="APP_ENV=test"></textarea></label>`}
 <label>初始化脚本<textarea name="init" rows="3" placeholder="首次启动时在 Worker 中执行"></textarea></label>
 <label>应用就绪检测<input name="ready" placeholder="127.0.0.1:9000"></label>
 <label>映射到宿主机的 TCP 端口<input name="publish" placeholder="例如 9000, 9001"></label>
 <p class="muted">只在宿主机 127.0.0.1 分配随机端口。虚拟机还需先允许同环境访问这些端口。</p>
 </details>
 </fieldset>`
}
function showTemplate() {
  const selected = $('template').value
  const t = ui.data.templates.find((item) => item.id === selected)
  $('machines').innerHTML = t
    ? `<p class="muted">${esc(t.description)}</p><ul class="specs">${specs(t.machines)}</ul>`
    : `<div id="custom">${machineForm()}</div><button type="button" class="outline" data-act="addSpec">${icon('Plus', 15)}添加机器</button>`
  checkDisks($('create-form'), t?.machines)
}

function checkDisks(form, machines) {
  form.querySelector('#missing-disk')?.remove()
  const selected = form.elements.node?.value || env(form.elements.environment?.value)?.node
  const template = ui.data.templates.find((t) => t.id === form.elements.template?.value)
  const planned = machines || template?.machines || [...form.querySelectorAll('.draft')].map(readDraft)
  const required = planned.filter((m) => m.kind === 'vm' && m.image)
  const candidates = ui.data.nodes.filter((n) => !selected || n.name === selected)
  const unavailable =
    !ui.data.demo &&
    required.length &&
    !candidates.some((n) => required.every((m) => disksOn(n).some((d) => d.name === m.image)))
  form.querySelector('[type=submit]').disabled = !!unavailable
  if (!unavailable) return

  const missing = required.find(
    (m) => !candidates.some((n) => disksOn(n).some((d) => d.name === m.image)),
  )
  const local = !selected || selected === 'local'
  const active = local && missing && ui.data.images.jobs.some((j) => j.name === missing.image)
  const automatic =
    ui.data.user.role === 'admin' &&
    local &&
    !active &&
    missing?.os === 'windows' &&
    missing.firmware !== 'bios' &&
    !ui.data.nodes[0].error
  const link = automatic
    ? `<button type="button" class="link" data-act="imgPrepare" data-id="${esc(missing.image)}">制作基盘</button>`
    : '<button type="button" class="link" data-act="images">查看镜像中心</button>'
  const message = !missing
    ? '没有一台宿主机同时具备所需的全部基盘'
    : active
      ? '基盘尚未就绪 ' + missing.image
      : selected
        ? selected + ' 缺少基盘 ' + missing.image
        : '请先准备基盘 ' + missing.image
  form
    .querySelector('.form-error')
    .insertAdjacentHTML(
      'beforebegin',
      `<div class="image-note" id="missing-disk">${icon('Info', 17)}<span>${esc(message)}。</span>${link}</div>`,
    )
}

export function changeDraft(el) {
  if (el.id === 'template') return showTemplate()
  if (el.name === 'node' && el.form?.id === 'create-form') return checkDisks(el.form)
  const form = el.form
  if (el.hasAttribute('data-type')) {
    const panel = el.closest('fieldset')
    const role = panel.querySelector('[name^=role]').value
    panel.outerHTML = machineForm(el.value, role)
    checkDisks(form)
  } else if (el.matches('.draft input[list], .draft [name=os], .draft [name=firmware]')) {
    checkDisks(form)
  }
}
export function createForm(template, environment, disk, node) {
  draftIndex = 0
  if (environment) {
    formDialog(
      '添加机器',
      `<input type="hidden" name="environment" value="${environment}">${machineForm('container', '')}`,
      '添加机器',
      'add-form',
    )
  } else {
    formDialog(
      '创建环境',
      `<label>任务名称<input name="name" autofocus required placeholder="例如，支付接口联调"></label>
  <label>环境模板<select id="template" name="template">
   ${ui.data.templates
     .toSorted((a, b) => Number(b.id === 'linux') - Number(a.id === 'linux'))
     .map(
       (t) =>
         `<option value="${esc(t.id)}" ${t.id === template ? 'selected' : ''}>${esc(t.name)}</option>`,
     )
     .join('')}
   <option value="">自定义配置</option></select></label><div id="machines"></div>
 <div class="pair"><label>项目<input name="project" value="${esc(ui.data.user.project)}" ${ui.data.user.role !== 'admin' ? 'readonly' : ''} placeholder="可选"></label>
 <label>任务标识<input name="task_id" placeholder="可选，同一标识复用环境"></label></div>
 <label>宿主机<select name="node"><option value="">自动选择</option>${ui.data.nodes.map((n) => `<option value="${esc(n.name)}">${esc(n.name)} · ${n.error ? '离线' : '可分配 ' + bytes(n.available_mib * 1048576)}</option>`).join('')}</select></label>
 ${leaseFields()}`,
      '创建环境',
      'create-form',
    )
    if (disk) $('template').value = ''
    if (node) $('create-form').elements.node.value = node
    showTemplate()
    if (disk) {
      $('custom').insertAdjacentHTML('beforeend', machineForm('vm', 'client', disk))
      const spec =
        ui.data.nodes
          .filter((n) => !node || n.name === node)
          .flatMap(disksOn)
          .find((d) => d.name === disk && d.os) ||
        [...ui.data.environments, ...ui.data.templates]
          .flatMap((t) => t.machines)
          .find((m) => m.kind === 'vm' && m.image === disk)
      if (spec?.os) $('custom').querySelector('[name=os]').value = spec.os
      if (spec?.firmware) $('custom').querySelector('[name=firmware]').value = spec.firmware
      checkDisks($('create-form'))
    }
  }
}
function readDraft(fieldset) {
  const val = (prefix) => fieldset.querySelector(`[name^="${prefix}"]`)?.value
  const ports = val('ports')?.trim()
  const publish = val('publish')?.trim()
  const vars = val('env')
    ?.split(/\r?\n/)
    .filter((s) => s.trim())
    .map((s) => {
      const i = s.indexOf('=')
      return i > 0 ? [s.slice(0, i).trim(), s.slice(i + 1)] : ['', s]
    })
  return {
    role: val('role').trim(),
    kind: val('kind'),
    image: val('image').trim(),
    env: vars?.length ? Object.fromEntries(vars) : undefined,
    ready: val('ready')?.trim() || undefined,
    init: val('init')?.trim() || undefined,
    publish: publish ? publish.split(/[,，\s]+/).map(Number) : undefined,
    cpu: +val('cpu'),
    memory: +val('memory'),
    native: val('boot') === 'native',
    os: val('os'),
    firmware: val('firmware'),
    ports: ports ? ports.split(/[,，\s]+/).map(Number) : undefined,
  }
}

async function operate(id, op) {
  const envOp = !!env(id)
  await api((envOp ? 'environments/' : 'machines/') + id + '/' + op, { method: 'POST' })
  closeDetail()
  dialog.close()
  toast('已提交' + actions[op][0] + '操作')
  await refresh()
}

export async function panelAction(t, action) {
  const { op, id } = t.dataset
  if (action === 'addSpec') {
    $('custom').insertAdjacentHTML('beforeend', machineForm('container', ''))
    $('custom').lastElementChild.querySelector('input').focus()
  } else if (action === 'dropSpec') {
    const form = t.form
    t.closest('fieldset').remove()
    checkDisks(form)
  } else if (action === 'operate') {
    if (!['reset', 'release', 'delete'].includes(op)) return operate(id, op)
    const e = env(id),
      m = machine(id)
    const message = {
      release: '将删除环境内的所有机器、独立网络和测试数据。',
      reset: '将清除环境内的测试数据，并按当前配置重新创建所有机器。',
      delete: '将删除这台机器及其测试数据，环境内其他机器继续保留。',
    }[op]
    const title = actions[op][0]
    formDialog(
      '确认' + title + '？',
      `<input type="hidden" name="target" value="${id}"><input type="hidden" name="action" value="${op}">
   <div class="target">${icon(e ? 'Layers' : 'Box')}<strong>${esc(e ? e.name : label(m))}</strong></div>
   <p>${message}此操作无法撤销。</p>
   ${e ? `<ul class="specs">${specs(e.machines)}</ul>` : ''}`,
      title,
      'confirm-form',
      true,
    )
  }
}

export async function submitForm(form) {
  const fields = new FormData(form)
  if (form.id === 'confirm-form') return operate(fields.get('target'), fields.get('action'))
  const list = [...form.querySelectorAll('.draft')].map(readDraft)
  if (form.id === 'create-form') {
    const name = fields.get('name').trim(),
      template = fields.get('template')
    const json = template ? { name, template } : { name, machines: list }
    Object.assign(json, {
      project: fields.get('project'),
      task_id: fields.get('task_id'),
      node: fields.get('node'),
      lease_minutes: +fields.get('minutes'),
      pinned: fields.has('pinned'),
    })
    const created = await api('environments', { method: 'POST', json })
    form.dataset.result =
      created.phase === 'queued'
        ? '已加入资源队列'
        : created.phase === 'creating'
          ? '正在创建环境'
          : '已找到原任务环境'
  } else if (form.id === 'add-form') {
    await api('environments/' + fields.get('environment') + '/add', { method: 'POST', json: list[0] })
  }
  closeDetail()
  dialog.close()
  if (ui.page !== 'environments') location.hash = 'environments'
  else {
    ui.search = ''
    ui.pageNo = 1
    $('search').value = ''
  }
  toast(form.dataset.result || '正在添加机器')
  await refresh()
}
