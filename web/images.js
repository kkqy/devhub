import { ui, esc, tag, bytes, date, icon, button, empty, pageTabs } from './view.js'
import { api, refresh, toast } from './app.js'
import { createForm, formDialog } from './panels.js'
import { openConsole } from './console.js'

const $ = (id) => document.getElementById(id)
const stages = {
  waiting: '等待资源',
  exporting: '正在合并磁盘',
  downloading: '正在下载',
  paused: '下载已暂停',
  preparing: '准备安装介质',
  installing: '正在离线安装 Windows',
  review: '等待确认保存',
  stopping: '正在关机',
  booting: '从系统盘启动',
  verifying: '验证桌面与 Worker',
  saving: '正在关机',
  publishing: '正在保存',
  failed: '制作失败',
}

function jobCard(j) {
  const downloading = ['downloading', 'paused'].includes(j.stage)
  const state = { paused: 'paused', review: 'running', failed: 'error' }[j.stage] || 'starting'
  const progress = j.total > 0 ? Math.floor((100 * (j.received || 0)) / j.total) : null
  const action = (op, label, glyph, cls = 'outline') =>
    `<button class="${cls}" data-act="imgJob" data-id="${j.id}" data-op="${op}">${icon(glyph, 16)}${label}</button>`
  const linux = j.os === 'linux'
  const detail = linux
    ? {
        installing: '正在初始化 Linux 云镜像并安装 Worker。',
        verifying: '已移除初始化光盘，正在验证系统盘启动和 Worker 通信。',
      }[j.stage]
    : {
        installing: '安装期间会自动重启。首次登录并启动 Worker 后，虚拟机会联网启动。',
        review: j.problem
          ? ''
          : '已恢复网络。可进入桌面预装软件，保存文件并关闭应用后，点「验证并保存」。',
        verifying: j.activate
          ? '已恢复网络，正在验证桌面并等待 Windows 确认评估版激活状态。'
          : '已移除安装介质并恢复网络，正在检查自动登录和桌面截图。',
      }[j.stage]
  return `<article class="panel image-job">
   <div class="image-job-body">
     <div class="image-title">${tag(linux && j.stage === 'installing' ? '正在安装 Linux Worker' : linux && j.stage === 'verifying' ? '正在验证 Linux' : stages[j.stage] || j.stage, state)}<strong>${esc(j.name || j.iso)}</strong></div>
     ${j.name ? `<small>${esc(j.parent || j.iso)}${j.cpu ? ' · ' + j.cpu + ' 核 · ' + j.memory + ' MiB' : ''}${j.size ? ' · ' + j.size + ' GiB' : ''}${j.version ? ' · ' + esc(j.version) : ''}</small>` : ''}
     ${
       j.stage === 'paused' && progress == null
         ? `<small>已下载 ${bytes(j.received || 0)}</small>`
         : downloading
           ? `<div class="download-progress"><progress aria-label="下载进度" max="100" ${progress == null ? '' : `value="${progress}"`}></progress>
     <small>${bytes(j.received || 0)}${progress == null ? '' : ` / ${bytes(j.total)} · ${progress}%`}</small></div>`
           : ''
     }
     ${detail ? `<p class="muted">${detail}</p>` : ''}
     ${j.problem ? `<p class="job-problem">${esc(j.problem)}</p>` : ''}
   </div>
   <div class="image-actions">
    ${j.stage === 'downloading' ? action('pause', '暂停', 'Pause') : ''}
    ${j.stage === 'paused' ? action('resume', '继续下载', 'Play', 'primary') : ''}
    ${['installing', 'review', 'verifying'].includes(j.stage) ? action('console', '进入桌面', 'Monitor') : ''}
    ${j.stage === 'review' ? action('save', '验证并保存', 'Check', 'primary') : ''}
    ${j.name && !linux && !downloading && !j.parent ? button('imgAccount', 'KeyRound', '查看测试账号', `data-id="${j.id}"`) : ''}
    ${!['publishing', 'exporting'].includes(j.stage) ? button('imgDiscard', 'Trash2', '放弃任务', `data-id="${j.id}"`) : ''}
   </div>
  </article>`
}

