import { api, refresh, toast } from './app.js'
import { formDialog } from './panels.js'
import { ui, esc, tag, icon, button, bytes, empty, pageTabs } from './view.js'

const $ = (id) => document.getElementById(id)
const roles = {
  agent: ['Agent', '仅能操作自己在项目中的环境和快照。'],
  operator: ['项目运维', '能操作项目内所有环境和快照。'],
  viewer: ['只读', '仅能查看项目状态和资源用量。'],
}
let hosts = [],
  accounts = []

export async function settings() {
  $('content').innerHTML =
    pageTabs('set-tab', '设置分类', { hosts: '宿主机与调度', users: '访问管理' }, ui.settingsTab) +
    `<div class="settings-grid" id="settings-host" data-tab="${ui.settingsTab}">
      <section class="panel config-panel" id="hosts-panel">
        <div class="config-title"><h2>${icon('Server', 19)}宿主机与调度</h2>
        <button class="outline" data-act="set-node">${icon('Plus', 16)}添加宿主机</button></div>
        <div id="host-picker"></div><div id="policy"></div>
      </section>
      <section class="panel config-panel" id="users-panel">
        <div class="config-title"><h2>${icon('ShieldCheck', 19)}访问管理</h2>
        <button class="primary" data-act="set-user">${icon('Plus', 16)}新建账号</button></div>
        <div id="access-body"></div>
      </section>
    </div>`
  const panel = $('settings-host')
  try {
    await Promise.all([hostPicker(), accountList()])
  } catch (error) {
    if (panel.isConnected)
      panel.innerHTML = empty(
        'CircleAlert',
        '无法读取设置',
        error.message,
        '<button class="link" data-act="refresh">重试</button>',
      )
  }
}

async function hostPicker() {
  const picker = $('host-picker')
  const nodes = await api('settings/nodes')
  if (!picker?.isConnected) return
  hosts = nodes
  const options = [{ name: 'local' }, ...hosts]
  if (!options.some((n) => n.name === ui.settingsNode)) ui.settingsNode = 'local'
  picker.innerHTML = `<div class="host-select">
    <label class="choose"><select id="settings-node" aria-label="选择宿主机">
    ${options.map((n) => `<option value="${esc(n.name)}">${n.name === 'local' ? '本机 · local' : esc(n.name)}</option>`).join('')}
    </select>${icon('ChevronDown', 15)}</label><span id="host-controls"></span></div>`
  $('settings-node').value = ui.settingsNode
  await selectHost(ui.settingsNode)
}

