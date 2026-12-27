import {
  ui,
  pages,
  actions,
  env,
  machine,
  esc,
  pct,
  ago,
  clock,
  icon,
  empty,
  frame,
  chrome,
  dashboard,
  points,
  chart,
  toolbar,
  machineRows,
  envRows,
  eventRows,
  templates,
  mcpPage,
} from './view.js'
import {
  panelAction,
  showDetail,
  closeDetail,
  createForm,
  submitForm,
  changeDraft,
  openTransfer,
  runTransfer,
  downloadShot,
} from './panels.js'
import { imagePage, imageAction, changeSource, submitImageForm } from './images.js'

import { fleet, snapshotsPage, workAction, submitWork } from './workbench.js'
const $ = (id) => document.getElementById(id)
let timer, pending, toastTimer, noticeIndex
document.documentElement.dataset.theme = ui.theme

export function toast(msg, bad = false) {
  clearTimeout(toastTimer)
  $('notice').innerHTML =
    `<div class="toast ${bad ? 'bad' : ''}">${icon(bad ? 'CircleAlert' : 'CheckCircle2')}${esc(msg)}</div>`
  toastTimer = setTimeout(() => $('notice').replaceChildren(), 3800)
}

export async function api(path, options = {}) {
  const token = sessionStorage.getItem('devhub-token')
  const headers = { ...options.headers }
  if (token) headers.Authorization = 'Bearer ' + token
  if (options.json != null) {
    headers['Content-Type'] = 'application/json'
    options.body = JSON.stringify(options.json)
    delete options.json
  }
  const res = await fetch('./api/' + path, { ...options, headers })
  if (res.status === 401) {
    sessionStorage.removeItem('devhub-token')
    login('访问令牌无效，请重新输入。')
    throw new Error('需要访问令牌')
  }
  if (!res.ok) {
    const info = await res.json().catch(() => ({}))
    throw new Error(info.error || '请求失败（' + res.status + '）')
  }
  if (options.binary) return res.blob()
  if (options.text) return res.text()
  return res.json()
}

function login(message = '') {
  const showError = !!$('login-form')
  clearTimeout(timer)
  ui.data = null
  $('vm-console').close()
  closeDetail()
  $('dialog').close()
  hideMenu()
  $('app').innerHTML = `<main class="login"><form id="login-form" class="panel">
     <img src="./logo.svg" width="46" height="46" alt=""><h1>登录 DevHub</h1>
     <label>访问令牌<input type="password" name="token" placeholder="输入访问令牌" required autocomplete="current-password"></label>
     <div class="form-error" role="alert">${showError ? esc(message) : ''}</div>
     <button class="primary" type="submit">进入控制台</button>
  </form></main>`
  $('login-form').elements.token.focus()
}

function route() {
  const page = location.hash.slice(1)
  ui.page = Object.hasOwn(pages, page) ? page : 'overview'
  ui.search = ui.filter = ui.kind = ''
  ui.pageNo = 1
  document.body.classList.remove('show-nav')
  $('vm-console').close()
  closeDetail()
  $('dialog').close()
  hideMenu()
  render(true)
  window.scrollTo(0, 0)
}

function render(full = false) {
  if (!ui.data) return
  if (!$('content')) $('app').innerHTML = frame()
  chrome()
  const page = ui.page
  if (['images', 'nodes', 'snapshots'].includes(page)) {
    const focused = $('content').querySelector('button:focus-visible')
    if (full || !focused || focused.dataset.act === 'wb-settings') {
      $('content').innerHTML =
        page === 'nodes' ? fleet() : page === 'snapshots' ? snapshotsPage() : imagePage()
      if (focused?.dataset.act === 'wb-settings')
        $('content')
          .querySelector(`[data-act="wb-settings"][data-id="${focused.dataset.id}"]`)
          ?.focus({ preventScroll: true })
    }
    if (ui.detail && ui.tab === 'info' && !$('dialog').open) showDetail(ui.detail, false)
    return
  }
  const hasList = !['templates', 'mcp'].includes(page)
  if (!hasList) {
    if (
      full ||
      !$('content').children.length ||
      (page === 'templates' &&
        !$('content').contains(document.activeElement?.closest('button:focus-visible')))
    )
      $('content').innerHTML = page === 'templates' ? templates() : mcpPage()
    return
  }
  if (full || !$('rows')) {
    $('content').innerHTML =
      `<div id="dashboard"></div><section class="panel list" id="instances">${toolbar()}<div id="rows"></div></section>`
  }
  if (
    page === 'overview' &&
    !$('tooltip')?.matches(':not([hidden])') &&
    document.activeElement?.id !== 'range'
  ) {
    $('dashboard').innerHTML = dashboard()
  }
  if (!ui.menu && !$('rows').contains(document.activeElement?.closest(':focus-visible'))) renderRows()
  if (
    ui.detail &&
    ui.tab === 'info' &&
    !$('dialog').open &&
    !$('drawer').contains(document.activeElement?.closest('button:focus-visible'))
  ) {
    showDetail(ui.detail, false)
  }
}

