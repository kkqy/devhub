import {
  ui,
  env,
  machine,
  label,
  esc,
  icon,
  button,
  bytes,
  pct,
  date,
  ago,
  empty,
  tag,
  specs,
} from './view.js'
import { api, toast, refresh } from './app.js'
import { formDialog, closeDetail } from './panels.js'
import { openConsole } from './console.js'

const $ = (id) => document.getElementById(id)
const inputID = (id) => `<input type="hidden" name="resource" value="${esc(id)}">`
const size = (mib) => bytes(mib * 1048576)
const leaseTime = (minutes) =>
  minutes === 0 ? '不限时' : minutes % 60 === 0 ? minutes / 60 + ' 小时' : minutes + ' 分钟'
export function leaseFields(e) {
  const minutes = e?.lease_minutes ?? ui.data.default_lease_minutes
  return `<div class="pair lease"><label>租约时长（分钟）<input name="minutes" type="number" min="1" max="525600" value="${minutes || ''}" placeholder="默认${leaseTime(minutes)}" ${e?.pinned ? 'disabled' : ''}></label>
    <label class="check"><input type="checkbox" name="pinned" ${e?.pinned ? 'checked' : ''}>固定环境</label></div>
    <p class="muted">${e ? '续租从现在开始计算。' : '资源不足时自动排队，分配后开始计时。'}到期只停机，数据保留。固定环境不会自动停止。</p>`
}

