import {useRef,useState} from 'react'
import {CalendarClock,ChevronRight,Clock3,Plus,Settings2,Sparkles} from 'lucide-react'
import {dateTime,duration,message,post,request,type Device,type Notify} from './shared'
import {Modal,type Item,type Snapshot} from './Quotas'
import {deviceLink,policyLink} from './DeviceTarget'
import {Minutes,PlanEditor,TargetField} from './PlanEditor'
import {applies,award,beijing,checkAward,checkPlan,clock,dateOf,defaultPlan,describe,effectivePolicy,goal,id,targets,targetNames,timeSpan,todayWindows,type Grant,type PlanStatus,type Target,type TimePlan} from './timePlan'
import './rewards.css'

type Selection=Item&{time_plan:PlanStatus}
type Choice={action:'save';item:Selection}|{action:'reward';item:Selection}|{action:'revoke';item:Selection;grant:Grant}
type Receipt=(value:Snapshot)=>void
function label(item:Item,devices:Device[]):string{
  const ip=item.policy.clients[0]
  const name=devices.find(d=>d.ip===ip)?.name
  return [name,ip,item.native?'爱快 #'+item.native.rule_id:item.policy.apps.length===1?item.policy.apps[0]:item.policy.apps.length+' 个应用 · '+item.policy.id.slice(-6)].filter(Boolean).join(' · ')
}
function available(item:Item):Target[]{
  return targets(item.policy).filter(t=>t==='daily'||(!item.state.pending&&!item.state.rest_until))
}
function comparable(p:TimePlan):string{
  const date=(w:TimePlan['windows'][number])=>[w.date,w.weekdays,w.start_minute,w.end_minute]
  return JSON.stringify([p.mode,p.cap_seconds,p.windows.map(date),p.rules.map(r=>[r.id,r.title,r.enabled,r.app,date(r.period),r.threshold_seconds,r.seconds,r.target])])
}
function ActionDialog({choice,devices,now,close,verified,canWrite}:{choice:Choice;devices:Device[];now:number;close:()=>void;verified:Receipt;canWrite:boolean}){
  const {action,item}=choice
  const p=item.policy,t=item.time_plan
  const original=p.plan??defaultPlan
  const [plan,change]=useState(original)
  const [checking,review]=useState(action==='revoke')
  const [pending,busy]=useState(false)
  const [error,fail]=useState('')
  const [discard,ask]=useState(false)
  const [reason,rename]=useState('手动奖励')
  const [requestID]=useState(id)
  const options=available(item)
  const left=t.cap_seconds-t.bonus_seconds
  const [seconds,amount]=useState(Math.min(left,600))
  const [target,aim]=useState(options[0])
  const writing=useRef(false)
  const title=action==='save'?'设置计划':action==='reward'?'手动加时':'撤销奖励'
  const clean:TimePlan={...plan,rules:plan.rules.map(r=>({...r,title:r.title.trim()}))}
  const dirty=action==='save'&&comparable(clean)!==comparable(original)
  const issue=action==='save'?checkPlan(clean,item):action==='reward'?(!reason.trim()?'请填写加时原因。':checkAward(effectivePolicy(item),seconds,left,target)):''
  const dismiss=()=>{if(dirty&&!discard)ask(true);else close()}
  const submit=async()=>{
    if(!canWrite||writing.current||issue)return
    if(!checking){review(true);return}
    writing.current=true
    busy(true);fail('')
    const day=item.state.day
    const body=choice.action==='save'?{...p,plan:clean}:choice.action==='reward'?
      {id:p.id,day,request_id:requestID,title:reason.trim(),seconds,target}:
      {id:p.id,day,grant_id:choice.grant.id}
    try{
      const returned=await post<Snapshot>('/api/quotas/'+action,{...body,if_match:t.version})
      const fresh=await request<Snapshot>('/api/quotas')
      const matches=(snap:Snapshot)=>{
        const row=snap.policies.find(i=>i.policy.id===p.id)
        if(!row?.time_plan)return false
        if(choice.action==='save')return !!row.policy.plan&&comparable(row.policy.plan)===comparable(clean)
        const key=choice.action==='reward'?'manual-'+requestID:choice.grant.id
        const g=row.state.rewards?.entries?.find(g=>g.id===key&&g.day===day)
        if(!g)return false
        return choice.action==='revoke'?!!g.revoked_at:!g.revoked_at&&g.seconds===seconds&&g.target===target&&g.title===reason.trim()
      }
      if(!matches(returned)||!matches(fresh))throw new Error('回读结果与提交内容不符。')
      verified(fresh)
    }catch(e){
      fail(message(e)+' 请关闭后刷新核对，避免重复提交。')
    }finally{busy(false);writing.current=false}
  }
  return <Modal title={discard?'放弃这次修改？':checking?'确认'+title:title} busy={pending} close={dismiss}>
    <div className="rw-who">{label(item,devices)}</div>
    {discard?<div className="lsq-body"><p>计划尚未保存，放弃后仍按原设置执行。</p></div>:
      checking?<div className="lsq-body">
        {choice.action==='save'?<>
          <strong>{clean.windows.length?(clean.mode==='allow'?'仅允许这些时段':'禁止这些时段'):'全天按配额使用'}</strong>
          {clean.windows.map((w,i)=><p key={i}>{describe(w)}</p>)}
          <h3>每日加时上限 {clean.cap_seconds/60} 分钟</h3>
          {clean.rules.map(r=><p key={r.id}>{r.title} · {r.enabled?'开启':'暂停'}<br/>{describe(r.period)} · {goal(r)} · {award(r)}</p>)}
          {!clean.rules.length&&<p>无自动奖励</p>}
          <small>{p.enabled?'保存后立即按北京时间执行。':'此配额已停用，保存后仍停用。'}已用时间和已发奖励都会保留。</small>
        </>:choice.action==='reward'?<>
          <strong>{reason.trim()} · {targetNames[target]} +{seconds/60} 分钟</strong>
          <p>仅今天有效，不解除当前休息或时段限制。</p>
        </>:<>
          <strong>{choice.grant.title} · {award(choice.grant)}</strong>
          <p>实际用时保留，达到上限会立即限制。{choice.grant.rule_id?'这条规则今天不会再发放。':''}</p>
        </>}
      </div>:action==='save'?<PlanEditor draft={plan} item={item} now={now} change={change}/>:
        <div className="lsq-body rw-form">
          <p>今天还可加 {left/60} 分钟，休息和禁用时段仍有效。</p>
          <label>加时原因<input maxLength={40} value={reason} onChange={e=>rename(e.currentTarget.value)}/></label>
          <Minutes label="加时" seconds={seconds} max={left/60} change={amount}/>
          <div className="rw-chips">{[5,10,15,30].filter(n=>n*60<=left).map(n=><button key={n} aria-pressed={n*60===seconds} onClick={()=>amount(n*60)}>{n} 分钟</button>)}</div>
          <TargetField value={target} options={options} change={aim}/>
        </div>}
    <div className="lsq-bottom">
      {!discard&&(error||!canWrite||issue)&&<p role="alert">{error||(!canWrite?'配额或奖励已变化，请关闭后刷新核对。':issue)}</p>}
      <div className="rw-row">{discard?<><button onClick={()=>ask(false)}>继续编辑</button><button onClick={close}>放弃修改</button></>:<>
        <button disabled={pending} onClick={()=>checking&&action!=='revoke'?review(false):dismiss()}>{checking&&action!=='revoke'?'返回修改':'取消'}</button>
        <button className="lsq-primary" disabled={pending||!!error||!!issue||!canWrite||(action==='save'&&!dirty)} onClick={()=>void submit()}>
          {pending?'正在核对…':!checking?'核对设置':action==='save'?'确认保存':action==='reward'?'发放奖励':'确认撤销'}
        </button>
      </>}</div>
    </div>
  </Modal>
}