function renderRows() {
  $('rows').innerHTML =
    ui.page === 'environments' ? envRows() : ui.page === 'activity' ? eventRows() : machineRows()
}

function schedule() {
  clearTimeout(timer)
  if (!ui.data || document.hidden) return
  const changing = ui.data.environments.some((e) =>
    [
      'creating',
      'changing',
      'releasing',
      'resetting',
      'restoring',
      'snapshotting',
      'exporting',
    ].includes(e.phase),
  )
  const building =
    ui.page === 'images' &&
    ui.data.images.jobs?.some((j) => !['failed', 'paused', 'review'].includes(j.stage))
  const ms = changing ? 1200 : building ? 2000 : ui.delay
  if (ms > 0) timer = setTimeout(() => refresh(), ms)
}

export async function refresh(manual = false) {
  if (pending) await pending
  clearTimeout(timer)
  document.querySelector('[data-act=refresh]')?.classList.add('working')
  pending = (async () => {
    try {
      const initial = !ui.data
      const data = await api('state')
      data.images.jobs ||= []
      data.images.disks ||= []
      data.images.media ||= []
      data.images.sources ||= []
      ui.data = data
      if (initial) route()
      else render()
      const last = data.events[0]
      if (!initial && last && last.at !== noticeIndex && last.source === 'Web') {
        if (last.error) toast(last.error, true)
        else toast(last.action + '完成')
      }
      noticeIndex = last?.at
      if (manual && !data.error) toast('已刷新')
    } catch (e) {
      if ($('login-form')) {
        if (e.message !== '需要访问令牌')
          $('login-form').querySelector('.form-error').textContent = e.message
        return
      }
      if (!$('offline')) {
        $('app').innerHTML =
          `<div class="login">${empty('Unplug', '无法加载控制台', e.message, '<button class="primary" data-act="refresh">重新连接</button>')}</div>`
      } else {
        $('offline').innerHTML =
          `<div class="alert">${icon('CircleAlert')}无法刷新，正在显示上次的数据。${esc(e.message)}<button class="link" data-act="refresh">重试</button></div>`
      }
    } finally {
      document.querySelector('[data-act=refresh]')?.classList.remove('working')
      pending = null
      schedule()
    }
  })()
  await pending
}

function hideMenu() {
  ui.menu = null
  $('floating').replaceChildren()
}
function openMenu(trigger, html, wide = false) {
  if (ui.menu === trigger) {
    hideMenu()
    return
  }
  ui.menu = trigger
  $('floating').innerHTML = `<div class="popup ${wide ? 'wide' : ''}">${html}</div>`
  const rect = trigger.getBoundingClientRect(),
    p = $('floating').firstElementChild
  const left = Math.max(12, Math.min(innerWidth - p.offsetWidth - 12, rect.right - p.offsetWidth))
  const top =
    innerHeight - rect.bottom > p.offsetHeight + 8
      ? rect.bottom + 6
      : Math.max(8, rect.top - p.offsetHeight - 6)
  p.style.cssText = `top:${top}px;left:${left}px`
  p.querySelector('button')?.focus({ preventScroll: true })
}

