import {useEffect,useState} from 'react'
import {createRoot} from 'react-dom/client'
import {ArrowLeft,Gift,ChevronRight,FileClock,LayoutDashboard,LogOut,Moon,MonitorSmartphone,RefreshCw,Router,Settings2,Smartphone,Sun,Wrench,X} from 'lucide-react'
import './style.css'
import {message,post,request,type Device,type Notify} from './shared'
import {Rewards} from './Rewards'
import {Android,useAndroidRelease} from './Android'
import {Login,Brand,type Session} from './Login'
import {Network,Devices,total,type State,type Snapshot,type Inventory} from './Overview'
import {Library} from './Library'
import {NativeScope,Today,uniquePolicyIDs} from './Quotas'
import {DeviceTarget} from './DeviceTarget'
import {Maintenance} from './Maintenance'
import {DomainBlocks} from './DomainBlocks'
import {RuntimeVersion} from './RuntimeVersion'

const allLinks=[
  {id:'overview',name:'今日',icon:LayoutDashboard},
  {id:'devices',name:'设备',icon:MonitorSmartphone},
  {id:'rewards',name:'奖惩',icon:Gift},
  {id:'manage',name:'管理',icon:Settings2},
]
function readRoute(){
  const [path,query]=location.hash.slice(1).split('?',2)
  const params=new URLSearchParams(query)
  // Existing bookmarks and links from older clients retain their exact scope.
  const page=path==='quotas'?'overview':path==='more'?'manage':path||'overview'
  return {page,target:params.get('client')||'',policy:params.get('policy')||''}
}
type Data={state:State;quota:Snapshot;devices:Device[];inventory:Inventory;stamp:number;last:number}

