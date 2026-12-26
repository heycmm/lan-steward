import {useEffect,useState} from 'react'
import {createRoot} from 'react-dom/client'
import {Gift,BookOpen,ChevronRight,Ellipsis,FileClock,LayoutDashboard,LogOut,Moon,MonitorSmartphone,RefreshCw,Settings2,Smartphone,Sun,Timer,X} from 'lucide-react'
import './style.css'
import {message,post,request,type Device,type Notify} from './shared'
import {Rewards} from './Rewards'
import {Android,useAndroidRelease} from './Android'
import {Login,Brand,type Session} from './Login'
import {Overview,Devices,total,type State,type Snapshot,type Inventory} from './Overview'
import {Library} from './Library'
import {NativeScope,Quotas,policyOrdinals} from './Quotas'
import {DeviceTarget,policyLink} from './DeviceTarget'
import {Maintenance} from './Maintenance'
import {DomainBlocks} from './DomainBlocks'

const allLinks=[
  {id:'overview',name:'今日',short:'今日',icon:LayoutDashboard},
  {id:'devices',name:'设备管理',short:'设备',icon:MonitorSmartphone},
  {id:'quotas',name:'使用配额',short:'配额',icon:Timer},
  {id:'rewards',name:'时段与奖励',short:'奖励',icon:Gift},
  {id:'library',name:'应用规则库',short:'应用',icon:BookOpen},
  {id:'tools',name:'策略与更新',short:'策略',icon:Settings2},
  {id:'logs',name:'运行日志',short:'日志',icon:FileClock},
]
function readRoute():{page:string;target:string;policy:string}{
  const [page,query]=location.hash.slice(1).split('?',2)
  const params=new URLSearchParams(query)
  return {page:page||'overview',target:params.get('client')||'',policy:params.get('policy')||''}
}
type Data={state:State;quota:Snapshot;devices:Device[];inventory:Inventory;stamp:number;last:number}

async function snapshot(page:string,ip:string,prev:Data|undefined):Promise<Data>{
  const [base,quota,inv]=await Promise.all([
    request<State>('/api/state'),
    page==='overview'||page==='library'||page==='rewards'||!prev?request<Snapshot>('/api/quotas'):prev.quota,
    request<Inventory>('/admin/devices')
  ])
  const state=!ip||base.client===ip||!base.clients.includes(ip)?base:await request<State>('/api/state?client='+encodeURIComponent(ip))
  const now=Math.floor(Date.now()/1000)
  const last=state.native_clients?.includes(state.client)||prev?.state.client!==state.client?0:total(state.rows)>total(prev.state.rows)?now:prev.last
  const managed=state.clients.map(addr=>{
    const d=inv.devices.find(x=>x.ip===addr)
    const seen=addr===state.client&&last?last:d?.seen||0
    return {ip:addr,name:d?.name||'',mac:d?.mac||'',source:d?.source||'',online:addr===state.client&&last>0&&now-last<120,managed:true,seen}
  })
  const devices=[...managed,...inv.devices.filter(d=>!state.clients.includes(d.ip)).map(d=>({...d,managed:false,online:false}))]
  return {state,quota,inventory:inv,devices,last,stamp:performance.now()}
}

function RuleLibrary({devices,client,quota,notify}:{devices:Device[];client:string;quota:Snapshot;notify:Notify}){
  const rows=quota.policies.filter(item=>item.native&&(!client||item.policy.clients.includes(client)))
  const ordinals=policyOrdinals(quota.policies)
  const domainDevices=new Set<string>()
  return <div className="stack">
    <header className="heading"><h1>应用规则库</h1></header>
    {!!client&&<DeviceTarget page="library" devices={devices} client={client}/>}
    {!rows.length&&<p role="status">尚未读取到绑定规则，请刷新核对。</p>}
    {rows.map(({policy,native,conflict})=>{
      const ip=policy.clients[0]
      const device=devices.find(d=>d.ip===ip)
      const showDomains=!conflict&&!domainDevices.has(ip)
      if(showDomains)domainDevices.add(ip)
      return <section key={policy.id} className="panel lsq">
        <div className="between"><h2>{device?.name||ip}{ordinals.get(policy.id)&&<small>配额 {ordinals.get(policy.id)}</small>}</h2><a href={policyLink(ip,policy.id)}>时间设置<ChevronRight size={16}/></a></div>
        {conflict&&<p role="alert">设备归属冲突，请先核对 MAC 地址。</p>}
        <details className="compact-disclosure"><summary>应用规则 #{native?.rule_id}<ChevronRight size={16}/></summary>
          <p className="hint">{device?.name&&ip+' · '}{device?.mac&&device.mac+' · '}{policy.enabled?'配额已启用':'配额已停用'}</p>
          {native&&<NativeScope native={native} target={{id:policy.id,client:ip,disabled:conflict}}/>}
        </details>
        {showDomains&&<details className="compact-disclosure"><summary>设备域名策略<ChevronRight size={16}/></summary><DomainBlocks client={ip} notify={notify}/></details>}
      </section>
    })}
  </div>
}

