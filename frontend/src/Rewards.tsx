import {useRef,useState} from 'react'
import {AlarmClockPlus,ChevronRight,Clock3,Minus,Plus,Settings2,Sparkles} from 'lucide-react'
import {dateTime,duration,message,post,request,type Device,type Notify} from './shared'
import {Modal,policyOrdinals,uniquePolicyIDs,type Item,type Snapshot} from './Quotas'
import {deviceLink} from './DeviceTarget'
import {Minutes,PlanEditor,TargetField,type PlanSection} from './PlanEditor'
import {adjustments,applies,award,beijing,checkAward,checkPlan,clock,dailyLeft,dateOf,defaultPlan,describe,effectivePolicy,goal,id,isToday,rewardLink,sessionLeft,targets,targetNames,timeSpan,todayWindows,type Grant,type Penalty,type PlanStatus,type Target,type TimePlan} from './timePlan'
import './rewards.css'

type Selection=Item&{time_plan:PlanStatus}
type Choice={action:'save';item:Selection;section:PlanSection}|{action:'reward';item:Selection}|{action:'penalty';item:Selection}
  |{action:'revoke';item:Selection;grant:Grant}|{action:'revoke-penalty';item:Selection;penalty:Penalty}
const titles={save:'设置计划',reward:'手动加时',penalty:'惩罚扣时',revoke:'撤销奖励','revoke-penalty':'撤销扣时'}
const receipts={save:'计划已保存',reward:'奖励已发放',penalty:'扣时已保存',revoke:'奖励已撤销','revoke-penalty':'扣时已撤销'}
type Receipt=(value:Snapshot)=>void
function scope(item:Item):string{
  return item.native?'爱快 #'+item.native.rule_id:item.policy.apps.length===1?item.policy.apps[0]:item.policy.apps.length+' 个应用'
}
function label(item:Item,devices:Device[]):string{
  const ip=item.policy.clients[0]
  const name=devices.find(d=>d.ip===ip)?.name
  return [name,ip,scope(item),!item.native&&item.policy.apps.length!==1&&item.policy.id.slice(-6)].filter(Boolean).join(' · ')
}
function optionName(item:Item,devices:Device[],ordinal:string|undefined):string{
  const ip=item.policy.clients[0]
  const name=devices.find(d=>d.ip===ip)?.name
  const device=name&&devices.filter(d=>d.name===name).length===1?name:[name,ip].filter(Boolean).join(' · ')
  return [device,ordinal,scope(item)].filter(Boolean).join(' · ')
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
  const revoking=action==='revoke'||action==='revoke-penalty'
  const [checking,review]=useState(revoking)
  const [pending,busy]=useState(false)
  const [error,fail]=useState('')
  const [discard,ask]=useState(false)
  const [reason,rename]=useState(action==='penalty'?'':'手动奖励')
  const [requestID]=useState(id)
  const options=available(item)
  const [when,schedule]=useState('today')
  const today=when==='today'
  const effective=today?item.state.day:t.tomorrow
  const total=today?t.daily_seconds:t.tomorrow_daily_seconds??0
  const left=action==='penalty'?Math.floor(total/60)*60:t.cap_seconds-t.bonus_seconds
  const [seconds,amount]=useState(Math.min(600,left||t.tomorrow_daily_seconds||0))
  const [target,aim]=useState(options[0])
  const writing=useRef(false)
  const title=titles[action]
  const clean:TimePlan={...plan,rules:plan.rules.map(r=>({...r,title:r.title.trim()}))}
  const dirty=action==='save'&&comparable(clean)!==comparable(original)
  const gross={...effectivePolicy(item),daily_seconds:p.daily_seconds+adjustments(item).daily}
  const issue=action==='save'?checkPlan(clean,item):action==='reward'?(!reason.trim()?'请填写加时原因。':checkAward(gross,seconds,left,target)):
    action!=='penalty'?'':!effective||left<60?'当天已无可扣分钟。':
      !Number.isInteger(seconds/60)||seconds<=0||seconds>left?'请输入 1 到 '+left/60+' 整分钟。':!reason.trim()?'请填写扣时原因。':''
  const dismiss=()=>{if(dirty&&!discard)ask(true);else close()}
  const submit=async()=>{
    if(!canWrite||writing.current||issue)return
    if(!checking){review(true);return}
    writing.current=true
    busy(true);fail('')
    const day=item.state.day
    const base={id:p.id,day}
    const entry={...base,request_id:requestID,title:reason.trim(),seconds}
    const body=choice.action==='save'?{...p,plan:clean}:choice.action==='revoke'?{...base,grant_id:choice.grant.id}:
      choice.action==='revoke-penalty'?{...base,penalty_id:choice.penalty.id}:
      choice.action==='penalty'?{...entry,effective_day:effective}:{...entry,target}
    try{
      const returned=await post<Snapshot>('/api/quotas/'+action,{...body,if_match:t.version})
      const fresh=await request<Snapshot>('/api/quotas')
      const matches=(snap:Snapshot)=>{
        const row=snap.policies.find(i=>i.policy.id===p.id)
        if(!row?.time_plan)return false
        if(choice.action==='save')return !!row.policy.plan&&comparable(row.policy.plan)===comparable(clean)
        if(choice.action==='penalty'||choice.action==='revoke-penalty'){
          const key=choice.action==='penalty'?'penalty-'+requestID:choice.penalty.id
          const d=row.state.rewards?.penalties?.find(v=>v.id===key)
          if(!d)return false
          return choice.action==='revoke-penalty'?!!d.revoked_at&&d.day===choice.penalty.day:
            !d.revoked_at&&d.day===effective&&d.seconds===seconds&&d.title===reason.trim()
        }
        const key=choice.action==='revoke'?choice.grant.id:'manual-'+requestID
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
        </>:choice.action==='penalty'?<>
          <strong>{effective} · 每日总额 −{seconds/60} 分钟</strong>
          <p>{reason.trim()} · 扣后总额 {duration(total-seconds)}</p>
          <p>{today?(total-seconds<=item.state.used?'确认后将立即达到每日上限。':'确认后今天生效。'):'明天北京时间零点生效，今天不变。'}实际用时、每段时长和休息不变。</p>
        </>:choice.action==='revoke-penalty'?<>
          <strong>{choice.penalty.title} · {choice.penalty.day}</strong>
          <p>撤销这笔 {choice.penalty.seconds/60} 分钟的扣时，保留其他奖惩和实际用时。</p>
        </>:choice.action==='revoke'?<>
          <strong>{choice.grant.title} · {award(choice.grant)}</strong>
          <p>实际用时保留，达到上限会立即限制。{choice.grant.rule_id?'这条规则今天不会再发放。':''}</p>
        </>:<>
          <strong>{reason.trim()} · {targetNames[target]} +{seconds/60} 分钟</strong>
          {target!=='session'&&<p>加后今日总额 {duration(gross.daily_seconds+seconds-(t.penalty_seconds??0))}</p>}
          {target!=='daily'&&<p>加后本段总额 {duration(t.session_seconds+seconds)}</p>}
          <p>仅今天有效，不解除当前休息或时段限制。</p>
        </>}
      </div>:action==='save'?<PlanEditor initial={choice.section} draft={plan} item={item} now={now} change={change}/>:
        <div className="lsq-body rw-form">
          {action==='penalty'?<>
            <div role="group" aria-label="生效日期" className="rw-chips rw-dates">
              <button aria-pressed={today} onClick={()=>schedule('today')}>今天 {item.state.day?.slice(5)}</button>
              <button aria-pressed={!today} onClick={()=>schedule('tomorrow')}>明天 {t.tomorrow?.slice(5)}</button>
            </div>
            <p>北京时间 · 总额 {duration(total)}{seconds>0&&seconds<=left?' → '+duration(total-seconds):''}</p>
          </>:<p>今天还可加 {left/60} 分钟，休息和禁用时段仍有效。</p>}
          <label>{action==='penalty'?'扣时':'加时'}原因<input maxLength={40} value={reason} onChange={e=>rename(e.currentTarget.value)}/></label>
          <Minutes label={action==='penalty'?'扣减':'加时'} seconds={seconds} max={left/60} change={amount}/>
          <div className="rw-chips rw-minutes">{[5,10,15,30].filter(n=>n*60<=left).map(n=><button key={n} aria-pressed={n*60===seconds} onClick={()=>amount(n*60)}>{n} 分钟</button>)}</div>
          {action==='reward'&&<TargetField value={target} options={options} change={aim}/>}
        </div>}
    <div className="lsq-bottom">
      {!discard&&(error||!canWrite||issue)&&<p role="alert">{error||(!canWrite?'配额或奖惩已变化，请关闭后刷新核对。':issue)}</p>}
      <div className="rw-row">{discard?<><button onClick={()=>ask(false)}>继续编辑</button><button onClick={close}>放弃修改</button></>:<>
        <button disabled={pending} onClick={()=>checking&&!revoking?review(false):dismiss()}>{checking&&!revoking?'返回修改':'取消'}</button>
        <button className="lsq-primary" disabled={pending||!!error||!!issue||!canWrite||(action==='save'&&!dirty)} onClick={()=>void submit()}>
          {pending?'正在核对…':!checking?'核对设置':action==='save'?'确认保存':action==='reward'?'发放奖励':action==='penalty'?'确认扣时':'确认撤销'}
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
  const description=!windows.length?'全天按配额使用':(block?'禁用 · ':'仅允许 · ')+windows.map(timeSpan).join('、')
  return <section className="panel rw-stack">
    <div className="rw-row"><h2><Clock3 aria-hidden size={20}/>今日时段</h2><small>北京时间 {clock(minutes)}</small></div>
    <p>{description}</p>
    {windows.length>0&&<><div role="img" aria-label={description+'，当前 '+clock(minutes)} className={'rw-timeline'+(block||!windows.length?' rw-inverse':'')}>
      {windows.map((w,i)=><span key={i} style={{left:w.start_minute/14.4+'%',width:(w.end_minute-w.start_minute)/14.4+'%'}}/>)}
      <i style={{left:minutes/14.4+'%'}}/>
    </div>
    <div aria-hidden className="rw-row rw-axis">{['00','06','12','18','24'].map(n=><small key={n}>{n}</small>)}</div>
    </>}
    {p.windows.length>0&&<details><summary>全部时段 · {block?'禁止':'仅允许'}</summary>{p.windows.map((w,i)=><p key={i}>{describe(w)}</p>)}</details>}
  </section>
}

function Goals({item,now}:{item:Selection;now:number}){
  const rules=item.policy.plan?.rules??[]
  const ledger=item.state.rewards
  const minute=beijing(now).getUTCHours()*60+beijing(now).getUTCMinutes()
  return <section className="panel rw-stack">
    <h2><Sparkles aria-hidden size={20}/>自动奖励</h2>
    {rules.map(r=>{
      const grant=ledger?.entries?.find(g=>g.day===dateOf(now)&&g.rule_id===r.id)
      const progress=ledger?.progress?.find(row=>row.rule_id===r.id)
      const state=grant?grant.revoked_at?'已撤销':'已发放':!item.policy.enabled||!r.enabled?'已暂停':
        !applies(r.period,now)?r.period.date&&r.period.date<dateOf(now)?'已过期':'非今日':
        minute<r.period.start_minute?'未开始':minute>=r.period.end_minute?'已截止':progress?.reason?'已达标 · 未发放':'进行中'
      const active=state==='进行中'&&r.threshold_seconds>1
      const value=progress?.seconds??0
      const remaining=Math.max(0,r.threshold_seconds-value)
      return <details className="rw-entry rw-goal" key={r.id}>
        <summary>
          <span className="rw-goal-info">
            <strong>{r.title}</strong>
            <span className="rw-row"><span className={grant&&!grant.revoked_at?'rw-success':''}>{active&&remaining?'还差 '+duration(remaining):state}</span><b>+{(grant??r).seconds/60} 分钟</b></span>
            {active&&<progress max={r.threshold_seconds} value={value} aria-label={r.title+'进度'}/>}
          </span>
          <ChevronRight aria-hidden size={18}/>
        </summary>
        <p>{describe(r.period)} · {goal(r)}</p>
        <small>{award(r)}{r.threshold_seconds>1&&' · 已累计 '+duration(value)}</small>
        {!grant&&progress?.reason&&<p className="lsq-warning">{progress.reason}</p>}
      </details>
    })}
    <small>按网络活跃计时，每条每天一次。</small>
  </section>
}

function BalanceSummary({item,now}:{item:Selection;now:number}){
  const {daily_seconds,session_seconds,tomorrow_daily_seconds}=item.time_plan
  const {daily,session,penalty,tomorrow}=adjustments(item)
  const left=dailyLeft(item,now)
  const segmentLeft=sessionLeft(item,now)
  const limited=item.policy.daily_seconds>0
  if(!limited&&!session_seconds)return null
  return <div className="rw-totals">
    <div className="rw-award">
      <div>
        <strong>{left!==null?'全天剩余':limited?'今日总额':'本段总额'}</strong>
        <div className="rw-count"><b>{duration(left??(limited?daily_seconds:session_seconds))}</b></div>
        {left!==null&&<span>今日总额 {duration(daily_seconds)}</span>}
      </div>
      <img src="/assets/kitten-star.svg" width="130" height="109" alt=""/>
    </div>
    {(daily>0||penalty>0)&&<div className="rw-row">
      {daily>0&&<span>全天加时 +{daily/60} 分钟</span>}
      {penalty>0&&<span>今日扣时 −{penalty/60} 分钟</span>}</div>}
    {segmentLeft!==null&&(!limited||session>0)&&<span>本段剩余 {duration(segmentLeft)}</span>}
    {(session>0||limited&&session_seconds>0)&&<div className="rw-row">{limited&&<span>本段总额 {duration(session_seconds)}</span>}
      {session>0&&<span>本段加时 +{session/60} 分钟</span>}</div>}
    {tomorrow>0&&tomorrow_daily_seconds!==undefined&&<div className="rw-row"><strong>明日扣时 −{tomorrow/60} 分钟</strong><span>明日总额 {duration(tomorrow_daily_seconds)}</span></div>}
  </div>
}

function Balance({item,now}:{item:Selection;now:number}){
  const {cap_seconds:cap,bonus_seconds:total}=item.time_plan
  const receipts=item.state.rewards?.entries?.filter(g=>g.day===item.state.day&&!g.revoked_at)??[]
  const automatic=receipts.filter(g=>g.rule_id).reduce((n,g)=>n+g.seconds,0)
  const manual=receipts.filter(g=>!g.rule_id).reduce((n,g)=>n+g.seconds,0)
  const valid=cap>0&&total>=0&&receipts.every(g=>Number.isSafeInteger(g.seconds)&&g.seconds>=0)&&automatic+manual===total
  const source=valid&&total>0&&!automatic?'今日手动加时':valid&&total>0&&!manual?'今日自动加时':'今日已奖励'
  return <section className="rw-balance rw-stack">
    <BalanceSummary item={item} now={now}/>
    <div className="rw-row rw-budget"><strong>{source} +{total/60} 分钟</strong><span>加时上限 {cap/60} 分钟</span></div>
    {!valid?<small role="alert">奖励来源待核对，请刷新记录。</small>:<>
    <div className="rw-chart" role="img" aria-label={'今日已发加时 '+total/60+' 分钟，每日上限 '+cap/60+' 分钟'}>
      {automatic>0&&<i className="rw-auto" style={{flexGrow:automatic}}/>}
      {manual>0&&<i className="rw-manual" style={{flexGrow:manual}}/>}
      {cap>total&&<i style={{flexGrow:cap-total}}/>}
    </div>
    {automatic>0&&manual>0&&<div className="rw-legend">
      <span className="rw-auto"><Sparkles size={16} aria-hidden/>自动 {automatic/60} 分钟</span>
      <span className="rw-manual"><AlarmClockPlus size={16} aria-hidden/>手动 {manual/60} 分钟</span>
    </div>}
    </>}
  </section>
}
const panels={goals:'进度',windows:'时段',entries:'记录'}
type Panel=keyof typeof panels
function initialPanel(plan:TimePlan|undefined):Panel{
  return plan?.windows.length&&!plan.rules.length?'windows':'goals'
}
type Props={plan:Snapshot;devices:Device[];client:string;initialId:string;notify:Notify;stale:boolean;onReadback:Receipt}
export function Rewards({plan,devices,client,initialId,notify,stale,onReadback}:Props){
  const [choice,open]=useState<Choice|null>(null)
  const [limit,more]=useState(5)
  const ids=uniquePolicyIDs(plan.policies)
  const eligible=plan.policies.filter((x):x is Selection=>!!x.time_plan&&(!client||x.policy.clients.includes(client)))
  const candidates=eligible.filter(x=>ids.has(x.policy.id))
  const ordinals=policyOrdinals(plan.policies)
  const [selected,choose]=useState(initialId||candidates.find(i=>i.policy.enabled)?.policy.id||candidates[0]?.policy.id||'')
  const item=candidates.find(i=>i.policy.id===selected)
  const options=client&&item ? plan.policies.filter((x):x is Selection=>!!x.time_plan&&ids.has(x.policy.id)) : candidates
  const rules=item?.policy.plan?.rules??[]
  const [panel,show]=useState<Panel>(()=>initialPanel(item?.policy.plan))
  const now=plan.server_time
  const valid=!!item&&isToday(item,now)
  const ready=valid&&!stale&&!item.conflict&&item.native?.confirmed!==false&&!!item.time_plan.version
  const ledger=item?.state.rewards
  const entries:(Grant|Penalty)[]=[...(ledger?.entries??[]),...(ledger?.penalties??[])].reverse().sort((a,b)=>b.at-a.at)
  const canDeduct=valid&&item.policy.daily_seconds>0&&item.time_plan.tomorrow===dateOf(now+86400)&&
    item.time_plan.penalty_seconds!==undefined&&item.time_plan.tomorrow_daily_seconds!==undefined
  if(!plan.time_plans||plan.observe_only)return <div role="status">此网关当前未启用时段与奖惩。<a href="#overview">返回今日</a></div>
  const verified=(fresh:Snapshot)=>{
    open(null);onReadback(fresh);more(5)
    show(choice?.action==='save'?initialPanel(fresh.policies.find(i=>i.policy.id===selected)?.policy.plan):'entries')
    if(choice)notify((fresh.mode==='preview'?'预览 · ':'')+receipts[choice.action]+'，已读回核对')
  }
  return <div className="lsq rewards">
    <div className="rw-row rw-heading"><h1>时段与奖惩</h1>
    </div>
    {eligible.length!==candidates.length&&<p role="alert">部分限制编号缺失或重复，请先核对。</p>}
    {!candidates.length?(!eligible.length&&<div className="panel rw-stack">
      <h2>先为设备设置限制</h2><a href={client?deviceLink('overview',client):'#overview'}>前往今日</a>{client&&<a href="#rewards">查看其他设备</a>}
    </div>):<>
      <div className="rw-row rw-selector">
        {item&&options.length===1?<strong>{optionName(item,devices,ordinals.get(item.policy.id))}</strong>:
        <label><select aria-label="设备与限制" value={selected} onChange={e=>{
          const next=e.currentTarget.value
          const target=options.find(i=>i.policy.id===next)
          if(!target)return
          if(client||initialId){window.location.hash=rewardLink(target);return}
          choose(next);more(5);show(initialPanel(target.policy.plan))
        }}>
          {!item&&<option value={selected} disabled>原配额已变化，请重新选择</option>}
          {options.map(i=><option key={i.policy.id} value={i.policy.id}>{optionName(i,devices,ordinals.get(i.policy.id))}{i.policy.enabled?'':'（已停用）'}</option>)}
        </select></label>}
        {client&&!item&&<a href="#rewards">全部设备</a>}
      </div>
      {plan.mode==='preview'&&<p className="tag">预览模式，设置不会影响真实网络。</p>}
      {!ready&&<p role="alert">请刷新并核对日期、设备和规则状态。</p>}
      {item&&<>
        {!item.policy.enabled?<p>配额已停用，保存计划不会自动启用。</p>:valid&&panel!=='entries'&&(item.reason||item.time_plan.restricted)&&
          <p className="lsq-warning">{item.time_plan.restricted||item.reason==='schedule'?'当前禁用，加时不改变时段。':item.reason==='rest'?'休息中，加时不会结束休息。':'已达每日上限'}</p>}
        <div className="rw-stack" key={item.policy.id}>
            <div className="focus-tabs" role="group" aria-label="奖惩视图">
              {(Object.keys(panels) as Panel[]).map(name=><button key={name} aria-pressed={panel===name} onClick={()=>show(name)}>{panels[name]}</button>)}
            </div>
            {panel==='entries'?<section aria-label="奖惩记录" className="panel rw-stack">
              {valid&&<BalanceSummary item={item} now={now}/>}
              {!entries.length&&<small>暂无记录</small>}
              {entries.slice(0,limit).map(g=>{
                if(!('target' in g)){
                  const today=g.day===item.state.day,scheduled=g.day===item.time_plan.tomorrow
                  return <div className="rw-row rw-entry" key={g.id}>
                    <div><strong>{g.title}</strong><p className="rw-minus">每日总额 −{g.seconds/60} 分钟 · {g.day}</p>
                      <small>{dateTime(g.at)} · {g.revoked_at?'已撤销':!valid?'日期待核对':today?'已生效':scheduled?'明天生效':'已到期'}</small></div>
                    {valid&&(today||scheduled)&&!g.revoked_at&&<button disabled={!ready} onClick={()=>open({action:'revoke-penalty',item,penalty:g})}>撤销</button>}
                  </div>
                }
                const current=valid&&g.day===item.state.day,ended=g.session_ended_at&&g.target==='session'
                return <div className="rw-row rw-entry" key={g.id}>
                  <div><strong>{g.title}</strong><p>{award(g)} · {g.rule_id?'自动 · '+g.app:'手动'}</p>
                    <small>{dateTime(g.at)}{g.revoked_at?' · 已撤销':!valid?' · 日期待核对':!current||ended?' · 已到期':g.session_ended_at?' · 本段已结束，今日加时仍有效':''}</small></div>
                  {current&&!g.revoked_at&&!ended&&<button disabled={!ready} onClick={()=>open({action:'revoke',item,grant:g})}>撤销</button>}
                </div>
              })}
              {limit<entries.length&&<button onClick={()=>more(n=>n+10)}>查看更多记录</button>}
            </section>:!valid?<p>请刷新当天记录。</p>:panel==='windows'?<>
              <DailyWindows item={item} now={now}/>
              <button disabled={!ready} onClick={()=>open({action:'save',item,section:'windows'})}><Clock3 size={17}/>设置时段</button>
            </>:<div className={rules.length?"rw-grid":"rw-stack"}>
              <div className="rw-stack">
                <Balance item={item} now={now}/>
                {!targets(item.policy).length?<small>请先设置每日或单次上限。</small>:
                  item.policy.enabled&&<div className="rw-actions">
                    {item.time_plan.cap_seconds-item.time_plan.bonus_seconds<60?<small>今日加时已用完</small>:
                      available(item).length>0&&<button className="lsq-primary" disabled={!ready} onClick={()=>open({action:'reward',item})}><Plus size={17}/>手动加时</button>}
                    {canDeduct&&<button className="rw-minus" disabled={!ready} onClick={()=>open({action:'penalty',item})}><Minus size={17}/>惩罚扣时</button>}
                  </div>}
              </div>
              {(!!targets(item.policy).length||!!rules.length)&&<div className="rw-stack">
                {rules.length>0&&<Goals item={item} now={now}/>}
                <button disabled={!ready} onClick={()=>open({action:'save',item,section:'rules'})}><Settings2 size={17}/>{rules.length?'编辑奖励':'设置自动奖励'}</button>
              </div>}
            </div>}
        </div>
      </>}
    </>}
    {choice&&<ActionDialog choice={choice} devices={devices} now={now} verified={verified} close={()=>open(null)}
      canWrite={ready&&item?.policy.id===choice.item.policy.id&&item.time_plan.version===choice.item.time_plan.version&&item.state.day===choice.item.state.day}/>}
  </div>
}