function files(items, disk, node = ui.data.nodes[0]) {
  const admin = ui.data.user.role === 'admin' && node.name === 'local'
  const viewer = ui.data.user.role === 'viewer'
  if (!items.length) {
    if (node.name !== 'local')
      return empty(
        'HardDrive',
        node.error ? '宿主机离线' : '还没有虚拟机基盘',
        '在这台宿主机的 images 目录放入可用的基盘。',
      )
    return disk
      ? empty(
          'HardDrive',
          '还没有虚拟机基盘',
          '制作一次后，每个任务都能用独立的差分盘启动。',
          !admin
            ? ''
            : `<button class="link" data-act="imgBuild" ${node.error ? 'disabled' : ''}>制作 Windows 基盘${icon('ArrowRight', 15)}</button>`,
        )
      : empty(
          'FolderOpen',
          '还没有安装介质',
          '可从微软获取 Windows 评估版，上传 ISO，或将 ISO 放入宿主机的 images 目录。',
        )
  }
  return (
    `<div class="image-row image-head" aria-hidden="true"><span>文件名</span><span>文件大小</span><span>${admin ? '使用情况' : '系统'}</span><span>修改时间</span><span>操作</span></div>` +
    items
      .map((f) => {
        const refs = f.refs || []
        return `<div class="image-row">
        <div class="image-name"><span class="resource-icon ${disk ? 'vm' : ''}">${icon(disk ? 'HardDrive' : 'FileBox', 18)}</span><div><strong>${esc(f.name)}</strong>${f.version || f.parent ? `<small>${[f.version, f.parent && '来自 ' + f.parent].filter(Boolean).map(esc).join(' · ')}</small>` : ''}</div></div>
        <span>${bytes(f.size)}</span>
        <span title="${esc(refs.join('，'))}">${!admin ? esc(f.os || '未标注') : refs.length ? tag(`${refs.length} 项引用`, 'running') : tag('空闲', 'stopped')}</span>
        <span class="muted">${date(f.modified)}</span>
        <div class="image-actions">
         ${viewer ? '' : `<button class="link" data-act="${disk ? 'imgCreate' : 'imgBuild'}" data-id="${esc(f.name)}" data-node="${esc(node.name)}" ${node.error ? 'disabled' : ''}>${disk ? '创建环境' : '制作基盘'}</button>`}
         ${f.job && f.os !== 'linux' ? button('imgAccount', 'KeyRound', '查看测试账号', `data-id="${f.job}"`) : ''}
         ${!admin ? '' : button('imgDelete', 'Trash2', refs.length ? '使用中的文件无法删除，' + refs.join('，') : '删除文件', `data-id="${esc(f.name)}" ${refs.length ? 'disabled' : ''}`)}
        </div>
      </div>`
      })
      .join('')
  )
}

