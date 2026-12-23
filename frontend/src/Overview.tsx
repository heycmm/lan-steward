import {useState,useEffect} from 'react'
import {Activity, Check, ChevronRight, CirclePause, Laptop, Pencil, Router, Search, Server, ShieldCheck, X} from 'lucide-react'
import {DeviceTarget,deviceLink} from './DeviceTarget'
import {NativeScope,SessionReport,TrialReport,sessionEnforced,localReading,connectionScope,type LocalOptions,type LocalSession,ruleState,nativeTiming,batchRule,BatchReport,type NativeRule,countDNSOnly,trafficStatus,currentActivity,type NetworkActivity,type VideoPolicy,type TrafficSample,type Coverage,type Inspection} from './Quotas'
import {request,post,message,dateTime,duration,fmt,type Device,type Notify} from './shared'

interface Row{category:string;queries:number;refused:number;until:number}
export interface State{
  native_clients?:string[]
  lan_access?:boolean
  client:string;clients:string[];upstream:string;dns:string;rows:Row[];warning:string
  demo:boolean;preview:boolean;revision:number;blocked:string[]|null;mapped:number
}
export interface Inventory{gateway:string;captured:number;devices:Device[]}
interface Quota extends Coverage, LocalSession {
  native?:NativeRule
  activity?:NetworkActivity
  policy:VideoPolicy & {id:string;enabled:boolean;clients:string[];apps:string[];clock:string;threshold_bps:number;daily_seconds:number;session_seconds:number}
  state:TrafficSample & {used:number;session_used:number;deadline:number;gaps:number}
  confirmed:boolean;conflict:boolean;reason:string
}
export interface Snapshot extends LocalOptions {inspection?:Inspection;sample_seconds?:number;healthy:boolean;last_sample:number;server_time:number;meter:string;policies:Quota[];error:string}
export const total=(rows:Row[]):number=>rows.reduce((v,r)=>v+r.queries,0)
const clock=(t:number):string=>new Date(t*1000).toLocaleTimeString('zh-CN',{timeZone:'Asia/Shanghai',hour12:false})
const label=(d:Device):string=>d.name||'未命名设备'
function Countdown({item,plan,stamp,preview}:{item:Quota;plan:Snapshot;stamp:number;preview:boolean}){
  const [now,tick]=useState(performance.now())
  useEffect(()=>{const id=window.setInterval(()=>tick(performance.now()),1000);return ()=>clearInterval(id)},[])
  const {reason,state,policy}=item
  const current=plan.server_time+Math.max(0,Math.floor((now-stamp)/1000))
  const left=(target:number)=>duration(Math.max(0,target-current))
  if(item.conflict)return <span className="tag warn">设备归属冲突</span>
  if(reason){
    const rest=reason==='rest'
    const pending=rest&&!state.rest_until
    const expired=rest&&!pending&&state.rest_until<=current
    const dnsOnly=countDNSOnly(policy.apps,item)
    const note=preview?'模拟限制':item.native?ruleState(item.native):!item.confirmed?'限时规则等待下发':dnsOnly?dnsOnly+' 个应用仅限 DNS':'限时规则已下发'
    return <>
      <span className="tag warn"><CirclePause size={15}/>{!rest?'今日已用完':pending?'即将休息':expired?'正在更新休息状态':'休息中 '+left(state.rest_until)}</span>
      {!expired&&<small>{note}</small>}
    </>
  }
  if(state.deadline>0)return <span className="tag">本段剩余 {left(state.deadline)}{item.native&&!item.native.online&&' · 离线继续倒计时'}</span>
  if(item.native&&(!item.native.ready||!item.native.online))return <span className="tag warn">{item.native.ready?'设备离线':'爱快未就绪'}</span>
  if(state.gap||state.frozen)return <span className="tag warn">等待有效采样</span>
  if(policy.clock==='traffic'){
    const timing=nativeTiming(plan,item.native)
    const batch=batchRule(policy.clock,item.native)
    const showSample=!sessionEnforced(item)&&!batch&&!preview&&(item.native||plan.meter!=='off')
    const activity=showSample ? trafficStatus(state,timing,current) : ''
    const live=showSample ? currentActivity(state,item.activity,timing,current) : undefined
    const names=live?.apps?.map(app=>app.name).join('、')
    return <>
      {policy.session_seconds>0&&<span className="tag">本段剩余 {duration(Math.max(0,policy.session_seconds-state.session_used))}</span>}
      {!item.native&&sessionEnforced(item)&&<small className="lsq-budget-status">按本地会话估算扣时</small>}
      {batch&&<BatchReport native={batch} timing={timing} state={state} now={current}/>}
      {activity&&<small className="lsq-budget-status">{activity}</small>}
      {names&&<small>本秒匹配 {names}</small>}
      {policy.video_app&&!!live?.pending_seconds&&<small className="lsq-pending">{policy.video_app} · {live.pending_seconds} 秒待确认，未扣时</small>}
    </>
  }
  return <span className="tag">{policy.session_seconds?'等待活动':'按日累计'}</span>
}
export function Overview({state:st,quota:q,devices,gateway,stamp}:{state:State;quota:Snapshot;devices:Device[];gateway:string;stamp:number}){
  const observe=q.observe_only===true
  const items=q.policies.filter(x=>x.policy.enabled&&x.policy.clients.includes(st.client))
  const bound=q.policies.find(x=>x.native&&x.policy.clients.includes(st.client))
  const rule=bound?.native
  const native=!!rule||st.native_clients?.includes(st.client)
  const sessions=items.filter(item=>localReading(item))
  const categories=[...(st.rows||[])].sort((a,b)=>b.queries-a.queries)
  const dns=total(categories),refused=categories.reduce((n,v)=>n+v.refused,0)
  const path=native?[{icon:Laptop,title:'终端',ip:st.client},{icon:Router,title:'主路由',ip:'爱快'},{icon:Server,title:'出口',ip:'原分流策略'}]:[{icon:Laptop,title:'当前设备',ip:st.client},{icon:Router,title:'旁路网关',ip:gateway},{icon:Server,title:'下一跳',ip:st.upstream}]
  return <div className="stack">
    <header className="heading"><div><h1>网络概览</h1><DeviceTarget page="overview" devices={devices} client={st.client}/></div>
      {native?<span className={'tag '+(rule?.ready&&rule.online?'good':'warn')}><Activity size={16}/>{!rule?.ready?'爱快未就绪':rule.online?'爱快在线':'设备离线'}{rule?.last_sample?' · '+clock(rule.last_sample):''}</span>:
      <span className={'tag '+(q.healthy?'good':'warn')}><Activity size={16}/>{q.meter==='off'?'计量关闭':q.healthy?'采样正常':'采样异常'}{q.last_sample?' · '+clock(q.last_sample):''}</span>}</header>
    {(st.warning||q.error)&&<div role="alert">{[st.warning,q.error].filter(Boolean).join(' · ')}</div>}
    <div className="overview">
      <section className="flowcard">
        <div className="between"><h2>{st.demo||st.preview?'预览路径':'转发路径'}</h2><a href="#devices">设备清单<ChevronRight size={15}/></a></div>
        <div className="path">{path.map(({icon:Icon,title,ip})=><div key={title}><span><Icon size={26}/></span><small>{title}</small><b>{ip||'未配置'}</b></div>)}</div>
        <footer><ShieldCheck size={17}/>{native?'爱快应用识别与阻断 · NAS 计时':<>{q.inspection?.enabled?(q.inspection.ready?'nDPI 已就绪':'nDPI 未就绪'):'域名拦截'} · DNS 上游 {st.dns||'未配置'}</>}</footer>
      </section>
      <section className="panel times">
        <div className="between"><h2>{observe?"今日网络活跃":"今日配额"}</h2><a href={deviceLink('quotas',st.client)}>{observe?"管理观察":"管理配额"}<ChevronRight size={15}/></a></div>
        {items.map(item=>{
          const {policy:p,state:s}=item
          const fraction=p.daily_seconds?Math.min(1,s.used/p.daily_seconds):0
          return <div className="budget" key={p.id}>
            <div className="dial"><svg viewBox="0 0 106 106" aria-hidden><circle r={46} cx={53} cy={53}/><circle pathLength={100} r={46} cx={53} cy={53} style={{strokeDasharray:[fraction*100,100].join(' ')}}/></svg>
              <strong>{observe?'观察':p.daily_seconds?Math.round(fraction*100)+'%':'不限'}</strong><small>{observe?'不限时':p.daily_seconds?'已使用':'每日时长'}</small></div>
            <div className="lsq-budget-text"><small>{item.native?'爱快规则 #'+item.native.rule_id:p.apps.length+' 个应用'} · {observe?'今日累计':p.daily_seconds?'今日剩余':'今日已用'}</small>
              <div className="digits">{duration(p.daily_seconds?Math.max(0,p.daily_seconds-s.used):s.used)}</div>
              <small>{observe?'仅观察，不阻断':p.daily_seconds?'已用 '+duration(s.used)+' / '+duration(p.daily_seconds):'每日不限时'}</small>
              {!!s.estimated_today&&<small className="lsq-estimate">今日含估算 {duration(s.estimated_today)}</small>}
              <div><Countdown item={item} plan={q} stamp={stamp} preview={st.demo||st.preview}/></div>
            </div>
          </div>
        })}
        {!items.length&&<p className="space">{observe?'此设备尚未开始观察。':'此设备暂无启用的配额。'}<a href={deviceLink('quotas',st.client)}>{observe?'选择观察应用':'配置使用时间'}</a></p>}
      </section>
    </div>
    {!native&&sessions.length>0&&<section className="panel lsq">
      <div className="between"><h2>{observe?'网络活跃与会话估算':'本地应用用时'}</h2><a href={deviceLink('quotas',st.client)}>{observe?'查看明细':'查看配额'}<ChevronRight size={15}/></a></div>
      {sessions.map(item=><div className="lsq-local-session" key={item.policy.id}>
        <p>{item.policy.apps.slice(0,3).join('、')}{item.policy.apps.length>3?' 等 '+item.policy.apps.length+' 个应用':''}</p>
        <SessionReport item={item} plan={q} now={q.server_time}/>
      </div>)}
    </section>}
    {native?<section className="panel lsq">
      <div className="between"><h2>爱快应用策略</h2><a href={deviceLink('quotas',st.client)}>编辑时间<ChevronRight size={15}/></a></div>
      {rule&&bound?<NativeScope native={rule} target={{id:bound.policy.id,client:st.client,disabled:bound.conflict}}/>:<p>正在核对爱快规则。</p>}
      {bound&&<SessionReport item={bound} plan={q} now={q.server_time}/>}
      {rule&&<TrialReport native={rule} now={q.server_time}/>}
    </section>:<section className="panel traffic">
      <div className="between"><h2>今日 DNS 活动</h2>{!observe&&<a href={deviceLink('tools',st.client)}>查看策略<ChevronRight size={15}/></a>}</div>
      <div className="stats">{[['查询次数',dns],['已拒绝查询',refused],['可匹配应用',st.mapped],['手动拦截应用',st.blocked?.length||0]].map(([k,v])=><div key={k}><small>{k}</small><strong>{fmt(+v)}</strong></div>)}</div>
      {categories.filter(c=>c.queries).slice(0,6).map(c=><div className="hist" key={c.category}><span>{c.category||'未分类'}</span><div><i style={{width:c.queries/categories[0].queries*100+'%'}}/></div><b>{fmt(c.queries)}</b></div>)}
      {q.local_connection_only&&<p className="hint">{observe?'只统计已识别连接的活跃流量。DNS 查询本身不计时。':connectionScope}</p>}
      <p className="hint">{observe?'同一组应用同时达到阈值只计一秒。会话估算仅用于对照。':items.some(sessionEnforced)?'会话用时确认后才扣时。':q.sample_seconds===1?'按匹配流量逐秒计时，同一配额下多个应用同时达标也只计一秒。':'配额每 5 秒按匹配流量计时。'}{items.some(item=>item.policy.video_app)&&'已启用连续观看估算，待确认时间不预扣。'}后台流量和预加载也可能计入，无法据此确认实际观看。</p>
    </section>}
  </div>
}

export function Devices({devices,captured,refresh,notify,lanAccess,nativeClients,observeOnly}:{devices:Device[];observeOnly?:boolean;nativeClients:string[];lanAccess:boolean;captured:number;refresh:()=>void;notify:Notify}){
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
          </form>:<strong>{label(d)}{d.source&&<button aria-label={'修改名称 '+d.ip} onClick={()=>{change(d.name);edit(d.ip)}}><Pencil size={14}/></button>}</strong>}
          <small>{d.ip}</small></div></div>
        <div className="mac"><span>{d.mac||'MAC 未记录'}</span><small>{d.source||'网关配置'}{d.seen?' · '+dateTime(d.seen):''}</small></div>
        <span className={'tag '+(d.managed?'good':'idle')}>{nativeClients.includes(d.ip)?'爱快':d.managed?tabs.managed:tabs.ordinary}</span>
        {d.managed?<div className="device-actions">
          <a className="link" href={deviceLink('quotas',d.ip)}>{observeOnly?'查看观察':'查看配额'}</a>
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