export function spark(history) {
  if (!history || history.length < 2) return ''
  const points = history.slice(-720)
  const line = (key, color) => {
    const xy = points
      .map(
        (p, i) =>
          `${((i * 450) / (points.length - 1)).toFixed(1)},${(80 - (76 * Math.min(100, Math.max(0, p[key] || 0))) / 100).toFixed(1)}`,
      )
      .join(' ')
    return `<polyline vector-effect="non-scaling-stroke" points="${xy}" stroke="var(--${color})" stroke-width="2" fill="none" stroke-linejoin="round"/>`
  }
  return `<div class="wb-chart">
    <svg role="img" aria-label="CPU 和内存用量趋势" viewBox="0 0 450 82" preserveAspectRatio="none">
       <path d="M0,4H450M0,42H450M0,80H450" stroke="var(--line)" stroke-dasharray="4 4" fill="none"/>
       ${line('memory', 'teal')}${line('cpu', 'blue')}</svg>
    <div class="line"><small>${ago(points[0].at)}</small><small><i class="wb-cpu"></i>CPU <i class="wb-mem"></i>内存</small><small>现在</small></div>
  </div>`
}
export function fleet() {
  const d = ui.data
  const queued = d.environments.filter((e) => e.phase === 'queued')
  const builds = d.images.jobs.filter((j) => j.stage === 'waiting')
  const warnings = [...(d.alerts || []), ...(d.orphans || []).map((v) => '未认领资源 · ' + v)]
  const pending = (name, reason, time, action, id) => `<div class="wb-line">
    <span class="resource-icon layers">${icon('Clock', 18)}</span>
    <div><strong>${esc(name)}</strong><p class="muted">${esc(reason)}</p></div>
    <small>${ago(time)}</small>
    <button class="link" data-act="${action}" data-id="${esc(id)}">详情</button>
   </div>`
  return `<div class="fleet">
    ${
      warnings.length
        ? `<div class="capacity-note">${icon('AlertTriangle', 18)}
      <div>${warnings.map((v) => `<p>${esc(v)}</p>`).join('')}</div></div>`
        : ''
    }
    <div class="fleet-grid">${d.nodes
      .map((n) => {
        const host = n.host
        const resources = [
          [
            '物理内存',
            bytes(host.memory) + ' / ' + bytes(host.total),
            host.total ? (100 * host.memory) / host.total : 0,
          ],
          ['CPU', pct(host.cpu), host.cpu || 0],
          [
            '数据磁盘',
            bytes(host.disk) + ' / ' + bytes(host.capacity),
            host.capacity ? (100 * host.disk) / host.capacity : 0,
          ],
        ]
        return `<section class="panel node-card">
          <div class="line"><div class="node-label"><span class="resource-icon">${icon('Server')}</span><div><h2>${esc(n.name)}</h2><small>${esc(host.name || '等待采样')} · ${host.cores || '—'} 核 · ${n.accel === 'tcg' ? '软件模拟' : host.kvm ? 'KVM' : '未检测到 KVM'}</small></div></div>
          <div class="node-tools">${tag(n.error ? '离线' : '在线', n.error ? 'error' : 'running')}
          ${d.user.role === 'admin' ? `<button class="outline" data-act="wb-settings" data-id="${esc(n.name)}">${icon('SlidersHorizontal', 16)}调度设置</button>` : ''}</div></div>
          <div class="node-numbers">
          <div><small>可分配内存</small><strong>${n.error ? '—' : size(n.available_mib)}</strong></div>
          <div><small>虚拟机配额</small><strong>${n.vms}<small> / ${n.max_vms} 台</small></strong></div>
          <div><small>等待分配</small><strong>${n.queued}<small> 项</small></strong></div></div>
          <div class="node-policy muted"><span>已分配 ${size(n.allocated_mib)}</span><span>系统预留 ${size(n.reserve_mib)}</span><span>内存压力 ${(host.memory_pressure || 0).toFixed(2)}% / 阈值 ${n.pressure_percent}%</span></div>
          ${spark(n.history)}
          ${resources.map(([name, value, p]) => `<div class="resource-meter"><span>${name}</span><meter value="${Math.min(100, p)}" max="100"></meter><span>${value}</span></div>`).join('')}
          <div class="line"><small>Docker ${esc(host.version || '—')}</small><small>${n.updated ? '更新于 ' + date(n.updated) : '等待首次连接'}</small></div>
        </section>`
      })
      .join('')}</div>
    <section class="panel wb-list"><div class="line"><h2>资源队列</h2><small>新环境默认租期 · ${leaseTime(d.default_lease_minutes)}</small></div>
      ${
        queued.length + builds.length
          ? [
              ...queued.map((e) => [e.created, pending(e.name, e.queue_reason, e.created, 'env', e.id)]),
              ...builds.map((j) => [j.created, pending(j.name, j.problem, j.created, 'images', '')]),
            ]
              .sort((a, b) => Date.parse(a[0]) - Date.parse(b[0]))
              .map((x) => x[1])
              .join('')
          : `<div class="queue-empty">${icon('CheckCircle2', 18)}目前没有等待分配的任务</div>`
      }
    </section>
  </div>`
}
export function snapshotsPage() {
  const list = ui.data.snapshots
  if (!list.length)
    return `<section class="panel">${empty('FileClock', '还没有环境快照', '先停止整套环境，在环境详情中选择「保存快照」。', '<button class="link" data-act="environments">查看环境</button>')}</section>`
  return `<div class="template-grid">${list
    .map((s) => {
      const parents = ui.data.environments.filter((e) => e.snapshot === s.id || e.restoring === s.id)
      const ok = s.stage === 'ready',
        busy = s.stage === 'saving'
      return `<section class="panel template">
     <div class="line"><h2>${esc(s.name)}</h2>${tag(ok ? '可用' : busy ? '保存中' : '保存失败', ok ? 'running' : busy ? 'starting' : 'error')}</div>
     <small>${esc(s.project || s.owner)} · ${esc(s.node)} · ${date(s.created)}</small>
     <p class="muted">来源环境 · ${esc(env(s.environment)?.name || s.environment)}</p>
     <ul class="specs">${specs(s.machines)}</ul>
     ${s.problem ? `<p class="alert">${esc(s.problem)}</p>` : ''}
     ${parents.length ? `<small>使用中 · ${parents.map((e) => esc(e.name)).join('、')}</small>` : ''}
     ${
       ui.data.user.role === 'viewer'
         ? ''
         : `<div class="wb-actions">
       ${
         ok
           ? `<button class="link" data-act="wb-clone" data-id="${s.id}">${icon('Copy', 15)}创建副本</button>
       ${env(s.environment) ? `<button class="link" data-act="wb-restore" data-id="${s.id}">恢复原环境</button>` : ''}`
           : ''
       }
       ${button('wb-remove', 'Trash2', parents.length ? '正在使用，暂不能删除' : '删除快照', `data-id="${s.id}" ${busy || parents.length ? 'disabled' : ''}`)}
     </div>`
     }
    </section>`
    })
    .join('')}</div>`
}
const download = (blob, name) => {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(blob)
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 1000)
}
function browseFiles(id, path) {
  formDialog(
    '文件管理 · ' + label(machine(id)),
    inputID(id) +
      `<label>目录<input name="path" value="${esc(path)}" required></label><div class="file-list" id="file-list">正在读取…</div>
      <div class="line"><button type="button" class="link" disabled data-act="wb-mkdir" data-id="${id}">${icon('Plus', 16)}新建目录</button>
      <button type="button" class="link" disabled data-act="wb-zip" data-id="${id}">${icon('Download', 16)}下载此目录 ZIP</button></div>`,
    '打开目录',
    'wb-files',
  )
  return showFiles(id, path).catch((err) => {
    if ($('file-list')) $('file-list').textContent = err.message
  })
}
async function showFiles(id, path) {
  const form = $('wb-files')
  const result = await api(`machines/${id}/invoke/file_list`, { method: 'POST', json: { path } })
  if (!form?.isConnected) return
  form.elements.path.value = path
  form.dataset.directory = path
  for (const button of form.querySelectorAll('[data-act=wb-mkdir],[data-act=wb-zip]'))
    button.disabled = false
  form.querySelector('.form-error').textContent = ''
  const slash = machine(id).os === 'windows' ? '\\' : '/'
  const base = path.replace(/[/\\]+$/, '')
  const parent = base.slice(0, base.lastIndexOf(slash) + 1) || slash
  const row = (
    name,
    p,
    folder,
    size = '',
  ) => `<button type="button" class="file-row" data-act="${folder ? 'wb-open' : 'wb-download'}" data-id="${id}" data-path="${esc(p)}">
     ${icon(folder ? 'Folder' : 'File', 16)}<span>${esc(name)}</span><small>${size}</small>${icon(folder ? 'ChevronRight' : 'Download', 15)}</button>`
  $('file-list').innerHTML =
    (base.includes(slash) ? row('上级目录', parent, true) : '') +
      result.entries
        .map((e) => {
          const file = base + slash + e.path
          const attrs = `data-id="${id}" data-path="${esc(file)}"`
          return `<div class="file-entry">${row(e.path, file, e.directory, e.directory ? '' : bytes(e.size || 0))}
          <button type="button" class="link" data-act="wb-move" ${attrs} aria-label="移动或改名 · ${esc(e.path)}">移动</button>
          ${button('wb-delete-file', 'Trash2', '删除 · ' + e.path, attrs)}</div>`
        })
        .join('') || '<p class="muted">目录为空</p>'
}
async function schedulingForm(id) {
  const { defaults, overrides } = await api(`nodes/${encodeURIComponent(id)}/settings`)
  const field = (name, title, unit, hint, min = 0, max = 2147483647) => {
    const value = overrides[name] ?? defaults[name]
    return `<div class="policy-field">
      <label for="set-${name}">${title}</label>
      <div class="policy-value"><input id="set-${name}" name="${name}" type="number" required min="${min}" max="${max}"
        step="${name === 'pressure_percent' ? 'any' : 1}" value="${value}" data-base="${defaults[name]}"
        aria-describedby="unit-${name} hint-${name}" ${name === 'reserve_mib' ? 'autofocus' : ''}><span id="unit-${name}">${unit}</span></div>
      <div class="policy-info">
        <small id="hint-${name}">${hint}</small>
        <button type="button" class="link" title="默认值为 ${defaults[name]} ${unit}" aria-label="恢复${title}默认值">恢复默认</button>
      </div>
    </div>`
  }
  formDialog(
    '调度设置',
    inputID(id) +
      `
     <h3>${icon('Server', 17)}${esc(id)}</h3>
     ${field('reserve_mib', '系统预留内存', 'MiB', '<span id="reserve-hint"></span>')}
     ${field('max_vms', '并发虚拟机上限', '台', '含基盘制作机。设为 0 时暂停分配虚拟机。')}
     ${field('pressure_percent', '内存压力阈值', '%', '最近 10 秒因内存不足而停顿的时间占比达到阈值时，暂停新增分配。', 0.01, 100)}
     <h3>${icon('Clock', 17)}所有宿主机</h3>
     ${field('default_lease_minutes', '新环境默认租期', '分钟', '<span id="lease-hint"></span>', 0, 525600)}
     <p class="muted">${ui.data.demo ? '演示设置仅本次运行有效。' : ''}保存后立即生效，运行中的机器和已有租约保持不变。</p>`,
    '保存设置',
    'wb-settings',
  )
  const form = $('wb-settings')
  const submit = form.querySelector('[type=submit]')
  for (const input of form.querySelectorAll('input[type=number]')) {
    const reset = input.closest('.policy-field').querySelector('button')
    const base = defaults[input.name]
    const custom = Object.hasOwn(overrides, input.name)
    const update = (restore = false) => {
      const value = input.valueAsNumber
      const changed = value !== Number(input.defaultValue) || (restore && custom)
      input.toggleAttribute('data-changed', changed)
      reset.hidden = value === base && (!custom || changed)
      submit.disabled = !form.querySelector('[data-changed]')
      if (input.name === 'reserve_mib')
        $('reserve-hint').textContent = !input.validity.valid
          ? '请填写非负整数。'
          : value
            ? `为系统和其他程序保留 ${size(value)}。`
            : '不额外预留系统内存。'
      if (input.name === 'default_lease_minutes')
        $('lease-hint').textContent = !input.validity.valid
          ? '请填写 0 到 525600 之间的整数。'
          : value
            ? `分配后计时 ${leaseTime(value)}，设为 0 时不限时。`
            : '新环境默认不限时。'
    }
    reset.onclick = () => {
      input.value = base
      input.focus()
      update(true)
    }
    input.oninput = () => update()
    update()
  }
}