export function imagePage() {
  const store = ui.data.images
  const admin = ui.data.user.role === 'admin'
  const local = ui.data.nodes[0]
  if (store.error && ui.data.nodes.length === 1)
    return empty('CircleAlert', '无法读取镜像目录', store.error)
  const note = ui.data.demo
    ? '演示模式仅供预览，无法写入镜像文件。'
    : store.accel === 'tcg'
      ? '正在使用软件模拟，安装和启动 Windows 可能需要较长时间。'
      : !local.error && !ui.data.host.kvm
        ? '未检测到 KVM。可在「系统设置」中将本机的虚拟机加速方式改为软件模拟。'
        : ''
  return `<div class="image-library">
    <div class="image-tasks" data-scroll="jobs">${note ? `<div class="image-note">${icon('Info', 17)}<span>${note}</span></div>` : ''}
    ${store.error ? `<div class="image-note">${esc(store.error)}</div>` : ''}
    ${store.jobs.map(jobCard).join('')}</div>
    ${admin ? pageTabs('imgTab', '镜像分类', { disks: '虚拟机基盘', media: '安装介质' }, ui.imageTab) : ''}
    <div class="image-shelves" data-tab="${admin ? ui.imageTab : 'disks'}">
    <div class="image-disks" data-scroll="disks">
    <section class="panel image-list">
      <div class="image-bar"><h2>虚拟机基盘${ui.data.nodes.length > 1 ? ' · local' : ''} <small>${store.disks.length}</small></h2>${admin ? `<button class="outline" data-act="wb-linux" ${local.error || store.error ? 'disabled' : ''}>${icon('Terminal', 16)}制作 Linux 基盘</button>` : '<small>每台虚拟机单独保存更改</small>'}</div>
      ${files(store.disks, true)}
    </section>
    ${ui.data.nodes
      .slice(1)
      .map(
        (n) => `<section class="panel image-list">
      <div class="image-bar"><h2>虚拟机基盘 · ${esc(n.name)} <small>${n.disks?.length || 0}</small></h2>
      <small>${n.error ? '离线 · 上次采样' : '在节点上维护'}</small></div>
      ${files(n.disks || [], true, n)}
    </section>`,
      )
      .join('')}</div>
    ${
      !admin
        ? ''
        : `<section class="panel image-list image-media">
      <div class="image-bar"><h2>安装介质 <small>${store.media.length}</small></h2>
        <div class="image-actions">
          <button class="outline" data-act="imgDownload">${icon('Cloud', 17)}微软下载</button>
          <button class="outline" data-act="imgUpload">${icon('Upload', 16)}上传 ISO</button>
        </div>
      </div>
      <div class="media-list" data-scroll="media">${files(store.media, false)}</div>
    </section>`
    }</div>
  </div>`
}

function sourcePicker(iso, build) {
  const { sources, media, jobs } = ui.data.images
  const selected = sources.find((s) => s.id + '.iso' === iso)
  const official = sources
    .map((s) => {
      const downloaded = media.some((f) => f.name === s.id + '.iso')
      const job = jobs.find((j) => j.source === s.id && ['downloading', 'paused'].includes(j.stage))
      const label = downloaded ? '已下载' : job ? stages[job.stage] : ''
      return `<option value="${s.id}" ${selected === s ? 'selected' : ''} ${job || (downloaded && !build) ? 'disabled' : ''}>${esc(s.name)}${label ? '（' + label + '）' : ''}</option>`
    })
    .join('')
  const local = media
    .map(
      (f) =>
        `<option value="iso:${esc(f.name)}" ${!selected && iso === f.name ? 'selected' : ''}>${esc(f.name)}</option>`,
    )
    .join('')
  return `<label>${build ? '安装介质' : 'Windows 评估版 · x64'}
    <select id="image-source" name="source" required>
    <optgroup label="微软官方 · x64 评估版">${official}</optgroup>
    ${build && media.length ? `<optgroup label="本地 ISO">${local}</optgroup>` : ''}
    </select></label>
    <p class="muted" id="source-hint"></p>`
}

export function changeSource() {
  const source = $('image-source').value
  if (!source) {
    $('source-hint').textContent = '当前没有可下载的版本。请使用已有 ISO，或在镜像中心继续下载。'
    $('image-source').form.querySelector('[type=submit]').disabled = true
    return
  }
  const local = source.startsWith('iso:')
  const name = local ? source.slice(4) : source + '.iso'
  const downloaded = ui.data.images.media.some((f) => f.name === name)
  const custom = $('image-custom')
  if (custom) {
    custom.hidden = !local
    custom.disabled = !local
    const activate = $('image-activate')
    activate.closest('label').hidden = local
    activate.disabled = local
    if (local) activate.checked = false
    const known = ui.data.images.sources.find((s) => s.id + '.iso' === name)
    if (known) custom.querySelector('select').value = known.language
  }
  $('source-hint').innerHTML = local
    ? '使用原版 Windows x64 安装介质。语言和版本索引应与 ISO 内的系统映像一致。'
    : (downloaded
        ? `已有 ${esc(name)}，可直接用于安装。`
        : '从微软下载数 GB 的 ISO，可暂停后继续。') +
      ` <a class="link" href="https://www.microsoft.com/zh-cn/evalcenter/download-windows-11-enterprise" target="_blank" rel="noopener">微软评估中心 ${icon('ExternalLink', 13)}</a>`
}