function DailyWindows({item,now}:{item:Selection;now:number}){
  const p=item.policy.plan??defaultPlan
  const windows=todayWindows(p,now)
  const minutes=beijing(now).getUTCHours()*60+beijing(now).getUTCMinutes()
  const block=p.mode==='block'
  return <section className="panel rw-stack">
    <div className="rw-row"><h2><Clock3 aria-hidden size={20}/>今日时段</h2><span className={'tag '+(!item.policy.enabled?'idle':item.time_plan.restricted?'warn':'good')}>{!item.policy.enabled?'已停用':item.time_plan.restricted?'时段禁用中':'时段内可用'}</span></div>
    <p>{!windows.length?'全天按配额使用':(block?'禁用 · ':'仅允许 · ')+windows.map(timeSpan).join('、')}</p>
    <div aria-label={'当前 '+clock(minutes)+'，绿色为可用时段'} className={'rw-timeline'+(block||!windows.length?' rw-inverse':'')}>
      {windows.map((w,i)=><span key={i} style={{left:w.start_minute/14.4+'%',width:(w.end_minute-w.start_minute)/14.4+'%'}}/>)}
      <i style={{left:minutes/14.4+'%'}}/>
    </div>
    <div className="rw-row rw-axis">{['00','06','12','18','24'].map(n=><small key={n}>{n}</small>)}</div>
    <small>绿色为可用时段，仍受配额和休息限制。</small>
    {p.windows.length>0&&<details><summary>全部时段 · {block?'禁止':'仅允许'}</summary>{p.windows.map((w,i)=><p key={i}>{describe(w)}</p>)}</details>}
  </section>
}

