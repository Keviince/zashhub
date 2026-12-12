// Install before the upstream bundle. The server authorizes each operation.
// Each document gets exactly one backend. Preferences are namespaced by device.
(() => {
  const [, , id, rev] = location.pathname.split('/')
  if (!/^[0-9a-f]{32}$/.test(id) || !/^[0-9a-f]{24}$/.test(rev)) throw Error('无效的设备路径')
  const prefix = 'zash/' + id + '/'
  const api = '/r/' + id + '/' + rev
  const backend = {
    type: 'clash', protocol: location.protocol.slice(0, -1), host: location.hostname,
    port: location.port || (location.protocol === 'https:' ? '443' : '80'),
    secondaryPath: api, password: '', uuid: id,
    label: new URLSearchParams(location.search).get('label') || 'Mihomo'
  }
  const fixed = new Map([
    ['setup/api-list', JSON.stringify([backend])], ['setup/active-uuid', id]
  ])
  const native = window.localStorage
  const keys = () => Object.keys(native).filter(k => k.startsWith(prefix)).map(k => k.slice(prefix.length))
  const scoped = {
    getItem(key) { return fixed.get(key) ?? native.getItem(prefix + key) },
    setItem(key, value) { if (!fixed.has(key)) native.setItem(prefix + key, String(value)) },
    removeItem(key) { if (!fixed.has(key)) native.removeItem(prefix + key) },
    get length() { return keys().length + fixed.size },
    key(index) { return [...fixed.keys(), ...keys()][index] ?? null },
    clear() { keys().forEach(k => native.removeItem(prefix + k)) }
  }
  Object.defineProperty(window, 'localStorage', { value: new Proxy(scoped, {
    get(t, k) { return k in t ? t[k] : t.getItem(k) ?? undefined },
    set(t, k, v) { t.setItem(k, v); return true },
    deleteProperty(t, k) { t.removeItem(k); return true },
    ownKeys() { return [...fixed.keys(), ...keys()] },
    getOwnPropertyDescriptor(t, k) {
      if (t.getItem(k) != null) return { enumerable: true, configurable: true, value: t.getItem(k) }
    }
  }) })
  if (!scoped.getItem('config/language')) scoped.setItem('config/language','zh-CN')
  // Keep the embedded UI on this controller if the upstream backend editor
  // is used. Other tabs and previously saved panel URLs must never be targets.
  const permitted = url => {
    const u = new URL(url, location.href)
    const protocol = u.protocol.replace('ws', 'http')
    return protocol === location.protocol && u.host === location.host &&
      (u.pathname === api || u.pathname.startsWith(api + '/') || u.pathname.startsWith(location.pathname))
  }
  const open = XMLHttpRequest.prototype.open
  XMLHttpRequest.prototype.open = function(method, url, ...rest) {
    if (!permitted(url)) throw Error('请在 ZashHub 中切换设备')
    return open.call(this, method, url, ...rest)
  }
  const fetchOriginal = window.fetch.bind(window)
  window.fetch = (request, options) => {
    const url = request instanceof Request ? request.url : String(request)
    // The embedded release is updated by replacing this application only.
    if (url === 'https://api.github.com/repos/Zephyruso/zashboard/releases/latest')
      return Promise.resolve(Response.json({tag_name:'v3.30.0'}))
    return permitted(url) ? fetchOriginal(request, options) : Promise.reject(Error('请在 ZashHub 中切换设备'))
  }
  window.WebSocket = new Proxy(window.WebSocket, {
    construct(target, args) {
      if (!permitted(args[0])) throw Error('设备路径不匹配')
      return Reflect.construct(target, args)
    }
  })
  const notify = state => parent.postMessage({ from: 'zash-panel', state, id, rev }, location.origin)
  window.addEventListener('DOMContentLoaded', () => {
    const root = document.getElementById('app')
    const observer = new MutationObserver(ready)
    function ready() {
      if (root.childElementCount > 0 && root.textContent.trim()) {
        observer.disconnect()
        notify('ready')
      }
    }
    observer.observe(root, { childList: true, subtree: true })
    ready()
  })
})()