function buildForm(iso, name = 'windows.qcow2') {
  formDialog(
    '制作 Windows 基盘',
    `${sourcePicker(iso, true)}
   <fieldset class="pair image-custom" id="image-custom" hidden>
    <label>安装语言<select name="language"><option value="zh-CN">简体中文</option><option value="en-US">英语（美国）</option></select></label>
    <label>版本索引<input type="number" name="index" value="1" min="1" required></label>
   </fieldset>
   <label>基盘文件名<input name="name" required value="${esc(name)}" pattern="[a-zA-Z0-9][a-zA-Z0-9._\\-]*\\.qcow2" title="以字母或数字开头，使用字母、数字、点、下划线或连字符，以 .qcow2 结尾"></label>
   <label>版本说明<input name="version" placeholder="例如 Windows 11 测试桌面 v1"></label>
   <div class="pair image-size">
    <label>CPU 核心数<input type="number" min="2" name="cpu" value="4" required></label>
    <label>内存 (MiB)<input type="number" min="4096" name="memory" value="8192" required></label>
    <label>磁盘 (GiB)<input type="number" min="64" name="size" value="96" required></label>
   </div>
   <p class="muted">离线安装 Windows 和 Worker，生成专用管理员账号并自动登录。随后联网重启，验证桌面后保存基盘。</p>
   <label class="image-choice"><input type="checkbox" id="image-activate" name="activate"><span>联网激活评估版（Windows 将联系微软，成功后开始评估期）</span></label>
   <label class="image-choice"><input type="checkbox" name="review"><span>保存前暂停，让我进入联网桌面预装软件</span></label>
   <label class="image-choice"><input type="checkbox" name="accepted" required><span>我有权安装此版本，并接受适用的 Windows 许可条款</span></label>`,
    '开始制作',
    'image-build',
  )
  changeSource()
}

export async function imageAction(action, trigger) {
  const { id, op } = trigger.dataset
  const dialog = $('dialog')
  switch (action) {
    case 'imgTab':
      ui.imageTab = id
      document.querySelector('.image-shelves').dataset.tab = id
      return
    case 'imgBuild':
      return buildForm(id)
    case 'imgPrepare':
      return buildForm(null, id)
    case 'imgDownload':
      formDialog('从微软下载 ISO', sourcePicker('', false), '开始下载', 'image-download')
      changeSource()
      return
    case 'imgUpload':
      return formDialog(
        '上传安装介质',
        `<label>Windows 安装介质<input type="file" name="file" accept=".iso" required></label>
        <p class="muted">请选择完整的 x64 ISO。也可以将文件直接放入宿主机的 images 目录，再刷新本页。</p>
        <div class="download-progress" hidden><progress max="100" value="0" aria-label="上传进度"></progress><small></small></div>`,
        '上传 ISO',
        'image-upload',
      )
    case 'imgCreate':
      return createForm(null, null, id, trigger.dataset.node)
    case 'imgAccount': {
      const { username, password } = await api('images/jobs/' + id + '/credentials')
      dialog.innerHTML = `<div class="dialog-top"><h2 id="dialog-title">测试账号</h2>${button('dismiss', 'X', '关闭')}</div>
        <div class="form-body"><label>本地管理员<input readonly value="${esc(username)}"></label>
        <label>密码<input readonly value="${esc(password)}"></label>
        <p class="muted">使用此基盘的机器会以该账号自动登录。请勿用于其他系统。</p></div>`
      dialog.querySelectorAll('input').forEach((node) => (node.onclick = () => node.select()))
      dialog.addEventListener('close', () => dialog.replaceChildren(), { once: true })
      return dialog.showModal()
    }
    case 'imgJob': {
      if (op === 'console') return openConsole(ui.data.images.jobs.find((j) => j.id === id))
      trigger.disabled = true
      try {
        await api('images/jobs/' + id + '/' + op, { method: 'POST' })
        if (op === 'save') toast('已提交验证，请等待虚拟机关机并重新启动')
        await refresh()
      } finally {
        trigger.disabled = false
      }
      return
    }
    case 'imgDiscard':
    case 'imgDelete': {
      const job = action === 'imgDiscard' && ui.data.images.jobs.find((j) => j.id === id)
      const title = job ? '放弃任务' : '删除文件'
      const desc = job
        ? '将清除未完成的下载、安装虚拟机及其未保存的修改。已完成的 ISO 会保留。'
        : id.endsWith('.qcow2')
          ? '将删除基盘及对应的固件状态和测试账号记录。'
          : '将清除这份安装介质。已保存的基盘不受影响。'
      formDialog(
        '确认' + title + '？',
        `<input type="hidden" name="resource" value="${esc(id)}">
        <div class="target">${icon(job ? 'MonitorCog' : 'HardDrive')}<strong>${esc(job ? job.name || job.iso : id)}</strong></div>
        <p>${desc}此操作无法撤销。</p>`,
        title,
        job ? 'image-discard' : 'image-delete',
        true,
      )
    }
  }
}