function Goals({item,now}:{item:Selection;now:number}){
  const rules=item.policy.plan?.rules??[]
  const ledger=item.state.rewards
  const minute=beijing(now).getUTCHours()*60+beijing(now).getUTCMinutes()
  return <section className="panel rw-stack">
    <div className="rw-row"><h2><Sparkles aria-hidden size={20}/>自动奖励</h2><span>每日上限 {item.time_plan.cap_seconds/60} 分钟</span></div>
    {!rules.length&&<p>在「设置计划」里选择视频应用、达标时间和延长分钟数，网关会在达标后自动加时。</p>}
    {rules.map(r=>{
      const grant=ledger?.entries?.find(g=>g.day===dateOf(now)&&g.rule_id===r.id)
      const progress=ledger?.progress?.find(row=>row.rule_id===r.id)
      const state=grant?grant.revoked_at?'已撤销':'已发放':!item.policy.enabled||!r.enabled?'已暂停':
        !applies(r.period,now)?r.period.date&&r.period.date<dateOf(now)?'已过期':'非今日':
        minute<r.period.start_minute?'未开始':minute>=r.period.end_minute?'已截止':progress?.reason?'已达标 · 未发放':'进行中'
      return <section className="rw-entry" key={r.id}>
        <div className="rw-row"><strong>{r.title}</strong><span className={'tag '+(state==='已发放'?'good':'')}>{state}</span></div>
        <small>{describe(r.period)}</small><p>{goal(r)}</p>
        <progress max={r.threshold_seconds} value={progress?.seconds??0} aria-label={r.title+'进度'}/>
        <div className="rw-row"><small>{duration(progress?.seconds??0)} / {duration(r.threshold_seconds)}</small><b>{award(r)}</b></div>
        {!grant&&progress?.reason&&<small className="lsq-warning">{progress.reason}</small>}
      </section>
    })}
  </section>
}

