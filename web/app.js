'use strict'
const $ = id => document.getElementById(id)
const icons = {
  lock:'M5 10h14v11H5z M8 10V7a4 4 0 0 1 8 0v3m-4 5v2',
  panel:'M4 4h16a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1M9 4v16',
  search:'M17 10.5a6.5 6.5 0 1 1-13 0 6.5 6.5 0 1 1 13 0 M15 15l5.5 5.5',
  arrow:'M4 12h15m-6-6 6 6-6 6', plus:'M4 12h16M12 4v16',
  close:'M6 6l12 12M6 18 18 6', signout:'M10 4H4v16h6M9 12h12m-5-5 5 5-5 5',
  expand:'M4 9V4h5m6 0h5v5m0 6v5h-5m-6 0H4v-5',
  minimize:'M9 4v5H4m11-5v5h5m0 6h-5v5m-6 0v-5H4',
  reload:'M20 10a8 8 0 1 0-.55 6M20 4v6h-6',
  settings:'M4 7h5m4 0h7M4 17h9m4 0h3M13 7a2 2 0 1 1-4 0 2 2 0 1 1 4 0M17 17a2 2 0 1 1-4 0 2 2 0 1 1 4 0',
  router:'M4 12h16q2 0 2 2v4q0 2-2 2H4q-2 0-2-2v-4q0-2 2-2M5 12V5m14 7V5M6 16h3m6 0h.1m2.9 0h.1',
  pulse:'M2 12h5l3-8 4 16 3-8h5', warning:'M12 8v5m0 3v.1M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0',
  dot:'M16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0'
}
function icon(node,key) {
  node.innerHTML='<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="'+icons[key]+'"/></svg>'
}
document.querySelectorAll('[data-icon]').forEach(el=>icon(el,el.dataset.icon))
document.querySelectorAll('[data-close]').forEach(el=>el.onclick=()=>$(el.dataset.close).close())
function el(tag, cls, text) {
  const item=document.createElement(tag)
  if(cls) item.className=cls
  if(text!==undefined) item.textContent=text
  return item
}
const labels={nikki:'Nikki',mihomo:'Mihomo',openclash:'OpenClash'}
const statuses={online:'在线',denied:'密钥错误',offline:'离线',invalid:'接口异常',checking:'检测中'}
const mobile=matchMedia('(max-width: 760px)')
const seen=new Map()
let user, list=[], active, editing, frame, generation=0, timeout, toastTimer, refreshing=false
let secretOrigin='', inventoryEpoch=0
const sync='BroadcastChannel' in window ? new BroadcastChannel('zashhub-session') : null
function toast(msg) {
  $('toast').hidden=false
  $('toast').textContent=msg
  clearTimeout(toastTimer)
  toastTimer=setTimeout(()=>$('toast').hidden=true,3700)
}
function signOut(message) {
  generation++
  inventoryEpoch++
  user=active=null
  list=[]; seen.clear()
  clearFrame()
  document.querySelectorAll('dialog[open]').forEach(d=>d.close())
  $('desk').hidden=true
  $('welcome').hidden=false
  $('welcomeText').textContent=message || '登录后，在同一页面管理多台 OpenWrt。'
  $('login').hidden=false
  document.title='ZashHub · 路由器控制台'
}
async function api(path,method='GET',body,device) {
  const headers = {}
  if(method!=='GET') headers['X-CSRF-Token']=user.csrfToken
  if(device) headers['If-Match']='"'+device.rev+'"'
  if(body) headers['Content-Type']='application/json'
  const res=await fetch(path,{method,headers,body:body?JSON.stringify(body):undefined,credentials:'same-origin',signal:AbortSignal.timeout(14000)})
  if(res.status===401&&res.headers.has('WWW-Authenticate')){
    signOut('HTTP Basic 验证失败，请检查凭据。')
    $('login').hidden=true
    $('retryStart').hidden=false
    throw Error('HTTP Basic 验证失败')
  }
  if(res.status===401){signOut(user?'登录已过期，请重新登录。':'');throw Error('请重新登录')}
  if(res.status===403&&method!=='GET'){
    user=await api('/api/me')
    throw Error('登录信息已更新，请重新操作')
  }
  const value=await res.json().catch(()=>null)
  if(!res.ok || value===null) throw Error(value?.error || '服务器响应异常，请稍后重试')
  return value
}