function uploadISO(form, file) {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('PUT', './api/images/media/' + encodeURIComponent(file.name))
    const token = sessionStorage.getItem('devhub-token')
    if (token) xhr.setRequestHeader('Authorization', 'Bearer ' + token)
    xhr.responseType = 'json'
    const status = form.querySelector('.download-progress')
    status.hidden = false
    xhr.upload.onprogress = (e) => {
      const percent = Math.floor((100 * e.loaded) / file.size)
      status.querySelector('progress').value = percent
      status.querySelector('small').textContent = percent + '%'
    }
    xhr.onerror = () => reject(new Error('上传中断，请重新上传'))
    xhr.onabort = () => reject(new Error('已取消上传'))
    xhr.onload = () =>
      xhr.status >= 200 && xhr.status < 300
        ? resolve()
        : reject(new Error(xhr.response?.error || '上传失败（' + xhr.status + '）'))
    const cancel = () => xhr.abort()
    $('dialog').addEventListener('close', cancel, { once: true })
    xhr.onloadend = () => $('dialog').removeEventListener('close', cancel)
    xhr.send(file)
  })
}

export async function submitImageForm(form) {
  if (ui.data.demo) throw new Error('演示模式无法操作真实镜像')
  const data = new FormData(form)
  const id = data.get('resource')
  const op = form.id.slice(6)
  if (op === 'upload') {
    await uploadISO(form, data.get('file'))
  } else if (op === 'delete') {
    await api('images/files/' + encodeURIComponent(id), { method: 'DELETE' })
  } else if (op === 'discard') {
    await api('images/jobs/' + id + '/discard', { method: 'POST' })
  } else {
    const source = data.get('source')
    const json = source.startsWith('iso:')
      ? { iso: source.slice(4), language: data.get('language'), index: +data.get('index') }
      : { source }
    if (op === 'build')
      Object.assign(json, {
        name: data.get('name').trim(),
        version: data.get('version').trim(),
        cpu: +data.get('cpu'),
        memory: +data.get('memory'),
        size: +data.get('size'),
        review: data.has('review'),
        activate: data.has('activate'),
        accepted: data.has('accepted'),
      })
    await api('images/' + op, { method: 'POST', json })
    if (op === 'build' && ui.page !== 'images') location.hash = 'images'
    toast(op === 'build' ? '已开始制作基盘' : '已开始下载')
  }
  if (form.isConnected) $('dialog').close()
  await refresh()
}
