import {useState} from 'react'
import {Check, ChevronDown, ChevronRight, Laptop, Pencil, Router, Search, Server, ShieldCheck, X} from 'lucide-react'
import {DeviceTarget,deviceLink,policyLink} from './DeviceTarget'
import type {Item,Snapshot} from './Quotas'
export type {Snapshot} from './Quotas'
import {request,post,message,dateTime,duration,fmt,type Device,type Notify} from './shared'
import {todaySeconds} from './timePlan'

interface Row{category:string;queries:number;refused:number;until:number}
export interface State{
  native_clients?:string[]
  lan_access?:boolean
  client:string;clients:string[];upstream:string;dns:string;rows:Row[];warning:string
  demo:boolean;preview:boolean;revision:number;blocked:string[]|null;mapped:number
}
export interface Inventory{gateway:string;captured:number;devices:Device[]}
export const total=(rows:Row[]):number=>rows.reduce((v,r)=>v+r.queries,0)
const label=(d:Device):string=>d.name||'未命名设备'
type ComparisonProps={items:Item[];devices:Device[];now:number;ordinals:Map<string,string>;observe:boolean}
export function UsageComparison({items,devices,now,ordinals,observe}:ComparisonProps){
  const [visible,show]=useState(5)
  const rows=items.map(i=>{
    const ip=i.policy.clients[0]
    const name=devices.find(d=>d.ip===ip)?.name||ip
    const ordinal=ordinals.get(i.policy.id)
    const seconds=todaySeconds(i,now)
    return {id:i.policy.id,href:policyLink(ip,i.policy.id),title:[name,ordinal].filter(Boolean).join(' · '),seconds,
      note:i.conflict?'归属冲突':seconds===null?'待核对':!i.policy.enabled?'已停用':''}
  }).sort((a,b)=>(b.seconds??-1)-(a.seconds??-1))
  const top=rows[0]?.seconds??0
  const scale=[60,300,600,900,1800,3600,7200,10800,14400,21600,43200,86400].find(n=>n>=top)!
  return <section className="panel usage-chart" aria-label={observe?'今日网络活跃':'今日用时'}>
    <h2>{observe?'今日网络活跃':'今日用时'}</h2>
    {rows.some(row=>row.seconds!==null)&&<div className="usage-axis" aria-hidden><small>0</small><small>{scale>=3600?scale/3600+' 小时':scale/60+' 分钟'}</small></div>}
    {rows.slice(0,visible).map(row=><a className="usage-row" key={row.id} href={row.href}>
      <span><strong>{row.title}</strong>{row.note&&<small>{row.note}</small>}
        {row.seconds!==null&&<b>{duration(row.seconds)}</b>}<ChevronRight size={16} aria-hidden/></span>
      {row.seconds!==null&&<span className="usage-track" aria-hidden><i style={{width:row.seconds/scale*100+'%'}}/></span>}
    </a>)}
    {rows.length>visible&&<button onClick={()=>show(n=>n+5)}>查看更多</button>}
  </section>
}

export function Network({state:st,quota:q,devices,gateway}:{state:State;quota:Snapshot;devices:Device[];gateway:string}){
  const native=!!st.native_clients?.includes(st.client)||q.policies.some(x=>x.native&&x.policy.clients.includes(st.client));
  const categories=[...(st.rows||[])].sort((a,b)=>b.queries-a.queries);
  const dns=total(categories),refused=categories.reduce((n,v)=>n+v.refused,0);
  const path=native?[{icon:Laptop,title:'终端',ip:st.client},{icon:Router,title:'主路由',ip:'爱快'}]:[{icon:Laptop,title:'当前设备',ip:st.client},{icon:Router,title:'旁路网关',ip:gateway},{icon:Server,title:'下一跳',ip:st.upstream}];
  const inspection=q.inspection
  const bound=q.policies.some(i=>i.policy.clients.includes(st.client)&&i.native)
  const lastSample=native?Math.max(0,...q.policies.filter(i=>i.policy.clients.includes(st.client)).map(i=>i.native?.last_sample??0)):q.last_sample
  return <div className="stack">
    <header className="heading"><h1>网络详情</h1>
      {devices.length>0&&<DeviceTarget page="network" devices={devices} client={st.client}/>}
    </header>
    {(st.warning||q.error)&&<div role="alert">{[st.warning,q.error].filter(Boolean).join(' · ')}</div>}
    <div className="overview">
        <section className="flowcard">
          <div className="between"><h2>{st.demo||st.preview?'预览路径':'转发路径'}</h2></div>
          <div className="path">{path.map(({icon:Icon,title,ip})=><div key={title}><span><Icon size={26}/></span><small>{title}</small><b>{ip||'未配置'}</b></div>)}</div>
          <footer><ShieldCheck size={17}/>{native?'实际下一跳和终端 DNS 需在路由器与设备上核对。':'DNS 上游 '+(st.dns||'未配置')}</footer>
          <small>{native&&!bound?'未读到绑定规则':!native&&q.meter==='off'?'流量采集已关闭。':
            (native?'':q.meter==='ebpf'?'eBPF · ':'数据包采样 · ')+'最近采样 '+(lastSample?dateTime(lastSample):'暂无')}</small>
        </section>
        {!native&&<section className="panel traffic">
            <h2>今日 DNS 活动</h2>
            <div className="stats">{[['查询次数',dns],['已拒绝查询',refused],['可匹配应用',st.mapped],['手动拦截应用',st.blocked?.length||0]].map(([k,v])=><div key={k}><small>{k}</small><strong>{fmt(+v)}</strong></div>)}</div>
            {categories.filter(c=>c.queries).slice(0,6).map(c=><div className="hist" key={c.category}><span>{c.category||'未分类'}</span><div><i style={{width:c.queries/categories[0].queries*100+'%'}}/></div><b>{fmt(c.queries)}</b></div>)}
        </section>}
    </div>
    {!native&&(inspection?.enabled||q.local_session_mode&&q.local_session_mode!=='off'||q.local_connection_only)&&
    <section className="panel network-meter">
      {inspection?.enabled&&<p>nDPI {inspection.ready?'已就绪':'未就绪'} · 已识别 {fmt(inspection.identified)} 条 · 跟踪 {fmt(inspection.tracked)} 条 · 限制 {fmt(inspection.denied)} 条</p>}
      {q.local_session_mode&&q.local_session_mode!=='off'&&<p>本地会话 · {q.local_session_mode==='compare'?'只做对照':'估算扣时'}</p>}
      {q.local_connection_only&&<p>只统计已识别连接的活跃流量，DNS 查询不计时。</p>}
    </section>}
  </div>
}