function drawer(open) {
  $('desk').classList.toggle('opened',open&&mobile.matches)
  $('desk').classList.toggle('collapsed',!open&&!mobile.matches)
  $('sidebar').inert=!open
  $('work').inert=open&&mobile.matches
}
$('showList').onclick=()=>{drawer(true);$('hideList').focus()}
$('hideList').onclick=$('shade').onclick=()=>{drawer(false);$('showList').focus()}
mobile.onchange=()=>drawer(!mobile.matches)
document.addEventListener('keydown',e=>{
  if(e.key==='Escape' && !document.querySelector('dialog[open]')) {
    if(mobile.matches) drawer(false)
    if($('desk').classList.contains('focus')) focusMode(false)
  }
})
function focusMode(on) {
  $('desk').classList.toggle('focus',on)
  const b=$('expand')
  b.title=on?'退出全屏':'全屏查看'
  b.setAttribute('aria-label',b.title)
  icon(b,on?'minimize':'expand')
  if(on) drawer(false)
  else drawer(!mobile.matches)
}
$('expand').onclick=()=>focusMode(!$('desk').classList.contains('focus'))
$('logout').onclick=async()=>{
  try{await api('/auth/logout','POST');signOut('你已退出控制台。');sync?.postMessage('logout')}catch(e){if(user)toast(e.message)}
}
$('retryStart').onclick=()=>location.reload()
$('create').onclick=()=>openEditor()
$('query').oninput=renderList
$('refresh').onclick=()=>select(active)
$('edit').onclick=$('secondary').onclick=()=>openEditor(active)
$('checkAll').onclick=()=>checkAll(true)