export async function selectHost(name) {
  ui.settingsNode = name
  const target = $('policy')
  const host = hosts.find((n) => n.name === name)
  const node = ui.data.nodes.find((n) => n.name === name)
  $('host-controls').innerHTML = host
    ? `
    <button class="link" data-act="set-node" data-id="${esc(name)}">编辑连接</button>
    ${button('set-drop-node', 'Trash2', '移除宿主机', `data-id="${esc(name)}"`)}`
    : tag(node?.host.kvm ? '支持 KVM' : '未检测到 KVM', node?.host.kvm ? 'running' : 'paused')
  target.innerHTML = '<p class="muted">正在读取调度设置…</p>'
  try {
    const { defaults, overrides } = await api(`nodes/${encodeURIComponent(name)}/settings`)
    if (!target.isConnected || ui.settingsNode !== name) return
    const field = (key, title, unit, hint) => {
      const value = overrides[key] ?? defaults[key]
      return `<div class="policy-field">
        <label for="set-${key}">${title}</label>
        <div class="policy-value">
        ${
          key === 'accel'
            ? `<select id="set-accel" name="accel" aria-describedby="hint-accel">
          <option value="">跟随节点${defaults.accel ? ' · ' + esc(defaults.accel.toUpperCase()) : ''}</option>
          <option value="kvm">硬件加速 · KVM</option><option value="tcg">软件模拟 · TCG</option>
        </select>`
            : `<input id="set-${key}" name="${key}" type="number" required value="${value}"
          min="${key === 'pressure_percent' ? 0.01 : 0}" max="${key === 'pressure_percent' ? 100 : key === 'default_lease_minutes' ? 525600 : 2147483647}"
          step="${key === 'pressure_percent' ? 'any' : 1}" aria-describedby="unit-${key} hint-${key}"><span id="unit-${key}">${unit}</span>`
        }
        </div>
        <div class="policy-info"><small id="hint-${key}">${hint}</small>
          <button type="button" class="link" aria-label="恢复${title}默认值">恢复默认</button></div>
      </div>`
    }
    target.innerHTML = `<form id="set-policy">
      <div class="form-body">
        ${
          host
            ? `<div class="host-url">${icon('Network', 15)}<span>${esc(host.url)}</span>
          <small>${host.from_env ? '环境变量' : '后台配置'}</small></div>`
            : ''
        }
        ${field('reserve_mib', '系统预留内存', 'MiB', '')}
        ${field('max_vms', '并发虚拟机上限', '台', '包括基盘制作机。设为 0 时暂停分配虚拟机。')}
        ${field('pressure_percent', '内存压力阈值', '%', '最近 10 秒内因内存不足而停顿的时间占比达到阈值时，暂停分配。')}
        ${field('accel', '虚拟机加速方式', '', '仅影响新建的虚拟机和制作机。软件模拟的速度较慢。')}
        <h3>${icon('Clock', 16)}所有宿主机</h3>
        ${field('default_lease_minutes', '新环境默认租期', '分钟', '')}
        <div class="form-error" role="alert"></div>
      </div>
      <div class="policy-footer"><small>${ui.data.demo ? '演示配置仅本次运行有效' : '保存后立即生效，已有租约不变'}</small>
        <button class="primary" type="submit" disabled>保存设置</button></div>
    </form>`
    const form = $('set-policy')
    const patch = {}
    for (const input of form.querySelectorAll('input,select')) {
      const key = input.name
      const isMode = key === 'accel'
      const initial = overrides[key] ?? null
      if (isMode) input.value = initial ?? ''
      const reset = input.closest('.policy-field').querySelector('button')
      const base = isMode ? '' : defaults[key]
      reset.title = isMode ? '跟随节点的部署配置' : '默认值为 ' + base
      const update = (restore = false) => {
        const value = isMode ? input.value : input.valueAsNumber
        const next = value === base && (restore || initial !== base) ? null : value
        if (next === initial) delete patch[key]
        else patch[key] = next
        reset.hidden = next === null
        form.querySelector('[type=submit]').disabled = !Object.keys(patch).length
        if (key === 'reserve_mib')
          $('hint-' + key).textContent = !input.validity.valid
            ? '请填写非负整数。'
            : value
              ? `为系统和其他程序保留 ${bytes(value * 1048576)}。`
              : '不额外预留系统内存。'
        if (key === 'default_lease_minutes')
          $('hint-' + key).textContent = !input.validity.valid
            ? '请填写 0 到 525600 之间的整数。'
            : value
              ? `分配后计时 ${value % 60 ? value + ' 分钟' : value / 60 + ' 小时'}，到期停机并保留数据。`
              : '新环境默认不限时。'
      }
      input.oninput = () => update()
      reset.onclick = () => {
        input.value = base
        input.focus()
        update(true)
      }
      update()
    }
    form.savePolicy = async () => {
      if (!Object.keys(patch).length) return
      await api(`nodes/${encodeURIComponent(name)}/settings`, { method: 'PATCH', json: patch })
      await refresh()
      if (form.isConnected) await selectHost(name)
      toast('调度设置已生效')
    }
  } catch (error) {
    if (target.isConnected && name === ui.settingsNode)
      target.innerHTML = empty('CircleAlert', '无法读取调度设置', error.message)
  }
}

async function accountList() {
  const area = $('access-body')
  const data = await api('settings/accounts')
  if (!area?.isConnected) return
  accounts = data.accounts
  const source = data.password_login
    ? '用户名和密码由环境变量指定'
    : data.admin_token
      ? '使用部署时设置的管理员令牌'
      : '演示模式'
  area.innerHTML = `<div class="admin-summary">
    <span class="resource-icon layers">${icon('UserRound', 20)}</span>
    <div><strong>${esc(data.admin)}</strong><small>${source}</small></div>
    <span class="readonly">${icon('LockKeyhole', 14)}管理员</span>
  </div>
  <div class="line user-title"><h3>项目账号 <small>${accounts.length}</small></h3><small>通过访问令牌连接 Web 和 MCP</small></div>
  <div class="user-list">
    ${
      accounts
        .map((u) => {
          const attr = `data-id="${esc(u.name)}"`
          return `<div class="user-entry">
        <div><strong>${esc(u.name)}</strong><small>${esc(u.project)}${u.from_env ? ' · 环境变量' : ''}</small></div>
        <span class="role-label" data-role="${u.role}">${roles[u.role][0]}</span>
        <div class="user-tools">${button('set-user', 'Settings2', '编辑账号 · ' + u.name, attr)}
          ${button('set-rotate', 'KeyRound', '重置令牌 · ' + u.name, attr)}
          ${button('set-drop-user', 'Trash2', '删除账号 · ' + u.name, attr)}</div></div>`
        })
        .join('') || empty('KeyRound', '还没有项目账号', '为不同的 Agent 分配独立令牌和项目范围。')
    }
  </div>
  <div class="role-help">${Object.values(roles)
    .map(([title, hint]) => `<div><strong>${title}</strong><span>${hint}</span></div>`)
    .join('')}</div>`
}

