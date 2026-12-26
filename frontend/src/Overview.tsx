import {useState,useEffect} from 'react'
import {Check, ChevronDown, ChevronRight, Laptop, Pencil, Router, Search, Server, ShieldCheck, X} from 'lucide-react'
import {DeviceTarget,deviceLink,policyLink} from './DeviceTarget'
import {Summary,policyOrdinals,connectionScope,type Item,type Snapshot} from './Quotas'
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
function UsageComparison({items,devices,now,ordinals,observe}:ComparisonProps){
  const [visible,show]=useState(5)
  const counts=new Map<string,number>()
  for(const {policy} of items)counts.set(policy.id,(counts.get(policy.id)??0)+1)
  const rows=items.filter(i=>i.policy.id&&counts.get(i.policy.id)===1).map(i=>{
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
    {rows.length!==items.length&&<small role="alert">部分配额标识缺失或重复，已略过。</small>}
    {rows.some(row=>row.seconds!==null)&&<div className="usage-axis" aria-hidden><small>0</small><small>{scale>=3600?scale/3600+' 小时':scale/60+' 分钟'}</small></div>}
    {rows.slice(0,visible).map(row=><a className="usage-row" key={row.id} href={row.href}>
      <span><strong>{row.title}</strong>{row.note&&<small>{row.note}</small>}
        {row.seconds!==null&&<b>{duration(row.seconds)}</b>}<ChevronRight size={16} aria-hidden/></span>
      {row.seconds!==null&&<span className="usage-track" aria-hidden><i style={{width:row.seconds/scale*100+'%'}}/></span>}
    </a>)}
    {rows.length>visible&&<button onClick={()=>show(n=>n+5)}>查看更多</button>}
  </section>
}

export function Overview({state:st,quota:q,devices,gateway,stamp,selectedClient}:{state:State;quota:Snapshot;devices:Device[];gateway:string;stamp:number;selectedClient:string}){
  const [view,switchTo]=useState<'cards'|'compare'>('cards')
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
      {items.length>1&&<div className="focus-tabs" role="group" aria-label="今日视图">
        <button aria-pressed={view==='cards'} onClick={()=>switchTo('cards')}>设备卡片</button>
        <button aria-pressed={view==='compare'} onClick={()=>switchTo('compare')}>用时对比</button>
      </div>}
      {items.length>1&&view==='compare'?<UsageComparison key={selectedClient} items={items} devices={devices} now={now} ordinals={ordinals} observe={observe}/>:
        items.length?<div className="compact-policy-grid">{items.map(item=><Summary key={item.policy.id} item={item} plan={q} devices={devices} now={now} ordinal={ordinals.get(item.policy.id)}/>)}</div>:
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
      <p className="hint">网络活跃可能包含后台流量或预加载。</p>
    </details>
    {observe&&<p className="hint today-note">仅观察，不限时、不阻断。</p>}
  </div>
}

export function Devices({devices,captured,refresh,notify,lanAccess,nativeClients,observeOnly,canPlan}:{devices:Device[];canPlan:boolean;observeOnly?:boolean;nativeClients:string[];lanAccess:boolean;captured:number;refresh:()=>void;notify:Notify}){
  const [query,search]=useState(''), [filter,setFilter]=useState<'all'|'managed'|'ordinary'>('all'),[editing,edit]=useState(''),[draft,change]=useState(''),[busy,setBusy]=useState(false)
  const [expanded,expand]=useState('')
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
      <details className="device-about">
        <summary>清单说明</summary>
        {lanAccess&&<p>未受管设备不计时、不拦截应用。</p>}
        <p>{captured?'导入于 '+dateTime(captured)+'。':''}{lanAccess?'清单不代表设备在线。':'接入状态由网关受管名单决定。'}改名仅在本机生效。</p>
      </details>
      {found.map(d=><div className="device" key={d.ip}>
        <div className="device-name"><span><Laptop size={21}/></span><div>
          <strong>{d.managed?<a className="device-identity-link" href={deviceLink('overview',d.ip)}>{label(d)}</a>:label(d)}</strong>
          <small>{d.ip}</small></div></div>
        <span className={'tag '+(d.managed?'good':'idle')}>{nativeClients.includes(d.ip)?'爱快':d.managed?tabs.managed:tabs.ordinary}</span>
        <button className="device-toggle" aria-label={label(d)+' · 设备详情 '+d.ip} aria-expanded={expanded===d.ip}
          disabled={busy} onClick={()=>{expand(expanded===d.ip?'':d.ip);edit('')}}><ChevronDown size={18} aria-hidden/></button>
        {expanded===d.ip&&<div className="device-info">
          <div className="mac"><span>{d.mac||'MAC 未记录'}</span><small>{d.source||'网关配置'}{d.seen?' · '+dateTime(d.seen):''}</small></div>
          {editing===d.ip?<form onSubmit={e=>{e.preventDefault();void save(d.ip)}}>
            <input aria-label="设备名称" autoFocus maxLength={64} placeholder="留空恢复原名" value={draft} onChange={e=>change(e.target.value)}/>
            <button disabled={busy} aria-label="保存名称"><Check size={18}/></button><button type="button" aria-label="取消" disabled={busy} onClick={()=>edit('')}><X size={18}/></button>
          </form>:d.source&&<button className="device-rename" aria-label={'修改名称 '+d.ip} onClick={()=>{change(d.name);edit(d.ip)}}><Pencil size={14}/>改名</button>}
        {d.managed?<div className="device-actions">
          <a className="link" href={deviceLink('quotas',d.ip)}>{observeOnly?'查看观察':'查看配额'}</a>
          {canPlan&&<a className="link" href={deviceLink('rewards',d.ip)}>时段与奖励</a>}
          {observeOnly?<a className="link" href={deviceLink('overview',d.ip)}>活跃概览</a>:nativeClients.includes(d.ip)?<a className="link" href={deviceLink('overview',d.ip)}>爱快策略</a>:<>
            <a className="link" href={deviceLink('library',d.ip)}>应用拦截</a>
            <a className="link" href={deviceLink('tools',d.ip)}>设备策略</a>
          </>}
        </div>:<span className="inactive">{lanAccess?'无监管策略':'仅清单'}</span>}
        </div>}
      </div>)}
      {!found.length&&<p className="space">没有符合条件的设备</p>}
    </section>
  </div>
}
