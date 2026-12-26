import {useState,useEffect} from 'react'
import {Check, ChevronDown, ChevronRight, Laptop, Pencil, Router, Search, Server, ShieldCheck, X} from 'lucide-react'
import {DeviceTarget,deviceLink} from './DeviceTarget'
import {Summary,policyOrdinals,connectionScope,type Snapshot} from './Quotas'
export type {Snapshot} from './Quotas'
import {request,post,message,dateTime,fmt,type Device,type Notify} from './shared'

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
export function Overview({state:st,quota:q,devices,gateway,stamp,selectedClient}:{state:State;quota:Snapshot;devices:Device[];gateway:string;stamp:number;selectedClient:string}){
  const [tick,setTick]=useState(performance.now());
  useEffect(()=>{const id=window.setInterval(()=>{if(!document.hidden)setTick(performance.now())},1000);return ()=>clearInterval(id)},[]);
  const now=q.server_time+Math.max(0,Math.floor((tick-stamp)/1000));
  const observe=q.observe_only===true;
  const items=q.policies.filter(x=>!selectedClient||x.policy.clients.includes(selectedClient))
    .sort((a,b)=>Number(b.policy.enabled)-Number(a.policy.enabled)||(a.policy.clients[0]||"").localeCompare(b.policy.clients[0]||"")||a.policy.id.localeCompare(b.policy.id));
  const ordinals=policyOrdinals(q.policies);
  const native=!!st.native_clients?.includes(st.client)||q.policies.some(x=>x.native&&x.policy.clients.includes(st.client));
  const categories=[...(st.rows||[])].sort((a,b)=>b.queries-a.queries);
  const dns=total(categories),refused=categories.reduce((n,v)=>n+v.refused,0);
  const path=native?[{icon:Laptop,title:'终端',ip:st.client},{icon:Router,title:'主路由',ip:'爱快'},{icon:Server,title:'出口',ip:'原分流策略'}]:[{icon:Laptop,title:'当前设备',ip:st.client},{icon:Router,title:'旁路网关',ip:gateway},{icon:Server,title:'下一跳',ip:st.upstream}];
  const hasNativeIssue=items.some(x=>x.native&&x.policy.enabled&&(!x.native.ready||!x.native.online||!x.native.confirmed));
  const status=hasNativeIssue?'有设备待核对':q.error||!q.healthy?'采样异常':q.meter==='off'&&!items.some(x=>x.native)?'计量关闭':'采样正常';
  const date=new Intl.DateTimeFormat('zh-CN',{timeZone:'Asia/Shanghai',year:'numeric',month:'2-digit',day:'2-digit'}).format(q.server_time*1000);
  const count=new Set(items.flatMap(x=>x.policy.clients)).size;
  const detailName=devices.find(d=>d.ip===st.client)?.name||st.client;
  return <div className="stack today-console">
    <header className="heading today-heading"><h1>今日</h1><a href="#quotas" className="link">{observe?"管理观察":"管理配额"}<ChevronRight size={16}/></a></header>
    {(st.warning||q.error)&&<div role="alert">{[st.warning,q.error].filter(Boolean).join(' · ')}</div>}
    <section className="today-status">
      <div className="today-summary">
        <img src="/assets/kitten-router.svg" alt="" width="78" height="66"/>
        <div><b>{date}</b><span>{count} 台 / {items.length} 项</span>
          <span className={'tag '+(status==='采样正常'?'good':'warn')}>{st.demo||st.preview?'预览 · ':''}{status}</span>
        </div>
      </div>
      <DeviceTarget page="overview" devices={devices} client={selectedClient} allowAll/>
    </section>
    <section className="lsq today-policies" aria-label={observe?"今日网络观察":"今日配额"}>
      {items.length?<div className="compact-policy-grid">{items.map(item=><Summary key={item.policy.id} item={item} plan={q} devices={devices} now={now} ordinal={ordinals.get(item.policy.id)}/>)}</div>:
        <div className="panel lsq-empty"><h3>{observe?"尚无观察项":"尚无配额"}</h3><a className="link" href={selectedClient?deviceLink('quotas',selectedClient):'#quotas'}>{observe?"选择观察应用":"配置使用时间"}<ChevronRight size={16}/></a></div>}
    </section>
    <details className="panel today-network compact-disclosure">
      <summary><b>{detailName} · 网络详情</b><ChevronDown size={18}/></summary>
      <div className="overview">
        <section className="flowcard">
          <div className="between"><h2>{st.demo||st.preview?'预览路径':'转发路径'}</h2><a href="#devices">设备清单<ChevronRight size={15}/></a></div>
          <div className="path">{path.map(({icon:Icon,title,ip})=><div key={title}><span><Icon size={26}/></span><small>{title}</small><b>{ip||'未配置'}</b></div>)}</div>
          <footer><ShieldCheck size={17}/>{native?'爱快应用识别与阻断 · NAS 计时':<>{q.inspection?.enabled?(q.inspection.ready?'nDPI 已就绪':'nDPI 未就绪'):'域名拦截'} · DNS 上游 {st.dns||'未配置'}</>}</footer>
        </section>
        {native?<section className="panel"><h2>爱快应用策略</h2><p className="hint">配额卡片内可核对真实规则与采样。</p><a href={deviceLink('library',st.client)} className="link">管理应用规则<ChevronRight size={16}/></a></section>:
          <section className="panel traffic">
            <div className="between"><h2>今日 DNS 活动</h2>{!observe&&<a href={deviceLink('tools',st.client)}>查看策略<ChevronRight size={15}/></a>}</div>
            <div className="stats">{[['查询次数',dns],['已拒绝查询',refused],['可匹配应用',st.mapped],['手动拦截应用',st.blocked?.length||0]].map(([k,v])=><div key={k}><small>{k}</small><strong>{fmt(+v)}</strong></div>)}</div>
            {categories.filter(c=>c.queries).slice(0,6).map(c=><div className="hist" key={c.category}><span>{c.category||'未分类'}</span><div><i style={{width:c.queries/categories[0].queries*100+'%'}}/></div><b>{fmt(c.queries)}</b></div>)}
            {q.local_connection_only&&<p className="hint">{observe?'只统计已识别连接的活跃流量。DNS 查询本身不计时。':connectionScope}</p>}
          </section>}
      </div>
    </details>
    <p className="hint today-note">{observe?"仅观察，不限时、不阻断。":""}网络活跃包含匹配到的后台流量或预加载，不代表实际观看。</p>
  </div>
}