function Logs(){
  const [lines,update]=useState<string[]>(),[error,fail]=useState('')
  useEffect(()=>{
    let alive=true
    function reload(){
      request<{lines:string[]}>('/admin/logs').then(v=>{if(alive){update([...v.lines].reverse());fail('')}}).catch(e=>{if(alive)fail(message(e))})
    }
    reload()
    const id=setInterval(reload,30000)
    return ()=>{alive=false;clearInterval(id)}
  },[])
  return <div className="stack"><header className="heading"><div><h1>运行日志</h1><p>网关最近 100 条汇总 · 每 30 秒刷新</p></div></header>
    {error&&<p role="alert">{error}</p>}
    <section className="panel journal">{lines?lines.length?lines.map((line,i)=>{
      const [ts,...details]=line.split(' | ')
      return <article key={i}><b>{ts}</b>{details.map((text,j)=><span key={j}>{text}</span>)}</article>
    }):'暂时没有汇总日志':'正在读取日志…'}</section></div>
}

function Console({session,signOut,notify}:{session:Session;signOut:()=>void;notify:Notify}){
  const [{page,target,policy},go]=useState(readRoute),[error,fail]=useState('')
  const overviewIP=page==='overview'?target:''
  const [data,setData]=useState<Data>(),[counter,refresh]=useState(0)
  const [dark,theme]=useState(()=>document.documentElement.dataset.mode==='dark')
  const reload=()=>refresh(n=>n+1)
  useEffect(()=>{
    function route(){go(readRoute());window.scrollTo(0,0)}
    window.addEventListener('hashchange',route)
    return ()=>window.removeEventListener('hashchange',route)
  },[])
  useEffect(()=>{
    let stale=false,previous=data,timer:number,lastFull=0
    async function load(){
      if(document.hidden)return
      try{
        let next:Data
        if((page==='overview'||page==='rewards')&&previous&&performance.now()-lastFull<10000&&lastFull>0){
          const quota=await request<Snapshot>('/api/quotas')
          next={...previous,quota,stamp:performance.now()}
        }else{
          next=await snapshot(page,overviewIP,previous)
          lastFull=performance.now()
        }
        if(!stale){previous=next;setData(next);fail('')}
      }catch(e){if(!stale)fail(message(e))}
      finally{if(!stale)timer=window.setTimeout(load,page==='rewards'?5000:page==='overview'?(previous?.quota.sample_seconds===1?1000:5000):15000)}
    }
    function visible(){if(!document.hidden)reload()}
    document.addEventListener('visibilitychange',visible)
    window.addEventListener('steward-resume',visible)
    void load()
    return ()=>{stale=true;clearTimeout(timer);document.removeEventListener('visibilitychange',visible);window.removeEventListener('steward-resume',visible)}
  },[overviewIP,page,counter])
  function changeTheme(){
    const value=dark?'light':'dark'
    localStorage.setItem('mode',value);document.documentElement.dataset.mode=value;theme(!dark)
  }
  const managed=data?.devices.filter(d=>d.managed)??[]
  const missing=!!target && !managed.some(d=>d.ip===target)
  const actionIP=target || (managed.length===1?managed[0].ip:'')
  const overviewClient=overviewIP
  const nativeClients=data?.state.native_clients??data?.quota.policies.filter(item=>item.native).flatMap(item=>item.policy.clients)??[]
  const native=nativeClients.includes(actionIP)
  const nativeLibrary=native||(!actionIP&&managed.length>0&&managed.every(d=>nativeClients.includes(d.ip)))
  const observe=data?.quota.observe_only===true
  const canPlan=!!data?.quota.time_plans&&!observe
  const available=allLinks.filter(link=>link.id!=='rewards'||canPlan)
  const links=observe?available.filter(link=>link.id!=='library'&&link.id!=='tools').map(link=>
    link.id==='quotas'?{...link,name:'网络观察',short:'观察'}:link
  ):available
  const extra=!links.slice(0,4).some(link=>link.id===page)
  const release=useAndroidRelease(session.download)
  const apk=session.download&&<a className="download" href="#android" aria-current={page==='android'?'page':undefined}><Smartphone size={19}/>{release.available?'更新安卓应用':'安卓应用'}{release.file?.version&&<small>{release.file.version}</small>}</a>
  const logout=<button onClick={signOut} aria-label="退出登录"><LogOut size={18}/>退出登录</button>
  return <div className="app">
    <aside className="sidebar">
      <Brand/>
      <nav aria-label="主菜单">{links.map(({id,name,icon:Icon})=><a key={id} className={id==='library'||(observe&&id==='logs')?'break':''} aria-current={page===id?'page':undefined} href={'#'+id}><span className="menu-icon"><Icon size={19}/></span>{name}</a>)}</nav>
      <div className="account">{apk}<div><span>{session.username[0].toUpperCase()}</span><strong>{session.username}<small>管理员</small></strong>{logout}</div></div>
    </aside>
    <div className="main">
      <header className="top">
        <span className="site-name"><img src="/app-icon.svg" width="31" alt=""/>家庭网络</span>
        <div className="tools">
          {release.available&&page!=='android'&&<a className="tag" href="#android">更新 App<span className="apk-ver">{release.file?.version}</span></a>}
          <button className="icon" onClick={reload} aria-label="刷新状态"><RefreshCw size={18}/></button>
          <button className="icon" onClick={changeTheme} aria-label={dark?'浅色模式':'深色模式'}>{dark?<Sun size={19}/>:<Moon size={19}/>}</button>
        </div>
      </header>
      <main className="content">
        {error&&<div role="alert">状态未同步 · {error} <button onClick={reload}>重试</button></div>}
        {page==='more'?<section className="panel more"><h1>更多</h1>{links.slice(4).map(({icon:Icon,id,name})=><a key={id} href={'#'+id}><Icon size={19}/>{name}<ChevronRight size={16}/></a>)}{apk}{logout}</section>
        :page==='android'&&session.download?<Android release={release}/>:page==='logs'?<Logs/>:data?<>
          {observe&&data.state.clients.length===0?<section className="panel stack">
            <header className="heading"><h1>网络观察</h1><span className="tag good">网关待命</span></header>
            <h2>等待选择 Wi-Fi 设备</h2>
            <p>当前没有指定设备。流量采集和应用计时已关闭，不会执行应用限制。</p>
            <p>测试网关 <b>{data.inventory.gateway}</b> · 下一跳 <b>{data.state.upstream}</b></p>
            <small>请先确认手机连接家庭 Wi-Fi 后的 IPv4 地址，加入观察名单后再切换网关。</small>
          </section>:page==='devices'?<Devices canPlan={canPlan} observeOnly={observe} nativeClients={nativeClients} lanAccess={data.state.lan_access===true} devices={data.devices} captured={data.inventory.captured} notify={notify} refresh={reload}/>
          :missing?<div role="alert">此设备已不在网关受管名单中。<a href="#devices">返回设备列表</a></div>
          :page==='rewards'?<Rewards key={target+'|'+policy} plan={data.quota} devices={managed} client={target} initialId={policy} notify={notify} stale={!!error} onReadback={quota=>{setData({...data,quota,stamp:performance.now()});reload()}}/>
          :page==='quotas'||(observe&&(page==='library'||page==='tools'))?<Quotas nativeClients={nativeClients} key={target+'|'+policy} initialPolicy={policy} lanAccess={data.state.lan_access===true} devices={data.devices} initialClient={target} notify={notify}/>
          :page==='library'&&nativeLibrary?<RuleLibrary devices={managed} client={actionIP} quota={data.quota} notify={notify}/>
          :page==='library'?<Library key={actionIP} devices={managed} client={actionIP} notify={notify} onChange={reload}/>
          :page==='tools'?<div className="stack"><h1>策略与更新</h1><Maintenance native={native} devices={managed} client={actionIP} notify={notify}/></div>
          :(!overviewClient||data.state.client===overviewClient)?<Overview state={data.state} quota={data.quota} devices={managed} gateway={data.inventory.gateway} stamp={data.stamp} selectedClient={target}/>
          :!error&&<p role="status">正在读取设备概览…</p>}
        </>:!error&&<p role="status">正在读取网关…</p>}
      </main>
    </div>
    <nav className="mobile" aria-label="底部导航">{links.slice(0,4).map(({id,short,icon:Icon})=><a key={id} href={'#'+id} aria-current={page===id?'page':undefined}><Icon/>{short}</a>)}<a href="#more" aria-current={extra?'page':undefined}><Ellipsis/>更多</a></nav>
  </div>
}