async function snapshot(ip:string,prev:Data|undefined):Promise<Data>{
  const [base,quota,inv]=await Promise.all([
    request<State>('/api/state'),
    request<Snapshot>('/api/quotas'),
    request<Inventory>('/admin/devices')
  ])
  const state=!ip||base.client===ip||!base.clients.includes(ip)?base:await request<State>('/api/state?client='+encodeURIComponent(ip))
  if(ip&&base.clients.includes(ip)&&state.client!==ip)throw new Error('设备归属已变更，请重新选择。')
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

function RuleLibrary({devices,client,quota,notify,revision}:{devices:Device[];client:string;quota:Snapshot;notify:Notify;revision:number}){
  const [domains,loadDomains]=useState(false)
  const ids=uniquePolicyIDs(quota.policies)
  const rows=quota.policies.filter(item=>item.native&&item.policy.clients.includes(client))
  const visible=rows.filter(item=>ids.has(item.policy.id))
  const ambiguous=rows.length!==visible.length
  return <div className="stack">
    <header className="heading"><h1>应用规则库</h1>
      <DeviceTarget page="library" devices={devices} client={client}/>
    </header>
    {client&&!rows.length&&<p role="status">尚未读取到绑定规则，请刷新核对。</p>}
    {ambiguous&&<p role="alert">绑定规则编号缺失或重复，请刷新核对。</p>}
    {visible.map(({policy,native,conflict})=><section key={policy.id} className="panel lsq">
      {conflict&&<p role="alert">设备归属冲突，请先核对 MAC 地址。</p>}
      {native&&<NativeScope native={native} target={{id:policy.id,client,disabled:conflict}}/>}
    </section>)}
    {!!visible.length&&!ambiguous&&!visible.some(item=>item.conflict)&&
      <details className="panel compact-disclosure" onToggle={e=>{if(e.currentTarget.open)loadDomains(true)}}>
        <summary>域名阻断<ChevronRight size={16}/></summary>
        {domains&&<DomainBlocks client={client} notify={notify} revision={revision}/>}
      </details>}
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
  const networkIP=page==='network'?target:''
  const [paused,pause]=useState(false)
  const [data,setData]=useState<Data>(),[counter,refresh]=useState(0)
  const [dark,theme]=useState(()=>document.documentElement.dataset.mode==='dark')
  const reload=()=>refresh(n=>n+1)
  useEffect(()=>{
    function route(){go(readRoute());window.scrollTo(0,0)}
    window.addEventListener('hashchange',route)
    return ()=>window.removeEventListener('hashchange',route)
  },[])
  useEffect(()=>{
    if(paused)return
    let stale=false,previous=data,timer:number,lastFull=0
    async function load(){
      if(document.hidden)return
      try{
        let next:Data
        if((page==='overview'||page==='rewards')&&previous&&performance.now()-lastFull<10000&&lastFull>0){
          const quota=await request<Snapshot>('/api/quotas')
          next={...previous,quota,stamp:performance.now()}
        }else{
          next=await snapshot(networkIP,previous)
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
  },[networkIP,page,counter,paused])
  function changeTheme(){
    const value=dark?'light':'dark'
    localStorage.setItem('mode',value);document.documentElement.dataset.mode=value;theme(!dark)
  }
  const managed=data?.devices.filter(d=>d.managed)??[]
  const missing=!!target && !managed.some(d=>d.ip===target)
  const actionIP=target || (managed.length===1?managed[0].ip:'')
  const nativeClients=[...new Set([...(data?.state.native_clients??[]),...(data?.quota.policies.filter(item=>item.native).flatMap(item=>item.policy.clients)??[])])]
  const native=nativeClients.includes(actionIP)
  const nativeLibrary=native||(!actionIP&&managed.length>0&&managed.every(d=>nativeClients.includes(d.ip)))
  const observe=data?.quota.observe_only===true
  const canPlan=!!data?.quota.time_plans&&!observe
  const links=allLinks.filter(link=>link.id!=='rewards'||canPlan)
  const blocked=observe&&['library','tools','maintenance'].includes(page)||page==='rewards'&&!canPlan||page==='android'&&!session.download
  const devicePage=page==='library'||page==='tools'&&!!target
  const active=blocked?'overview':devicePage?'devices':['android','logs','network','tools','maintenance'].includes(page)?'manage':page
  const release=useAndroidRelease(session.download)
  const readback=(quota:Snapshot)=>setData(current=>current&&({...current,quota,stamp:performance.now()}))
  return <div className="app">
    <header className="top">
      <Brand/>
      <nav className="primary-nav" aria-label="主菜单">
        {links.map(({id,name,icon:Icon})=><a key={id} href={'#'+id} aria-current={active===id?'page':undefined}>
          <Icon size={20}/>{name}
          {id==='manage'&&release.available&&<span className="update-dot" aria-label="有安卓更新"/>}
        </a>)}
      </nav>
      <div className="tools">
        {(['overview','devices','network','rewards'].includes(page)||devicePage&&nativeLibrary)&&<button className="icon" onClick={reload} aria-label="刷新状态"><RefreshCw size={18}/></button>}
        <button className="icon" onClick={changeTheme} aria-label={dark?'浅色模式':'深色模式'}>{dark?<Sun size={19}/>:<Moon size={19}/>}</button>
      </div>
    </header>
    <main className="content">
      {!blocked&&active!==page&&<a className="parent-link link" href={'#'+active}><ArrowLeft size={16}/>{devicePage?'设备':'管理'}</a>}
        {error&&<div role="alert">状态未同步 · {error} <button onClick={reload}>重试</button></div>}
        {page==='manage'?<div className="stack management">
          <header className="heading"><h1>管理</h1></header>
          <section className="panel settings-list">
            <a href="#network"><span className="menu-icon"><Router size={20}/></span>网络详情<ChevronRight size={18}/></a>
            {data&&!observe&&<a href="#maintenance"><span className="menu-icon"><Wrench size={20}/></span>规则维护<ChevronRight size={18}/></a>}
            <a href="#logs"><span className="menu-icon"><FileClock size={20}/></span>运行日志<ChevronRight size={18}/></a>
            {session.download&&<a href="#android"><span className="menu-icon"><Smartphone size={20}/></span>
              {release.available?'更新安卓应用':'安卓应用'}{release.file?.version&&<small>{release.file.version}</small>}<ChevronRight size={18}/></a>}
          </section>
          <RuntimeVersion notify={notify}/>
          <section className="panel settings-account">
            <span>{session.username[0].toUpperCase()}</span><strong>{session.username}</strong>
            <button onClick={signOut}><LogOut size={18}/>退出登录</button>
          </section>
        </div>
        :page==='android'&&session.download?<Android release={release}/>:page==='logs'?<Logs/>:data?<>
          {observe&&data.state.clients.length===0&&page==='overview'?<section className="panel stack">
            <header className="heading"><h1>网络观察</h1><span className="tag good">网关待命</span></header>
            <h2>等待选择 Wi-Fi 设备</h2>
            <p>当前没有指定设备。流量采集和应用计时已关闭，不会执行应用限制。</p>
            <p>测试网关 <b>{data.inventory.gateway}</b> · 下一跳 <b>{data.state.upstream}</b></p>
            <small>请先确认手机连接家庭 Wi-Fi 后的 IPv4 地址，加入观察名单后再切换网关。</small>
          </section>:page==='devices'?<Devices observeOnly={observe} nativeClients={nativeClients} lanAccess={data.state.lan_access===true} devices={data.devices} captured={data.inventory.captured} notify={notify} refresh={reload}/>
          :missing?<div role="alert">此设备已不在网关受管名单中。<a href="#devices">返回设备列表</a></div>
          :page==='rewards'&&!blocked?<Rewards key={target+'|'+policy} plan={data.quota} devices={managed} client={target} initialId={policy} notify={notify} stale={!!error} onReadback={quota=>{readback(quota);reload()}}/>
          :page==='network'?(!networkIP||data.state.client===networkIP?<Network state={data.state} quota={data.quota} devices={managed} gateway={data.inventory.gateway}/>:!error&&<p role="status">正在读取网络详情…</p>)
          :devicePage&&!blocked&&nativeLibrary?<RuleLibrary revision={counter} key={actionIP} devices={managed} client={actionIP} quota={data.quota} notify={notify}/>
          :page==='library'&&!blocked?<Library key={actionIP} devices={managed} client={actionIP} notify={notify} onChange={reload}/>
          :(page==='tools'||page==='maintenance')&&!blocked?<Maintenance client={page==='tools'?target:''} devices={managed.filter(d=>!nativeClients.includes(d.ip))} notify={notify}/>
          :<Today key={target+'|'+policy} initialPolicy={policy} initialClient={target} devices={data.devices} nativeClients={nativeClients} state={data.state}
            plan={data.quota} stamp={data.stamp} notify={notify} pause={pause} onReadback={readback}/>}
        </>:!error&&<p role="status">正在读取网关…</p>}
    </main>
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