export function settingsAction(action, control) {
  const id = control.dataset.id || ''
  if (action === 'access') {
    ui.settingsTab = 'users'
    location.hash = 'settings'
    return
  }
  if (action === 'tab') {
    ui.settingsTab = id
    $('settings-host').dataset.tab = id
    return
  }
  const key = `<input type="hidden" name="original" value="${esc(id)}">`
  const subject = `<div class="target">${icon(action === 'drop-node' ? 'Server' : 'UserRound', 18)}<strong>${esc(id)}</strong></div>`
  switch (action) {
    case 'node': {
      const host = hosts.find((h) => h.name === id)
      return formDialog(
        id ? '编辑节点连接' : '添加宿主机',
        key +
          `
        <label>节点名称<input name="name" pattern="[a-z][a-z0-9\\-]{0,39}" maxlength="40" placeholder="lab-b" required value="${esc(id)}" ${id ? 'readonly' : ''}></label>
        <p class="muted">以小写字母开头，可用数字和短横线。名称用于关联环境和快照。</p>
        <label>节点地址<input type="url" name="url" required placeholder="http://10.0.0.2:8081" value="${esc(host?.url)}"></label>
        <label>节点令牌<input type="password" name="token" autocomplete="new-password" ${id ? 'placeholder="留空保留当前令牌"' : 'required'}></label>
        <p class="muted">${ui.data.demo ? '演示模式使用模拟节点，请勿填写真实令牌。' : '填写附加节点启动时指定的专用令牌。中心须能访问该地址。'}</p>`,
        id ? '保存连接' : '添加宿主机',
        'set-node',
      )
    }
    case 'user': {
      const user = accounts.find((u) => u.name === id)
      return formDialog(
        id ? '编辑项目账号' : '新建项目账号',
        key +
          `
        <label>账号名称<input name="name" required value="${esc(id)}" placeholder="worker-01" ${id ? 'readonly' : ''}></label>
        <label>所属项目<input name="project" value="${esc(user?.project)}" placeholder="shop" required></label>
        <label>角色<select name="role">${Object.entries(roles)
          .map(
            ([name, [role]]) =>
              `<option value="${name}" ${user?.role === name ? 'selected' : ''}>${role}</option>`,
          )
          .join('')}</select></label>
        <p class="muted">${id ? '修改后立即生效，原令牌保持不变。' : '系统会生成一个独立的访问令牌，仅在创建后显示一次。'}</p>`,
        id ? '保存修改' : '创建账号',
        'set-user',
      )
    }
    case 'drop-node':
      return formDialog(
        '移除宿主机',
        key +
          subject +
          '<p>解除中心与此节点的连接。节点上的服务和文件会保留。只有空闲节点可以移除。</p>',
        '移除节点',
        'set-drop-node',
        true,
      )
    case 'rotate':
      return formDialog(
        '重置访问令牌',
        key + subject + '<p>旧令牌会立即失效，使用该账号的客户端需要更新令牌。</p>',
        '重置令牌',
        'set-rotate',
        true,
      )
    case 'drop-user':
      return formDialog(
        '删除项目账号',
        key + subject + '<p>此账号的令牌会立即失效，已有环境和快照由项目运维或管理员继续管理。</p>',
        '删除账号',
        'set-drop-user',
        true,
      )
  }
}

export async function submitSettings(form) {
  if (form.id === 'set-policy') return form.savePolicy()
  const { original, ...values } = Object.fromEntries(new FormData(form))
  const isNode = form.id.endsWith('node')
  const remove = form.id.startsWith('set-drop')
  const endpoint = isNode ? 'settings/nodes' : 'settings/accounts'
  const path = original ? endpoint + '/' + encodeURIComponent(original) : endpoint
  const method = remove ? 'DELETE' : original ? 'PATCH' : 'POST'
  const json = form.id === 'set-rotate' ? { rotate: true } : values
  const result = await api(path, { method, json })
  if (form.isConnected) {
    if (result.token) {
      $('dialog').innerHTML = `<div class="dialog-top"><h2 id="dialog-title">保存访问令牌</h2>
        ${button('dismiss', 'X', '关闭')}</div><div class="form-body">
        <p>请复制 <strong>${esc(result.name)}</strong> 的令牌。关闭后将无法再次查看。</p>
        <div class="code-row"><code id="project-secret">${esc(result.token)}</code>${button('copy', 'Copy', '复制令牌', 'data-id="project-secret"')}</div>
        <p class="muted">在客户端的 Authorization 请求头中使用 Bearer 和此令牌。</p>
        </div><div class="dialog-footer"><button data-act="dismiss" class="primary">已保存</button></div>`
      $('dialog').addEventListener('close', () => $('dialog').replaceChildren(), { once: true })
      $('dialog').querySelector('[data-act=copy]').focus()
    } else {
      $('dialog').close()
      toast(remove ? '已移除' : '已保存')
    }
  }
  if (isNode) ui.settingsNode = remove ? 'local' : values.name.trim()
  await refresh()
  if (ui.page === 'settings' && ui.data) await (isNode ? hostPicker() : accountList())
}