export function operations(type, id) {
  const m = type === 'machine' ? machine(id) : null
  const e = env(m?.environment || id)
  if (!e || ui.data.user.role === 'viewer') return ''
  if (type === 'env' && ['creating', 'queued', 'cancelled'].includes(e.phase)) {
    const cancelled = e.phase === 'cancelled'
    return (
      `<button data-act="operate" data-op="${cancelled ? 'retry' : 'cancel'}" data-id="${e.id}">${icon(cancelled ? 'RefreshCw' : 'CircleX', 16)}${cancelled ? '重试创建' : '取消创建'}</button>` +
      (cancelled
        ? `<button class="danger" data-act="operate" data-op="release" data-id="${e.id}">${icon('Trash2', 16)}移除记录</button>`
        : '')
    )
  }
  if (!['active', 'failed', 'expired'].includes(e.phase)) return ''
  let list = []
  if (m) {
    if (m.state === 'running') list = ['restart', 'pause', 'stop']
    else if (m.state === 'paused') list = ['unpause', 'stop']
    else if (m.state === 'restarting') list = ['stop']
    else list = ['start']
    if (e.machines.length > 1) list.push('delete')
    else list.push('release')
  } else {
    if (e.phase === 'failed' && !e.network && !e.machines.some((a) => a.id)) list = ['retry', 'release']
    else {
      const stopped = e.machines.every((a) =>
        ['exited', 'created', 'stopped'].includes(machine(a.id)?.state),
      )
      list = [stopped ? 'start' : 'stop', 'reset', 'release']
    }
  }
  let extra = ''
  if (type === 'env' && e.network) {
    const item = (key, svg, text) =>
      `<button data-act="wb-${key}" data-id="${e.id}">${icon(svg, 16)}${text}</button>`
    extra += item('lease', 'Clock', '管理租约')
    if (e.machines.every((a) => ['exited', 'created', 'stopped'].includes(machine(a.id)?.state)))
      extra += item('save', 'FileClock', '保存快照')
    else if (e.phase === 'active') extra += item('ready', 'CheckCheck', '检查就绪')
  }
  const add =
    type === 'env' && e.phase === 'active'
      ? `<button data-act="add" data-id="${id}">${icon('Plus', 16)}添加机器</button>`
      : ''
  return (
    add +
    extra +
    list
      .map(
        (op) =>
          `<button data-act="operate" data-op="${op}" data-id="${op === 'release' ? e.id : id}" class="${['release', 'delete', 'reset'].includes(op) ? 'danger' : ''}">${icon(actions[op][1], 16)}${actions[op][0]}</button>`,
      )
      .join('')
  )
}
function notices(t) {
  const entries = ui.data.events.slice(0, 5)
  openMenu(
    t,
    `<div class="line"><h3>最近操作</h3><button class="link" data-act="activity">查看全部</button></div>
  ${entries.length ? entries.map((e) => `<div class="recent">${icon(e.error ? 'CircleAlert' : 'CheckCircle2', 16)}<div class="truncate"><strong>${esc(e.name)}</strong><small>${esc(e.action)}</small></div><small>${ago(e.at)}</small></div>`).join('') : empty('Bell', '暂无操作记录')}`,
    true,
  )
}
function account(t) {
  const logout = ui.data.auth ? `<button data-act="logout">${icon('LogOut')}退出登录</button>` : ''
  openMenu(
    t,
    `<div class="profile">${icon('ShieldCheck')}${esc(ui.data.user.name)} · ${esc({ admin: '管理员', operator: '项目运维', agent: 'Agent', viewer: '只读' }[ui.data.user.role])}</div>
 <button data-act="host">${icon('Server')}主机详情</button>
 <button data-act="mcp">${icon('Plug')}MCP 接入</button>${logout}`,
  )
}

function graphMove(e) {
  const graph = e.target.closest('.graph')
  if (!graph || !$('guide')) return
  const rect = graph.getBoundingClientRect()
  const pos = Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width))
  const data = points()
  if (!data.length) return
  const at = Date.parse(data.at(-1).at) - (1 - pos) * ui.range * 60000
  const i = data.findIndex((p) => Date.parse(p.at) >= at)
  const p = data[i < 0 ? data.length - 1 : i]
  if (at < Date.parse(data[0].at) - 5000) {
    hideGuide()
    return
  }
  $('guide').hidden = $('tooltip').hidden = false
  $('guide').style.left = pos * 100 + '%'
  $('tooltip').style.left = `${Math.max(0, Math.min(rect.width - 145, rect.width * pos + 8))}px`
  $('tooltip').innerHTML =
    `<strong>${clock(p.at)}</strong><div>CPU <b>${pct(p.cpu)}</b></div><div>内存 <b>${pct(p.memory)}</b></div>`
}
function hideGuide() {
  if ($('guide')) $('guide').hidden = $('tooltip').hidden = true
}

document.addEventListener('pointermove', graphMove)
document.addEventListener('pointerout', (e) => {
  if (e.target.closest('.graph') && !e.relatedTarget?.closest?.('.graph')) hideGuide()
})
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') {
    const trigger = ui.menu
    hideMenu()
    trigger?.focus()
    document.body.classList.remove('show-nav')
  }
})
window.addEventListener('resize', hideMenu)
window.addEventListener('scroll', hideMenu, { passive: true })
window.addEventListener('hashchange', route)
document.addEventListener('visibilitychange', () =>
  document.hidden ? clearTimeout(timer) : ui.data && ui.delay && refresh(),
)
document.addEventListener('input', (e) => {
  if (e.target.matches('.draft input[list]')) changeDraft(e.target)
  if (e.target.id === 'search') {
    ui.search = e.target.value
    ui.pageNo = 1
    renderRows()
  }
})
document.addEventListener('change', (e) => {
  const { id, value } = e.target
  switch (id) {
    case 'image-source':
      changeSource()
      break
    case 'range':
      ui.range = +value
      $('graph-area').innerHTML = chart()
      break
    case 'refresh':
      ui.delay = +value
      localStorage.setItem('refresh', value)
      schedule()
      break
    case 'filter':
      ui.filter = value
      ui.pageNo = 1
      renderRows()
      break
    case 'page-size':
      ui.pageSize = +value
      ui.pageNo = 1
      renderRows()
      break
    default:
      if (!e.target.matches('.draft input[list]')) changeDraft(e.target)
  }
})