function report(title, html) {
  const dialog = $('dialog')
  dialog.innerHTML = `<div class="dialog-top"><h2 id="dialog-title">${esc(title)}</h2>${button('dismiss', 'X', '关闭')}</div>
     <div class="form-body">${html}</div>`
  if (!dialog.open) dialog.showModal()
}
export async function workAction(action, el) {
  const { id, path } = el.dataset
  const snap = ui.data.snapshots.find((s) => s.id === id)
  const e = env(id),
    m = machine(id)
  const target = `<div class="target">${icon('Layers', 18)}<strong>${esc(e?.name || snap?.name || id)}</strong></div>`
  const invoke = (op, json = {}) => api(`machines/${id}/invoke/${op}`, { method: 'POST', json })
  switch (action) {
    case 'settings':
      return schedulingForm(id)
    case 'lease':
      return formDialog('管理租约', inputID(id) + target + leaseFields(e), '更新租约', 'wb-lease')
    case 'ready': {
      const result = await api(`environments/${id}/ready?desktop=true`)
      const msg = result.ready ? '全部机器和已配置的服务已就绪' : result.reason || '正在等待机器就绪'
      return report('就绪检查 · ' + e.name, `<p role="status">${esc(msg)}</p>`)
    }
    case 'save':
      return formDialog(
        '保存快照',
        inputID(id) +
          target +
          `<label>快照名称<input name="name" required autofocus value="${esc(e.name)} · ${date(new Date())}"></label>
       <p class="muted">保存已关机机器的磁盘、容器文件和数据卷。环境会保持停止状态。</p>`,
        '保存快照',
        'wb-save',
      )
    case 'clone':
      return formDialog(
        '从快照创建副本',
        inputID(id) +
          target +
          `<label>新环境名称<input name="name" autofocus required value="${esc(snap.name)} · 副本"></label><p class="muted">副本使用独立网络和可写磁盘，运行在 ${esc(snap.node)}。</p>` +
          leaseFields(),
        '创建副本',
        'wb-clone',
      )
    case 'restore':
      return formDialog(
        '确认恢复原环境？',
        inputID(id) +
          target +
          `<p>将清除「${esc(env(snap.environment)?.name)}」当前的测试数据，按此快照重建并启动。请先停止整套环境。</p><ul class="specs">${specs(snap.machines)}</ul>`,
        '恢复原环境',
        'wb-restore',
        true,
      )
    case 'remove':
      return formDialog(
        '确认删除快照？',
        inputID(id) + target + '<p>将永久删除这份快照中的磁盘、容器和卷副本，原环境继续保留。</p>',
        '删除快照',
        'wb-remove',
        true,
      )
    case 'remove-template':
      return formDialog(
        '删除模板的自定义版本？',
        inputID(id) + target + '<p>同名的内置模板会恢复到文件版本。已分配的环境保持不变。</p>',
        '删除自定义版本',
        'wb-remove-template',
        true,
      )
    case 'copy':
    case 'edit': {
      const raw = id
        ? await api('templates/' + encodeURIComponent(id), { text: true })
        : 'name: 开发环境\ndescription: 服务端与缓存\nmachines:\n  - role: server\n    kind: container\n    image: ubuntu:24.04\n    cpu: 2\n    memory: 2048\n'
      const key = id ? (action === 'copy' ? id + '-copy' : id) : ''
      formDialog(
        id ? (action === 'copy' ? '复制模板' : '编辑模板') : '新建模板',
        `<label>模板 ID<input required name="key" value="${esc(key)}" pattern="[a-z][a-z0-9\\-]{0,39}" ${action === 'edit' && id ? 'readonly' : ''} placeholder="例如 dev-api"></label>
        <label>导入 YAML 文件<input type="file" accept=".yml,.yaml" id="import-template"></label>
        <label>模板 YAML<textarea name="yaml" rows="13" spellcheck="false" required>${esc(raw.replace(/^id: .+\n/m, ''))}</textarea></label>
        <p class="muted">模板 ID 以输入框为准。保存后新申请的环境立即使用更新的配置。</p>`,
        '保存模板',
        'wb-edit',
      )
      $('wb-edit').dataset.original = action === 'edit' ? id || '' : ''
      $('import-template').onchange = async (ev) => {
        const file = ev.target.files[0]
        if (!file) return
        const f = $('wb-edit')
        f.elements.yaml.value = await file.text()
        if (!f.elements.key.value) f.elements.key.value = file.name.replace(/\.ya?ml$/i, '')
      }
      return
    }
    case 'yaml':
      return download(await api('templates/' + encodeURIComponent(id), { binary: true }), id + '.yaml')
    case 'console':
      return openConsole({ name: label(m), id }, true)
    case 'version': {
      const info = await invoke('version')
      return report(
        'Worker 版本 · ' + label(m),
        `<p>系统 ${esc(info.platform)} · v${esc(info.version)}</p>`,
      )
    }
    case 'usage': {
      const info = await api(`machines/${id}/usage`)
      return report(
        '资源用量 · ' + label(m),
        `<div class="line"><strong>可写层</strong><strong>${bytes(info.disk || 0)}</strong></div>
           <p class="muted">Docker 统计的逻辑大小，不含镜像、挂载目录和独立数据卷。</p>
           ${spark(info.history)}`,
      )
    }
    case 'shell': {
      const win = m.os === 'windows'
      formDialog(
        '命令行 · ' + label(m),
        inputID(id) +
          `<label>工作目录<input name="dir" value="${win ? 'C:\\' : '/workspace'}"></label>
        <label>${win ? 'PowerShell' : 'Shell'} 命令<textarea name="command" required rows="3" autofocus spellcheck="false" placeholder="${win ? 'Get-Location' : 'pwd'}"></textarea></label>
        <div class="line"><label>超时（秒）<input name="timeout" value="60" type="number" min="1"></label><small>每次运行使用独立进程</small></div>
        <pre class="terminal" id="command-output" tabindex="0" aria-live="polite">等待执行</pre>`,
        '运行',
        'wb-shell',
      )
      return
    }
    case 'files':
      return browseFiles(id, path || (m.os === 'windows' ? 'C:\\' : '/workspace'))
    case 'mkdir':
    case 'move':
    case 'delete-file': {
      const dir = $('wb-files').dataset.directory
      if (!dir) throw new Error('请先打开一个目录')
      const remove = action === 'delete-file'
      const move = action === 'move'
      const initial = path || dir.replace(/[/\\]+$/, '') + (m.os === 'windows' ? '\\' : '/')
      const name = remove ? '删除' : move ? '移动或改名' : '新建目录'
      formDialog(
        remove ? '确认删除此项？' : name,
        inputID(id) +
          (remove
            ? `<div class="target">${icon('Trash2', 16)}<strong>${esc(path)}</strong></div><p>只删除此文件或空目录，删除后无法撤销。</p>`
            : `<label>${move ? '新路径' : '目录路径'}<input name="destination" value="${esc(initial)}" autofocus required></label>${move ? '<p class="muted">可在同一文件系统内移动或改名。请指定尚不存在的新路径。</p>' : ''}`),
        name,
        'wb-file-change',
        remove,
      )
      const form = $('wb-file-change')
      Object.assign(form.dataset, {
        directory: dir,
        source: path || '',
        op: remove ? 'file_delete' : move ? 'file_move' : 'file_mkdir',
      })
      Object.assign(form.querySelector('.dialog-footer [data-act=dismiss]').dataset, {
        act: 'wb-files',
        id,
        path: dir,
      })
      return
    }
    case 'open':
      return showFiles(id, path)
    case 'download':
      return download(
        await api('machines/' + id + '/file?path=' + encodeURIComponent(path), { binary: true }),
        path.split(/[/\\]/).at(-1),
      )
    case 'zip':
      return download(
        await api(`machines/${id}/artifacts`, {
          method: 'POST',
          json: { path: $('wb-files').dataset.directory },
          binary: true,
        }),
        'artifacts.zip',
      )
    case 'export':
      return formDialog(
        '另存为虚拟机基盘',
        inputID(id) +
          `<p class="muted">将 ${esc(m.image)} 和「${esc(label(m))}」的差分盘合并到新文件，包含当前磁盘中的数据和账号。请先移除无关凭据。</p>
     <label>新基盘文件名<input name="name" required autofocus value="${esc(m.image.replace(/\.qcow2$/, '-v2.qcow2'))}"></label>
     <label>版本说明<input name="version" placeholder="例如 已安装客户端 1.4"></label>`,
        '另存基盘',
        'wb-export',
      )
    case 'linux':
      return formDialog(
        '制作 Linux 基盘',
        `<p class="muted">选择已放入 images 目录的 x86-64 云镜像，需支持 cloud-init 和 systemd。自动安装 Worker 并冷启动验证。</p>
      <label>云镜像<select name="parent" required><option value="">选择本地 qcow2 文件</option>${ui.data.images.disks
        .filter((d) => d.os !== 'windows')
        .map((d) => `<option value="${esc(d.name)}">${esc(d.name)}</option>`)
        .join('')}</select></label>
      <div class="pair"><label>新基盘名称<input name="name" value="linux.qcow2" required></label>
      <label>固件<select name="firmware"><option value="bios">BIOS</option><option value="uefi">UEFI</option></select></label></div>
      <label>版本说明<input name="version" placeholder="例如 Debian 开发环境 v1"></label>
      <div class="pair"><label>CPU 核心数<input name="cpu" type="number" value="2" min="1" required></label><label>内存 (MiB)<input type="number" name="memory" value="2048" min="1024" required></label></div>`,
        '开始制作',
        'wb-linux',
      )
  }
}