export function Devices({devices,captured,refresh,notify,lanAccess,nativeClients,observeOnly,canPlan}:{devices:Device[];canPlan:boolean;observeOnly?:boolean;nativeClients:string[];lanAccess:boolean;captured:number;refresh:()=>void;notify:Notify}){
  const [query,search]=useState(''), [filter,setFilter]=useState<'all'|'managed'|'ordinary'>('all'),[editing,edit]=useState(''),[draft,change]=useState(''),[busy,setBusy]=useState(false)
  const tabs={all:'全部',managed:lanAccess?'受管':'已接入',ordinary:lanAccess?'未受管':'未接入'}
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
    <header className="heading"><div><h1>设备管理</h1><p>{tabs.managed} {devices.filter(d=>d.managed).length} 台 · 清单共 {devices.length} 台</p></div></header>
    <section className="panel directory">
      <div className="between searchbar">
        <div className="input"><Search/><input type="search" aria-label="搜索设备" placeholder="搜索名称、IP 或 MAC" value={query} onChange={e=>search(e.target.value)}/></div>
        <div className="tabs">{(['all','managed','ordinary'] as const).map(v=><button key={v} aria-pressed={filter===v} onClick={()=>setFilter(v)}>{tabs[v]}</button>)}</div>
      </div>
      {lanAccess&&<p className="hint">同一局域网的普通设备可通过本网关上网。未受管设备不计时、不拦截应用。</p>}
      <p className="hint">{captured?'清单导入于 '+dateTime(captured)+'。':''}{lanAccess?'清单不代表设备在线或正使用本网关。':'接入状态由网关受管名单决定。'}修改名称只保存在本机。</p>
      {found.map(d=><div className="device" key={d.ip}>
        <div className="device-name"><span><Laptop size={21}/></span><div>
          {editing===d.ip?<form onSubmit={e=>{e.preventDefault();void save(d.ip)}}>
            <input aria-label="设备名称" autoFocus maxLength={64} placeholder="留空恢复原名" value={draft} onChange={e=>change(e.target.value)}/>
            <button disabled={busy} aria-label="保存名称"><Check size={18}/></button><button type="button" aria-label="取消" disabled={busy} onClick={()=>edit('')}><X size={18}/></button>
          </form>:<strong>{d.managed?<a className="device-identity-link" href={deviceLink('overview',d.ip)}>{label(d)}</a>:label(d)}{d.source&&<button aria-label={'修改名称 '+d.ip} onClick={()=>{change(d.name);edit(d.ip)}}><Pencil size={14}/></button>}</strong>}
          <small>{d.ip}</small></div></div>
        <div className="mac"><span>{d.mac||'MAC 未记录'}</span><small>{d.source||'网关配置'}{d.seen?' · '+dateTime(d.seen):''}</small></div>
        <span className={'tag '+(d.managed?'good':'idle')}>{nativeClients.includes(d.ip)?'爱快':d.managed?tabs.managed:tabs.ordinary}</span>
        {d.managed?<div className="device-actions">
          <a className="link" href={deviceLink('quotas',d.ip)}>{observeOnly?'查看观察':'查看配额'}</a>
          {canPlan&&<a className="link" href={deviceLink('rewards',d.ip)}>时段与奖励</a>}
          {observeOnly?<a className="link" href={deviceLink('overview',d.ip)}>活跃概览</a>:nativeClients.includes(d.ip)?<a className="link" href={deviceLink('overview',d.ip)}>爱快策略</a>:<>
            <a className="link" href={deviceLink('library',d.ip)}>应用拦截</a>
            <a className="link" href={deviceLink('tools',d.ip)}>设备策略</a>
          </>}
        </div>:<span className="inactive">{lanAccess?'无监管策略':'仅清单'}</span>}
      </div>)}
      {!found.length&&<p className="space">没有符合条件的设备</p>}
    </section>
  </div>
}
