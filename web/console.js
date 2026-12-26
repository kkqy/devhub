import { api } from './app.js'
import { esc, icon, button } from './view.js'

// 浏览器物理键位与 QEMU qcode 的对应关系。输入法由虚拟机管理。
const keys = {
  Backspace: 'backspace',
  Tab: 'tab',
  Enter: 'ret',
  Escape: 'esc',
  Space: 'spc',
  CapsLock: 'caps_lock',
  ShiftLeft: 'shift',
  ShiftRight: 'shift_r',
  ControlLeft: 'ctrl',
  ControlRight: 'ctrl_r',
  AltLeft: 'alt',
  AltRight: 'alt_r',
  MetaLeft: 'meta_l',
  MetaRight: 'meta_r',
  ContextMenu: 'menu',
  ArrowLeft: 'left',
  ArrowRight: 'right',
  ArrowDown: 'down',
  ArrowUp: 'up',
  Home: 'home',
  End: 'end',
  PageUp: 'pgup',
  PageDown: 'pgdn',
  Insert: 'insert',
  Delete: 'delete',
  Minus: 'minus',
  Equal: 'equal',
  BracketLeft: 'bracket_left',
  BracketRight: 'bracket_right',
  Backslash: 'backslash',
  Semicolon: 'semicolon',
  Quote: 'apostrophe',
  Backquote: 'grave_accent',
  Comma: 'comma',
  Period: 'dot',
  Slash: 'slash',
  NumLock: 'num_lock',
  NumpadEnter: 'kp_enter',
  NumpadDivide: 'kp_divide',
  NumpadMultiply: 'kp_multiply',
  NumpadAdd: 'kp_add',
  NumpadSubtract: 'kp_subtract',
  NumpadDecimal: 'kp_decimal',
}
for (let i = 0; i < 10; i++) {
  keys['Digit' + i] = String(i)
  keys['Numpad' + i] = 'kp_' + i
}
for (let i = 1; i <= 12; i++) keys['F' + i] = 'f' + i
for (const c of 'ABCDEFGHIJKLMNOPQRSTUVWXYZ') keys['Key' + c] = c.toLowerCase()

export function openConsole(job) {
  const dialog = document.getElementById('vm-console')
  const base = 'images/jobs/' + job.id + '/'
  dialog.innerHTML = `<div class="dialog-top">
    <h2 id="console-title">${icon('Monitor', 19)}${esc(job.name)}</h2>
    <div class="image-actions"><button class="outline" id="console-cad">Ctrl + Alt + Del</button>
    ${button('', 'Maximize2', '切换全屏', 'id="console-full"')}
    ${button('', 'X', '退出桌面', 'id="console-close"')}</div>
  </div>
  <div class="console-screen"><img tabindex="0" alt="Windows 安装桌面" draggable="false" hidden></div>
  <p class="muted" role="status">正在连接桌面…</p>`
  const img = dialog.querySelector('img')
  const status = dialog.querySelector('[role="status"]')
  const down = new Set()
  let timer,
    current,
    sequence = Promise.resolve(),
    move
  const send = (json) => {
    // 同一时间只发出一次输入请求，保持按键和鼠标事件的顺序。
    sequence = sequence
      .then(() => api(base + 'input', { method: 'POST', json }))
      .catch((e) => {
        status.textContent = e.message
      })
  }
  const release = () => {
    for (const key of down) send({ type: 'key', key, down: false })
    down.clear()
  }
  async function frame() {
    if (!img.isConnected || !dialog.open) return
    if (!document.hidden) {
      try {
        const blob = await api(base + 'frame', { binary: true })
        if (!img.isConnected || !dialog.open) return
        if (current) URL.revokeObjectURL(current)
        img.src = current = URL.createObjectURL(blob)
        if (img.hidden) {
          img.hidden = false
          img.focus()
        }
        status.textContent = '点击画面后可操作键盘和鼠标。关闭窗口后，任务会继续。'
      } catch (e) {
        status.textContent = e.message
      }
    }
    timer = setTimeout(frame, document.hidden ? 1200 : 350)
  }
  img.onkeydown = img.onkeyup = (e) => {
    const key = keys[e.code]
    if (!key) return
    e.preventDefault()
    if (e.type === 'keydown') {
      if (e.repeat) return
      down.add(key)
    } else down.delete(key)
    send({ type: 'key', key, down: e.type === 'keydown' })
  }
  img.onblur = release
  img.oncontextmenu = (e) => e.preventDefault()
  function point(e) {
    const rect = img.getBoundingClientRect()
    const scale = (value) => Math.max(0, Math.min(32767, Math.round(32767 * value)))
    return {
      type: 'pointer',
      x: scale((e.clientX - rect.left) / rect.width),
      y: scale((e.clientY - rect.top) / rect.height),
    }
  }
  img.onpointermove = (e) => {
    if (move) return
    move = setTimeout(() => {
      move = 0
      send(point(e))
    }, 60)
  }
  img.onpointerdown = img.onpointerup = (e) => {
    e.preventDefault()
    clearTimeout(move)
    move = 0
    if (e.type === 'pointerdown') {
      img.focus()
      img.setPointerCapture(e.pointerId)
    }
    send({ ...point(e), button: ['left', 'middle', 'right'][e.button], down: e.type === 'pointerdown' })
  }
  img.onwheel = (e) => {
    e.preventDefault()
    const event = { ...point(e), button: e.deltaY < 0 ? 'wheel-up' : 'wheel-down' }
    send({ ...event, down: true })
    send({ ...event, down: false })
  }
  dialog.querySelector('#console-cad').onclick = () => {
    send({ type: 'ctrl-alt-del' })
    img.focus()
  }
  const full = dialog.querySelector('#console-full')
  full.hidden = !document.fullscreenEnabled
  full.onclick = async () => {
    if (document.fullscreenElement) await document.exitFullscreen()
    else await dialog.querySelector('.console-screen').requestFullscreen()
    img.focus()
  }
  dialog.querySelector('#console-close').onclick = () => dialog.close()
  dialog.addEventListener(
    'close',
    () => {
      release()
      clearTimeout(timer)
      clearTimeout(move)
      if (current) URL.revokeObjectURL(current)
      dialog.replaceChildren()
    },
    { once: true },
  )
  dialog.showModal()
  frame()
}
