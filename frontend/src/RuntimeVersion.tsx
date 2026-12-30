import {useEffect, useState} from 'react'
import {Copy, RefreshCw} from 'lucide-react'
import {copyText, request, type Notify} from './shared'

const states = {
  healthy: '计量正常', unhealthy: '计量异常', standby: '网关待命',
  unmetered: '计量关闭', preview: '预览模式',
  unsupported: '旧版网关', unavailable: '网关未连接'
}

interface Version {
  gateway_revision?: string
  console_revision?: string
  gateway_status: keyof typeof states
  server_time?: number
  sample_age_seconds?: number
}

function revision(value: unknown) {
  return typeof value === 'string' && /^[0-9a-f]{40}$/.test(value) ? value : ''
}

export function RuntimeVersion({notify}:{notify:Notify}) {
  const [version, setVersion] = useState<Version>()
  const [pending, setPending] = useState(true)
  const [attempt, retry] = useState(0)
  useEffect(() => {
    let active = true
    setPending(true)
    request<Version>('/api/version').then(value => {
      if(active) setVersion(value && typeof value.gateway_status === 'string' &&
        Object.hasOwn(states, value.gateway_status) ? value : undefined)
    }).catch(() => {
      if(active) setVersion(undefined)
    }).finally(() => {
      if(active) setPending(false)
    })
    const resume = () => { if(!document.hidden) retry(n => n + 1) }
    document.addEventListener('visibilitychange', resume)
    return () => {
      active = false
      document.removeEventListener('visibilitychange', resume)
    }
  }, [attempt])

  const state = version?.gateway_status
  const connected = state !== 'unsupported' && state !== 'unavailable'
  const age = connected ? version?.sample_age_seconds : undefined
  const sample = typeof age === 'number' && Number.isSafeInteger(age) && age >= 0 ? '查询时距采样 '+age+' 秒' : ''
  const at = connected ? version?.server_time : undefined
  const timestamp = typeof at === 'number' && Number.isSafeInteger(at) && at > 0 && at <= 253402300799 ?
    new Date((at + 8*3600)*1000).toISOString().slice(0,19).replace('T',' ') : ''
  const tone = state === 'healthy' ? 'good' : state === 'unhealthy' || state === 'unavailable' ? 'warn' : 'idle'
  const gateway = connected ? revision(version?.gateway_revision) : ''
  const consoleBuild = revision(version?.console_revision)
  const missing = state === 'unsupported' ? '未提供' : state === 'unavailable' ? '无法读取' : '未标记'
  async function copy() {
    if (!state) return
    const text = [
      '网关版本 '+(gateway || missing),
      '控制台版本 '+(consoleBuild || '未标记'),
      states[state],
      timestamp && '北京时间 '+timestamp,
      sample
    ].filter(Boolean).join('\n')
    notify(await copyText(text) ? '已复制版本信息' : '无法访问剪贴板，请手动选择版本号')
  }
  return <section className="panel versions" aria-label="运行版本" aria-busy={pending}>
    <header>
      <h2>运行版本</h2>
      <div className="tools">
        {!pending && version && <button type="button" className="icon" aria-label="复制版本信息" title="复制版本信息" onClick={copy}>
          <Copy size={18}/>
        </button>}
        <button type="button" className="icon" aria-label="刷新运行版本" title="刷新运行版本" disabled={pending} onClick={() => retry(n => n + 1)}>
          <RefreshCw size={18}/>
        </button>
      </div>
    </header>
    {pending ? <p role="status">正在读取版本…</p> : !version ?
      <p role="status">暂时无法读取版本，请稍后重试。</p> : <>
        <dl>
          <dt>网关</dt><dd>{gateway ? <code title={gateway}>{gateway.slice(0,12)}</code> : missing}</dd>
          <dt>控制台</dt><dd>{consoleBuild ? <code title={consoleBuild}>{consoleBuild.slice(0,12)}</code> : '未标记'}</dd>
        </dl>
        <footer>
          <span className={'tag '+tone}>{states[version.gateway_status]}</span>
          {sample && <small>{sample}</small>}
          {timestamp && <small>北京时间 {timestamp.slice(11)}</small>}
        </footer>
      </>}
  </section>
}