export function Devices({devices,captured,refresh,notify,lanAccess,nativeClients,observeOnly}:{devices:Device[];observeOnly?:boolean;nativeClients:string[];lanAccess:boolean;captured:number;refresh:()=>void;notify:Notify}){
  const [query,search]=useState(''), [choice,setFilter]=useState<'all'|'managed'|'ordinary'>('all'),[editing,edit]=useState(''),[draft,change]=useState(''),[busy,setBusy]=useState(false)
  const [expanded,expand]=useState('')
  const tabs={all:'全部',managed:lanAccess?'受管':'已接入',ordinary:lanAccess?'未受管':'未接入'}
  const mixed=devices.some(d=>d.managed)&&devices.some(d=>!d.managed)
  const filter=mixed?choice:'all'
  const term=query.trim().toLowerCase()
  const found=devices.filter(d=>(filter==='all'||(filter==='managed'?d.managed:!d.managed))&&([d.ip,d.name,d.mac].join(' ').toLowerCase().includes(term)||d.mac.replace(/:/g,'').toLowerCase().includes(term.replace(/[:-]/g,''))))
  async function save(ip:string){
    setBusy(true)
    try{
      await post('/admin/devices/rename',{ip,name:draft.trim()})
      const list=await request<Inventory>('/admin/devices')
      if(draft.trim()&&list.devices.find(x=>x.ip===ip)?.name!==draft.trim())throw new Error('保存后名称不一致，请重新核对')
      edit('');notify(draft.trim()?'已保存本地名称':'已恢复原名');refresh()
    }catch(e){notify(message(e))}finally{setBusy(false)}
  }
  return <div className="stack">
    <header className="heading"><div><h1>设备</h1>{(term||filter!=='all')&&<p>找到 {found.length} 台，共 {devices.length} 台</p>}</div></header>
    <section className="panel directory">
      <div className="between searchbar">
        <div className="input"><Search/><input type="search" aria-label="搜索设备" placeholder="搜索名称、IP 或 MAC" value={query} onChange={e=>search(e.target.value)}/></div>
        {mixed&&<div className="tabs">{(['all','managed','ordinary'] as const).map(v=><button key={v} aria-pressed={filter===v} onClick={()=>setFilter(v)}>{tabs[v]}</button>)}</div>}
      </div>
      {found.map(d=><div className="device" key={d.ip}>
        <button className="device-toggle" aria-label={label(d)+' · 设备详情 '+d.ip} aria-expanded={expanded===d.ip}
          disabled={busy} onClick={()=>{expand(expanded===d.ip?'':d.ip);edit('')}}>
          <span className="device-name"><span className="device-icon"><Laptop size={21}/></span>
            <span><strong>{label(d)}</strong>{label(d)!==d.ip&&<small>{d.ip}</small>}</span></span>
          <span className={'tag '+(d.managed?'good':'idle')}>{nativeClients.includes(d.ip)?'爱快':d.managed?tabs.managed:tabs.ordinary}</span>
          <ChevronDown size={18} aria-hidden/>
        </button>
        {expanded===d.ip&&<div className="device-info">
          <div className="mac"><span>{d.mac||'MAC 未记录'}</span><small>{d.source||'网关配置'}{d.seen?' · '+dateTime(d.seen):''}</small></div>
          {editing===d.ip?<form onSubmit={e=>{e.preventDefault();void save(d.ip)}}>
            <input aria-label="设备名称" autoFocus maxLength={64} placeholder="本地名称，留空恢复原名" value={draft} onChange={e=>change(e.target.value)}/>
            <button disabled={busy} aria-label="保存名称"><Check size={18}/></button><button type="button" aria-label="取消" disabled={busy} onClick={()=>edit('')}><X size={18}/></button>
          </form>:d.source&&<button className="device-rename" aria-label={'修改名称 '+d.ip} onClick={()=>{change(d.name);edit(d.ip)}}><Pencil size={14}/>改名</button>}
        {d.managed?<div className="device-actions">
          <a className="link" href={deviceLink('overview',d.ip)}>{observeOnly?'查看观察':'查看用时'}</a>
          {!observeOnly&&<a className="link" href={deviceLink('library',d.ip)}>{nativeClients.includes(d.ip)?'应用规则':'应用拦截'}</a>}
          {!observeOnly&&!nativeClients.includes(d.ip)&&<a className="link" href={deviceLink('tools',d.ip)}>设备策略</a>}
        </div>:<span className="inactive">{lanAccess?'无监管策略':'仅清单'}</span>}
        </div>}
      </div>)}
      {!found.length&&<p className="space">没有符合条件的设备</p>}
      {!!captured&&<p className="hint">清单导入于 {dateTime(captured)}，不代表当前在线。</p>}
    </section>
  </div>
}