function displayStatus() {
  if(!active)return
  const s=seen.get(active.id)
  const node=$('status')
  node.dataset.state=s?.state || 'checking'
  node.textContent=statuses[node.dataset.state]
  node.title=s?.version ? s.version+' · '+s.ms+' ms' : s?.message || ''
}
function renderList(){
  const q=$('query').value.toLowerCase().trim(), groups=new Map()
  $('total').textContent=list.length
  for(const d of list) {
    if(![d.name,d.url,d.group,d.kind].join(' ').toLowerCase().includes(q))continue
    if(!groups.has(d.group))groups.set(d.group,[])
    groups.get(d.group).push(d)
  }
  const nav=$('devices')
  const frag=document.createDocumentFragment()
  for(const [name,devices] of groups) {
    if(name || groups.size>1)frag.append(el('div','group',name||'未分组'))
    for(const d of devices){
      const row=el('button','device'), status=seen.get(d.id)
      row.dataset.id=d.id
      row.title=d.url+(status?.version?' · '+status.version:'')
      row.setAttribute('aria-current',String(d.id===active?.id))
      const logo=el('span','router'), details=el('div','grow')
      icon(logo,'router')
      const url=new URL(d.url)
      const address=el('small','device-address',url.hostname)
      if(url.port)address.append(el('span','device-port',':'+url.port))
      details.append(el('strong','',d.name),el('small','device-kind',labels[d.kind]),address)
      const light=el('span','light')
      light.dataset.state=status?.state || ''
      light.title=statuses[light.dataset.state] || '尚未检测'
      light.setAttribute('aria-label',light.title)
      row.append(logo,details,light)
      row.onclick=()=>{if(mobile.matches)drawer(false);if(d.id!==active?.id||!frame)select(d)}
      frag.append(row)
    }
  }
  if(!groups.size)frag.append(el('p','none',q?'没有匹配的设备':'还没有添加设备'))
  nav.replaceChildren(frag)
  $('checkAll').disabled=!list.length||refreshing
}
function same(d) {return list.some(v=>v.id===d.id&&v.rev===d.rev)}
async function probe(d){
  let status
  try{status=await api('/api/devices/'+d.id+'/test','POST',null,d)}
  catch(e){status={state:'offline',message:e.message}}
  if(same(d)){
    seen.set(d.id,status)
    const light=$('devices').querySelector('[data-id="'+d.id+'"] .light')
    if(light){light.dataset.state=status.state;light.title=statuses[status.state];light.setAttribute('aria-label',light.title)}
    if(active?.id===d.id)displayStatus()
  }
  return status
}
async function checkAll(manual=false) {
  if(refreshing||!user)return
  refreshing=true;$('checkAll').disabled=true
  $('checkAll').classList.add('busy')
  const queue=list.filter(d=>manual||d.id!==active?.id)
  await Promise.all(Array.from({length:Math.min(4,queue.length)},async()=>{
    while(queue.length&&user){const d=queue.shift();if(same(d))await probe(d)}
  }))
  refreshing=false;$('checkAll').disabled=!list.length
  $('checkAll').classList.remove('busy')
  if(manual&&user)toast('检测完成，'+list.filter(d=>seen.get(d.id)?.state==='online').length+' / '+list.length+' 台在线')
}
function clearFrame(){
  clearTimeout(timeout)
  frame?.remove();frame=null
}
function message(type,title,info,action,handle,edit=false){
  $('message').hidden=false
  $('messageIcon').className=type
  icon($('messageIcon'),type)
  $('messageTitle').textContent=title
  $('messageText').textContent=info
  $('mainAction').hidden=!action
  $('mainAction').textContent=action||''
  $('mainAction').onclick=handle||null
  $('secondary').hidden=!edit
}
async function select(d) {
  const token=++generation
  clearFrame()
  active=d
  $('actions').hidden=!d
  $('current').textContent=d?.name||'设备面板'
  $('kind').textContent=d?labels[d.kind]:''
  $('status').hidden=!d
  document.title=(d?d.name+' · ':'')+'ZashHub'
  if(!d){
    focusMode(false)
    renderList()
    message('router','接入第一台路由器','粘贴 Zashboard 面板链接，或填写服务器可访问的控制地址。','添加设备',()=>openEditor())
    return
  }
  if(mobile.matches)drawer(false)
  try{sessionStorage.setItem('selected',d.id)}catch{}
  seen.set(d.id,{state:'checking'})
  renderList();displayStatus()
  message('reload','正在连接 '+d.name,'正在验证设备控制接口。')
  const status=await probe(d)
  if(generation!==token||!same(d))return
  if(status.state!=='online'){
    message('warning',statuses[status.state],status.message,'重试',()=>select(d),true)
    return
  }
  $('messageText').textContent='正在加载 Zashboard…'
  frame=el('iframe')
  frame.title=d.name+' · Zashboard'
  frame.allow='clipboard-write; clipboard-read; fullscreen'
  frame.src='/panel/'+d.id+'/'+d.rev+'/?label='+encodeURIComponent(d.name)+'#/proxies'
  frame.className='pending'
  $('stage').append(frame)
  timeout=setTimeout(()=>{
    if(token!==generation)return
    clearFrame()
    message('warning','面板加载超时','请检查服务器连接，或刷新控制台重新登录。','重新连接',()=>select(d),true)
  },18000)
}
window.addEventListener('message',e=>{
  const m=e.data
  if(e.origin!==location.origin || !frame || e.source!==frame.contentWindow || m?.from!=='zash-panel'||m.id!==active?.id||m.rev!==active.rev)return
  if(m.state==='ready'){
    clearTimeout(timeout)
    frame.className=''
    $('message').hidden=true
  }
})

