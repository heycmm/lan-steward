export interface Device {
  ip:string
  name:string
  mac:string
  online:boolean
  managed:boolean
  seen:number
  source:string
}

export type Notify = (message:string) => void

// The private HTTP console may not have access to the Clipboard API.
export async function copyText(value:string):Promise<boolean> {
  try {
    if (navigator.clipboard) {
      await navigator.clipboard.writeText(value)
      return true
    }
  } catch { /* fall back to a user-initiated selection */ }
  const field = document.createElement('textarea')
  field.value = value
  field.readOnly = true
  field.style.position = 'fixed'
  field.style.opacity = '0'
  const host = document.querySelector('dialog[open]') || document.body
  const focused = document.activeElement as HTMLElement | null
  host.append(field)
  field.select()
  try { return document.execCommand('copy') }
  catch { return false }
  finally { field.remove(); focused?.focus() }
}

async function fetchData<T>(path:string, init:RequestInit):Promise<T> {
  const ctrl=new AbortController()
  const timer=window.setTimeout(()=>ctrl.abort(),path==='/api/advise'?35000:16000)
  try {
    const response=await fetch(path,{...init,credentials:'same-origin',cache:'no-store',signal:ctrl.signal})
    if(!response.ok) {
      if(response.status===401 && path!=='/auth/login') window.dispatchEvent(new Event('session-ended'))
      const text=await response.text()
      if(response.headers.get('content-type')?.includes('application/json')) {
        const err=JSON.parse(text) as {error?:string}
        throw new Error(err.error || '请求失败，状态码 '+response.status)
      }
      throw new Error(text.trim().slice(0,200) || '请求失败，状态码 '+response.status)
    }
    return await response.json() as T
  } finally {
    window.clearTimeout(timer)
  }
}
export function request<T>(path:string):Promise<T> { return fetchData<T>(path,{method:'GET'}) }
export function post<T>(path:string, data:unknown):Promise<T> {
  return fetchData<T>(path,{method:'POST',headers:{'Content-Type':'application/json','X-LAN-Steward':'1'},body:JSON.stringify(data)})
}
export const message=(e:unknown):string=>e instanceof Error ? e.message : '未能连接网关，请检查网络'
export const fmt=(value:number):string=>value.toLocaleString('zh-CN')
export const duration=(sec:number):string=>[Math.floor(sec/3600),Math.floor(sec%3600/60),Math.floor(sec%60)].map(n=>String(Math.max(n,0)).padStart(2,'0')).join(':')
export const dateTime=(sec:number):string=>new Date(sec*1000).toLocaleString('zh-CN',{timeZone:'Asia/Shanghai',hour12:false,month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit'})