function Balance({item}:{item:Selection}){
  const p=effectivePolicy(item),s=item.state,t=item.time_plan
  return <section className="rw-balance rw-stack">
    <div className="rw-award">
      <div>
        <strong>今日已奖励</strong>
        <div className="rw-count"><b>+{t.bonus_seconds/60}</b> 分钟</div>
        <span>上限 {t.cap_seconds/60} 分钟</span>
      </div>
      <img src="/assets/kitten-star.svg" width="130" height="109" alt=""/>
    </div>
    <progress aria-label="今日已发加时" value={t.bonus_seconds} max={t.cap_seconds}/>
    <div className="rw-row">{!!p.daily_seconds&&<span>全天剩余 {duration(p.daily_seconds-s.used)}</span>}
      {!!p.session_seconds&&<span>本段剩余 {duration(p.session_seconds-s.session_used)}</span>}
      {!p.daily_seconds&&!p.session_seconds&&<span>仅按时段控制</span>}</div>
  </section>
}
type Props={plan:Snapshot;devices:Device[];client:string;initialId:string;notify:Notify;stale:boolean;onReadback:Receipt}
export function Rewards({plan,devices,client,initialId,notify,stale,onReadback}:Props){
  const [choice,open]=useState<Choice|null>(null)
  const [limit,more]=useState(6)
  const candidates=plan.policies.filter((x):x is Selection=>!!x.time_plan&&(!client||x.policy.clients.includes(client)))
  const [selected,choose]=useState(initialId||candidates.find(i=>i.policy.enabled)?.policy.id||candidates[0]?.policy.id||'')
  const item=candidates.find(i=>i.policy.id===selected)
  const now=plan.server_time
  const ready=!!item&&!stale&&item.state.day===dateOf(now)&&!item.conflict&&item.native?.confirmed!==false&&!!item.time_plan.version
  const entries=[...(item?.state.rewards?.entries??[])].reverse()
  if(!plan.time_plans||plan.observe_only)return <div role="status">此网关当前未启用时段与奖励。<a href="#quotas">查看配额</a></div>
  const verified=(fresh:Snapshot)=>{
    open(null);onReadback(fresh)
    notify((fresh.mode==='preview'?'预览 · ':'')+(choice?.action==='save'?'计划已保存':choice?.action==='reward'?'奖励已发放':'奖励已撤销')+'，已读回核对')
  }
  return <div className="lsq rewards">
    <div className="rw-row"><h1>时段与奖励</h1><small>北京时间 · {dateTime(now)}</small></div>
    {!candidates.length?<div className="panel rw-stack">
      <h2>请先为设备设置限制</h2><a href={client?deviceLink('quotas',client):'#quotas'}>设置配额和休息</a>{client&&<a href="#rewards">查看其他设备</a>}
    </div>:<>
      <div className="rw-row rw-selector">
        <label>设备与限制<select value={selected} onChange={e=>{choose(e.currentTarget.value);more(6)}}>
          {!item&&<option value={selected} disabled>原配额已变化，请重新选择</option>}
          {candidates.map(i=><option key={i.policy.id} value={i.policy.id}>{label(i,devices)}{i.policy.enabled?'':'（已停用）'}</option>)}
        </select></label>
        {client&&<a href="#rewards">全部设备</a>}
        {item&&<a href={policyLink(item.policy.clients[0],item.policy.id)}>调整配额与休息<ChevronRight size={15}/></a>}
      </div>
      {plan.mode==='preview'&&<p className="tag">预览模式，设置不会影响真实网络。</p>}
      {!ready&&<p role="alert">日期、设备身份或执行状态未确认，请刷新核对后再操作。</p>}
      {item&&<>
        {!item.policy.enabled&&<p>这条配额已停用，保存计划不会自动启用。</p>}
        <div className="rw-grid">
          <div className="rw-stack">
            <Balance item={item}/>
            <div className="rw-chips rw-controls">
              <button className="lsq-primary" disabled={!ready} onClick={()=>open({action:'save',item})}><Settings2 size={17}/>设置计划</button>
              <button disabled={!ready||!item.policy.enabled||item.time_plan.cap_seconds-item.time_plan.bonus_seconds<60||!available(item).length} onClick={()=>open({action:'reward',item})}><Plus size={17}/>手动加时</button>
            </div>
            <DailyWindows item={item} now={now}/>
          </div>
          <div className="rw-stack">
            <Goals item={item} now={now}/>
            <section className="panel rw-stack">
              <h2><CalendarClock aria-hidden size={20}/>奖励记录</h2>
              {!entries.length&&<small>还没有奖励。这里将显示来源、发放时间和撤销情况。</small>}
              {entries.slice(0,limit).map(g=>{
                const current=g.day===dateOf(now),ended=g.session_ended_at&&g.target==='session'
                return <div className="rw-row rw-entry" key={g.id}>
                  <div><strong>{g.title}</strong><p>{award(g)} · {g.rule_id?'自动 · '+g.app:'手动'}</p>
                    <small>{dateTime(g.at)}{g.revoked_at?' · 已撤销':!current||ended?' · 已到期':g.session_ended_at?' · 本段已结束，今日加时仍有效':''}</small></div>
                  {current&&!g.revoked_at&&!ended&&<button disabled={!ready} onClick={()=>open({action:'revoke',item,grant:g})}>撤销</button>}
                </div>
              })}
              {limit<entries.length&&<button onClick={()=>more(n=>n+10)}>查看更多记录</button>}
            </section>
          </div>
        </div>
        <small>每条规则每天发放一次，手动和自动加时共用上限。网络活跃可能包含后台流量，无法确认屏幕实际播放。</small>
      </>}
    </>}
    {choice&&<ActionDialog choice={choice} devices={devices} now={now} verified={verified} close={()=>open(null)}
      canWrite={ready&&item?.policy.id===choice.item.policy.id&&item.time_plan.version===choice.item.time_plan.version&&item.state.day===choice.item.state.day}/>}
  </div>
}