document.addEventListener('change', (event) => {
  const box = event.target
  if (box.name === 'pinned') box.form.elements.minutes.disabled = box.checked
})

export async function submitWork(form) {
  form.querySelector('.form-error').textContent = ''
  const values = new FormData(form)
  const {
    resource: id,
    name,
    key,
    yaml,
    command,
    dir,
    timeout,
    path,
    parent,
    firmware,
    version,
    cpu,
    memory,
    minutes,
  } = Object.fromEntries(values)
  const lease = { lease_minutes: Number(minutes || 0), pinned: values.has('pinned') }
  const post = (path, json = {}) => api(path, { method: 'POST', json })
  let page, message
  switch (form.id) {
    case 'wb-settings': {
      const changes = {}
      for (const input of form.querySelectorAll('[data-changed]')) {
        const value = input.valueAsNumber
        changes[input.name] = value === Number(input.dataset.base) ? null : value
      }
      if (Object.keys(changes).length) {
        await api(`nodes/${encodeURIComponent(id)}/settings`, { method: 'PATCH', json: changes })
        message = '调度设置已生效'
      }
      break
    }
    case 'wb-lease':
      await post(`environments/${id}/renew`, { minutes: lease.lease_minutes, pinned: lease.pinned })
      message = '已更新租约'
      break
    case 'wb-save':
      await post('snapshots', { environment: id, name })
      page = 'snapshots'
      break
    case 'wb-clone':
      await post('environments', { name, snapshot: id, ...lease })
      page = 'environments'
      break
    case 'wb-restore':
      await post(`snapshots/${id}/restore`)
      page = 'environments'
      break
    case 'wb-remove':
      await api('snapshots/' + id, { method: 'DELETE' })
      message = '已删除快照'
      break
    case 'wb-remove-template':
      await api('templates/' + encodeURIComponent(id), { method: 'DELETE' })
      message = '已移除自定义版本'
      break
    case 'wb-edit':
      if (key !== form.dataset.original && ui.data.templates.some((t) => t.id === key))
        throw new Error('此 ID 已被使用，请使用其他 ID 或编辑原模板')
      await api('templates/' + encodeURIComponent(key), {
        method: 'PUT',
        body: yaml,
        headers: { 'Content-Type': 'application/yaml' },
      })
      message = '已保存模板'
      break
    case 'wb-linux':
      await post('images/build', {
        os: 'linux',
        name,
        parent,
        firmware,
        version,
        cpu: +cpu,
        memory: +memory,
      })
      page = 'images'
      break
    case 'wb-export':
      await post('images/export', { machine: id, name, version })
      page = 'images'
      break
    case 'wb-shell': {
      const output = form.querySelector('#command-output')
      output.textContent = '正在执行…'
      try {
        const result = await post(`machines/${id}/invoke/exec`, {
          command,
          dir,
          timeout_seconds: +timeout,
        })
        output.textContent =
          (result.output || '') +
          (result.truncated ? '\n只显示前 1 MiB，完整输出请重定向到文件。' : '') +
          '\n退出码 ' +
          result.exit_code
      } catch (error) {
        output.textContent = error.message
      }
      return
    }
    case 'wb-file-change': {
      const { op, source, directory } = form.dataset
      const destination = values.get('destination')
      await post(`machines/${id}/invoke/${op}`, {
        path: source || destination,
        destination: op === 'file_move' ? destination : undefined,
      })
      if (form.isConnected) return browseFiles(id, directory)
      return
    }
    case 'wb-files':
      return showFiles(id, path)
    default:
      return
  }
  if (form.isConnected) {
    $('dialog').close()
    closeDetail()
    if (page && page !== ui.page) location.hash = page
  }
  await refresh()
  if (message) toast(message)
}