document.addEventListener('submit', async (e) => {
  e.preventDefault()
  const form = e.target
  if (form.id === 'login-form') {
    sessionStorage.setItem('devhub-token', form.elements.token.value.trim())
    await refresh(true)
    return
  }
  const submit = form.querySelector('[type=submit]')
  if (submit) submit.disabled = true
  try {
    if (form.id.startsWith('wb-')) return await submitWork(form)
    if (form.id.startsWith('image-')) return await submitImageForm(form)
    if (form.id === 'transfer-form') return await runTransfer(form)
    await submitForm(form)
  } catch (err) {
    const error = form.querySelector('.form-error')
    if (error) error.textContent = err.message
    else toast(err.message, true)
  } finally {
    if (submit) submit.disabled = false
  }
})

document.addEventListener('click', async (e) => {
  const t = e.target.closest('[data-act]') || e.target.closest('[data-row]')
  if (t !== ui.menu) hideMenu()
  if (!t) {
    if (e.target.tagName === 'DIALOG') {
      const rect = e.target.getBoundingClientRect()
      if (
        e.clientX < rect.left ||
        e.clientX > rect.right ||
        e.clientY < rect.top ||
        e.clientY > rect.bottom
      )
        e.target.close()
    }
    if (e.target.closest('[data-nav]')) document.body.classList.remove('show-nav')
    return
  }
  const { id, op } = t.dataset
  const action = t.dataset.act || t.dataset.row
  try {
    if (action?.startsWith('wb-')) return await workAction(action.slice(3), t)
    if (action?.startsWith('img')) return await imageAction(action, t)
    if (Object.hasOwn(pages, action)) {
      if (ui.page === action) route()
      else location.hash = action
      return
    }
    switch (action) {
      case 'menu':
        if (innerWidth <= 860) document.body.classList.toggle('show-nav')
        else document.body.classList.toggle('compact')
        break
      case 'refresh':
        await refresh(true)
        break
      case 'theme':
        ui.theme = ui.theme === 'light' ? 'dark' : 'light'
        document.documentElement.dataset.theme = ui.theme
        localStorage.setItem('theme', ui.theme)
        t.title = ui.theme === 'dark' ? '切换浅色模式' : '切换深色模式'
        chrome()
        break
      case 'account':
        account(t)
        break
      case 'logout':
        sessionStorage.removeItem('devhub-token')
        login()
        break
      case 'notices':
        notices(t)
        break
      case 'kind':
        ui.kind = id
        ui.pageNo = 1
        render(true)
        break
      case 'prev':
        ui.pageNo--
        renderRows()
        break
      case 'next':
        ui.pageNo++
        renderRows()
        break
      case 'clear':
        ui.filter = ui.search = ui.kind = ''
        ui.pageNo = 1
        render(true)
        break
      case 'instances':
      case 'byStatus':
        ui.filter = id || ''
        ui.search = ui.kind = ''
        ui.pageNo = 1
        render(true)
        $('instances').scrollIntoView({ block: 'start' })
        break
      case 'machine':
      case 'env':
      case 'host':
        ui.tab = 'info'
        showDetail({ type: action, id })
        break
      case 'closeDrawer':
        closeDetail()
        break
      case 'tab':
        ui.tab = id
        showDetail(ui.detail)
        break
      case 'screenshot':
        await downloadShot(id)
        break
      case 'machineMenu':
      case 'envMenu': {
        const html = operations(action === 'envMenu' ? 'env' : 'machine', id)
        if (!html) toast('环境正在变更，请稍后再试')
        else openMenu(t, html)
        break
      }
      case 'dismiss':
        $('dialog').close()
        break
      case 'create':
        createForm(id)
        break
      case 'add':
        createForm(null, id)
        break
      case 'transfer':
        openTransfer(id, op)
        break
      case 'copy': {
        const text = $(id).textContent
        if (navigator.clipboard) await navigator.clipboard.writeText(text)
        else {
          const range = document.createRange()
          range.selectNodeContents($(id))
          getSelection().removeAllRanges()
          getSelection().addRange(range)
          if (!document.execCommand('copy')) throw new Error('文字已选中，请手动复制')
        }
        toast('已复制到剪贴板')
        break
      }
      default:
        await panelAction(t, action)
    }
  } catch (err) {
    toast(err.message, true)
  }
})
$('drawer').addEventListener('close', () => {
  ui.detail = null
})
refresh()
