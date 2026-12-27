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

export async function openConsole(job, takeover = false) {
  const dialog = document.getElementById('vm-console')
  const base = takeover ? 'machines/' + job.id + '/console/' : 'images/jobs/' + job.id + '/'
  const headers = {}
  if (takeover) {
    const { session } = await api(base + 'open', { method: 'POST' })
    headers['X-DevHub-Console'] = session
  }
  dialog.innerHTML = `<div class="dialog-top">
    <h2 id="console-title">${icon('Monitor', 19)}${esc(job.name)}</h2>
    <div class="image-actions"><button class="outline" id="console-record" disabled>开始录屏</button><button class="outline" id="console-cad">Ctrl + Alt + Del</button>
    ${button('', 'Maximize2', '切换全屏', 'id="console-full"')}
    ${button('', 'X', '退出桌面', 'id="console-close"')}</div>
  </div>
  <div class="console-screen"><img tabindex="0" alt="虚拟机屏幕" draggable="false" hidden></div>
  <p class="muted" role="status">正在连接桌面…</p>`
  const img = dialog.querySelector('img')
  const status = dialog.querySelector('[role="status"]')
  const down = new Set()
  const held = new Map()
  const record = dialog.querySelector('#console-record')
  const canvas = document.createElement('canvas')
  const supported = globalThis.MediaRecorder?.isTypeSupported('video/webm') && canvas.captureStream
  record.hidden = !supported
  let recorder, recordTimer
  const draw = () => {
    if (!img.naturalWidth) return
    const ctx = canvas.getContext('2d')
    ctx.drawImage(img, 0, 0, canvas.width, canvas.height)
  }
  img.onload = () => {
    if (recorder) draw()
    else record.disabled = false
  }
  const stopRecording = () => {
    if (recorder?.state === 'recording') recorder.stop()
    clearTimeout(recordTimer)
  }
  record.onclick = () => {
    img.focus()
    if (recorder) return stopRecording()
    canvas.width = img.naturalWidth
    canvas.height = img.naturalHeight
    const stream = canvas.captureStream(4)
    const parts = []
    try {
      recorder = new MediaRecorder(stream, { mimeType: 'video/webm', videoBitsPerSecond: 2000000 })
      recorder.ondataavailable = (event) => {
        if (event.data.size) parts.push(event.data)
      }
      recorder.onstop = () => {
        stream.getTracks().forEach((t) => t.stop())
        clearTimeout(recordTimer)
        recorder = null
        record.textContent = '开始录屏'
        record.classList.remove('recording')
        if (!parts.length) return
        const a = document.createElement('a')
        a.href = URL.createObjectURL(new Blob(parts, { type: 'video/webm' }))
        a.download = 'devhub-' + job.id + '-' + Date.now() + '.webm'
        a.click()
        setTimeout(() => URL.revokeObjectURL(a.href), 1000)
      }
      recorder.start(1000)
      draw()
      record.textContent = '停止并下载'
      record.classList.add('recording')
      // 每段最多五分钟，避免长时间接管时占满浏览器内存。
      recordTimer = setTimeout(stopRecording, 300000)
    } catch (error) {
      stream.getTracks().forEach((t) => t.stop())
      recorder = null
      status.textContent = error.message
    }
  }
  let timer,
    current,
    sequence = Promise.resolve(),
    move
  const send = (json) => {
    // 同一时间只发出一次输入请求，保持按键和鼠标事件的顺序。
    sequence = sequence
      .then(() => api(base + 'input', { method: 'POST', json, headers }))
      .catch((e) => {
        status.textContent = e.message
      })
  }
  const release = () => {
    for (const key of down) send({ type: 'key', key, down: false })
    down.clear()
    for (const p of held.values()) send({ ...p, down: false })
    held.clear()
  }
  async function frame() {
    if (!img.isConnected || !dialog.open) return
    if (!document.hidden) {
      try {
        const blob = await api(base + 'frame', { binary: true, headers })
        if (!img.isConnected || !dialog.open) return
        if (current) URL.revokeObjectURL(current)
        img.src = current = URL.createObjectURL(blob)
        if (img.hidden) {
          img.hidden = false
          img.focus()
        }
        status.textContent = recorder
          ? '正在录制此窗口的画面，最长 5 分钟。关闭后自动下载。'
          : takeover
            ? '已经接管桌面。点击画面后可操作键鼠，关闭窗口后交还给 Agent。'
            : '点击画面后可操作键盘和鼠标。关闭窗口后，任务会继续。'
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
  img.onblur = img.onpointercancel = release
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
    const button = ['left', 'middle', 'right'][e.button]
    if (!button) return
    const pointer = { ...point(e), button, down: e.type === 'pointerdown' }
    if (pointer.down) held.set(button, pointer)
    else held.delete(button)
    send(pointer)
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
      stopRecording()
      if (takeover) sequence.then(() => api(base + 'close', { method: 'POST', headers })).catch(() => {})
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