function openEditor(d) {
  editing=d
  secretOrigin=''
  $('deviceForm').reset()
  $('deviceName').value=d?.name||''
  $('address').value=d?.url||''
  $('group').value=d?.group||''
  $('deviceKind').value=d?.kind||'nikki'
  $('editHeading').textContent=d?'编辑设备':'添加设备'
  $('secret').placeholder=d?.hasSecret?'留空保留原密钥':'未设置密钥时可留空'
  $('secret').disabled=false
  $('clearRow').hidden=!d?.hasSecret
  $('remove').hidden=!d
  $('formError').hidden=true
  $('addressHint').textContent='可粘贴完整面板链接，自动提取控制地址和密钥。地址需从服务器可达。'
  $('groups').replaceChildren(...Array.from(new Set(list.map(d=>d.group).filter(Boolean)),name=>new Option(name,name)))
  $('editor').showModal()
  $('deviceName').focus()
}
$('editor').onclose=()=>{$('secret').value='';$('address').value='';secretOrigin=''}
$('secret').oninput=()=>{
  try{secretOrigin=parseAddress($('address').value).url}catch{secretOrigin=''}
}
$('clearSecret').onchange=()=>{
  $('secret').disabled=$('clearSecret').checked
  if($('clearSecret').checked)$('secret').value=''
}
function parseAddress(raw) {
  let value=raw.trim()
  const md=value.match(/^\[.*\]\((https?:\/\/.+)\)$/i)
  if(md)value=md[1]
  const hasScheme=/^https?:\/\//i.test(value)
  const url=new URL(hasScheme?value:'http://'+value)
  if(!['http:','https:'].includes(url.protocol)||url.username||url.password)throw Error()
  const params=new URLSearchParams(url.search.replace(/\+/g,'%2B'))
  const idx=url.hash.indexOf('?')
  if(idx>=0)new URLSearchParams(url.hash.slice(idx+1).replace(/\+/g,'%2B')).forEach((v,k)=>params.set(k,v))
  const hostname=params.get('hostname')||params.get('host')
  const port=params.get('port')
  if(hostname&&/[\s\\@/#?]/.test(hostname))throw Error()
  if(port&&(!/^\d+$/.test(port)||+port<1||+port>65535))throw Error()
  if(params.get('secondaryPath'))throw Error('请填写可直接访问的控制端口，暂不支持二级路径。')
  if(!hostname&&!/^\/(ui\/?)?$/i.test(url.pathname))throw Error()
  const proto=params.get('protocol')||url.protocol.slice(0,-1)
  if(!['http','https'].includes(proto))throw Error()
  const endpoint=new URL(proto+'://'+(hostname||url.hostname))
  if(endpoint.username||endpoint.password||endpoint.pathname!=='/')throw Error()
  endpoint.port=port||endpoint.port||url.port||(!hasScheme?'9090':'')
  return {url:endpoint.origin,secret:params.get('secret')}
}
function importLink(raw) {
  const parsed=parseAddress(raw)
  $('address').value=parsed.url
  if(parsed.secret!==null){
    secretOrigin=parsed.url
    $('clearSecret').checked=!!editing?.hasSecret&&!parsed.secret
    $('secret').disabled=$('clearSecret').checked
    $('secret').value=parsed.secret
    $('addressHint').textContent=parsed.secret?'已提取地址和密钥。请确认控制地址是服务器可访问的目标。':'链接中的密钥为空，请确认此设备是否无需密钥。'
  } else if($('secret').value && secretOrigin && secretOrigin!==parsed.url) {
    $('secret').value=''
    secretOrigin=''
    $('addressHint').textContent='地址已更改，原输入的密钥已清空。请重新填写。'
    throw Error('地址已更改，请重新填写该设备的密钥。')
  }
}
$('address').addEventListener('paste',e=>{
  const raw=e.clipboardData?.getData('text')||''
  if(!/[?#\[]/.test(raw))return
  e.preventDefault()
  try{importLink(raw);$('formError').hidden=true}catch(err){$('formError').textContent=err.message.startsWith('地址已更改')?err.message:'链接格式无效，请手动填写控制地址和密钥。';$('formError').hidden=false}
})
$('address').onchange=()=>{if(/[?#]/.test($('address').value)){try{importLink($('address').value)}catch{}}}
$('deviceForm').onsubmit=async e=>{
  e.preventDefault()
  const d=editing
  $('save').disabled=true;$('formError').hidden=true
  try{
    try{importLink($('address').value)}catch(err){throw Error(err.message.startsWith('地址已更改')?err.message:'请填写有效的控制地址，例如 http://100.80.0.8:9090')}
    const body={name:$('deviceName').value.trim(),url:$('address').value,kind:$('deviceKind').value,group:$('group').value.trim()}
    if($('clearSecret').checked)body.secret=''
    else if($('secret').value)body.secret=$('secret').value
    const saved=await api('/api/devices'+(d?'/'+d.id:''),d?'PUT':'POST',body,d)
    inventoryEpoch++
    sync?.postMessage('changed')
    if(d)list=list.map(x=>x.id===saved.id?saved:x)
    else list.push(saved)
    $('editor').close();$('query').value=''
    select(saved)
  }catch(err){$('formError').textContent=err.message;$('formError').hidden=false}
  finally{$('save').disabled=false}
}
$('remove').onclick=()=>{
  $('explain').textContent='从控制台移除「'+editing.name+'」并删除已保存的密钥。路由器上的设置不会改变。'
  $('confirm').showModal()
}
$('confirmForm').onsubmit=async e=>{
  e.preventDefault()
  $('confirmDelete').disabled=true
  const d=editing
  try{
    await api('/api/devices/'+d.id,'DELETE',null,d)
    inventoryEpoch++
    sync?.postMessage('changed')
    list=list.filter(x=>x.id!==d.id);seen.delete(d.id)
    $('confirm').close();$('editor').close()
    $('query').value=''
    select(list[0])
  }catch(err){$('confirm').close();$('formError').textContent=err.message;$('formError').hidden=false}
  finally{$('confirmDelete').disabled=false}
}

async function init() {
  try{
    user=await api('/api/me')
    list=await api('/api/devices')
    $('mode').textContent=({basic:'HTTP Basic',none:'未启用认证'})[user.mode]||'Authentik'
    $('logout').hidden=user.mode!=='oidc'
    $('user').textContent=user.name
    $('avatar').textContent=Array.from(user.name)[0].toUpperCase()
    $('welcome').hidden=true;$('desk').hidden=false
    drawer(!mobile.matches)
    let last
    try{last=sessionStorage.getItem('selected')}catch{}
    select(list.find(d=>d.id===last)||list[0])
    checkAll()
  }catch(err){
    if(!$('login').hidden||!$('retryStart').hidden)return
    $('welcomeText').textContent='无法读取控制台，请检查服务器和反向代理。'
    $('retryStart').hidden=false
  }
}
async function reconcile(periodic=false){
  if(!user||$('editor').open)return
  const epoch=++inventoryEpoch
  try{
    const me=await api('/api/me')
    if(epoch!==inventoryEpoch||!user)return
    user=me
    const next=await api('/api/devices')
    if(!user||epoch!==inventoryEpoch)return
    if(JSON.stringify(next)!==JSON.stringify(list)){
      for(const d of next)if(!same(d))seen.delete(d.id)
      list=next
      if(!active||!same(active)){
        const changed=list.find(d=>d.id===active?.id)
        select(null)
        if(list.length){
          message('router',changed?'设备配置已更改':'请选择设备',changed?'目标或密钥已在其他页面更新。确认后重新连接。':'设备列表已更新，请重新选择要操作的路由器。',
            changed?'重新连接':'选择设备',()=>changed&&same(changed)?select(changed):drawer(true))
        }
      }else renderList()
    }
    if(periodic&&active&&frame&&!refreshing)await probe(active)
    if(periodic)checkAll()
  }catch{}
}
if(sync)sync.onmessage=e=>{
  if(e.data==='logout')signOut('你已在其他页面退出。')
  else reconcile()
}
document.addEventListener('visibilitychange',()=>{if(!document.hidden)reconcile()})
setInterval(()=>{if(!document.hidden)reconcile(true)},45000)
init()