function Root(){
  const [user,login]=useState<Session>(),[error,fail]=useState(''),[toast,notify]=useState('')
  useEffect(()=>{
    const ended=()=>{notify('');login({authenticated:false,username:'',expires:0,download:false})}
    request<Session>('/auth/session').then(login).catch(e=>fail(message(e)))
    window.addEventListener('session-ended',ended)
    return ()=>window.removeEventListener('session-ended',ended)
  },[])
  useEffect(()=>{if(toast){const id=setTimeout(()=>notify(''),4000);return ()=>clearTimeout(id)}},[toast])
  async function logout(){
    try{login(await post<Session>('/auth/logout',{}));notify('');location.hash='overview'}catch(e){notify(message(e))}
  }
  if(error)return <div className="loading" role="alert">{error}<button className="action" onClick={()=>location.reload()}>重试</button></div>
  if(!user)return <div className="loading"><Brand/></div>
  if(!user.authenticated)return <Login onLogin={login}/>
  return <><Console session={user} signOut={()=>void logout()} notify={notify}/>{toast&&<div className="toast" role="status">{toast}<button onClick={()=>notify('')} aria-label="关闭提示"><X size={16}/></button></div>}</>
}
document.documentElement.dataset.mode=localStorage.getItem('mode')||'light'
createRoot(document.getElementById('root')!).render(<Root/>)
