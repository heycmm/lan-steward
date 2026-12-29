import type {Item,Policy,Snapshot} from './Quotas'

export type Target='daily'|'session'|'both'
export interface Period { date?:string; weekdays?:number[]; start_minute:number; end_minute:number }
export interface Rule {
  id:string; title:string; app:string; enabled:boolean; period:Period
  threshold_seconds:number; seconds:number; target:Target
}
export interface TimePlan { mode:'allow'|'block'; windows:Period[]; cap_seconds:number; rules:Rule[] }
interface Adjustment {
  id:string; day:string; at:number; title:string; seconds:number; revoked_at?:number
}
export type Penalty=Adjustment
export interface Grant extends Adjustment {
  app?:string; rule_id?:string; target:Target; session_ended_at?:number
}
export interface Ledger { entries?:Grant[]; penalties?:Penalty[]; progress?:{rule_id:string;seconds:number;reason?:string}[] }
export interface PlanStatus {
  apps?:string[]; version:string; cap_seconds:number; daily_seconds:number; session_seconds:number
  bonus_seconds:number; restricted:boolean; boundary:number
  penalty_seconds?:number; tomorrow?:string; tomorrow_daily_seconds?:number
  daily_remaining_seconds?:number; daily_bonus_seconds?:number; session_bonus_seconds?:number; tomorrow_penalty_seconds?:number
}
export const targetNames={daily:'今日总额',session:'本段时长',both:'今日与本段'}
export const week=['一','二','三','四','五','六','日']
export const weekdays=[1,2,3,4,5]
export const days=[...weekdays,6,7]
export const defaultPlan:TimePlan={mode:'allow',windows:[],rules:[],cap_seconds:3600}
export function effectivePolicy(item:Item):Policy{
  const t=item.time_plan
  return t?{...item.policy,daily_seconds:t.daily_seconds,session_seconds:t.session_seconds}:item.policy
}
export function rewardLink(item:Item):string{
  return '#rewards?'+new URLSearchParams({client:item.policy.clients[0],policy:item.policy.id}).toString()
}
export const id=():string=>Array.from(crypto.getRandomValues(new Uint8Array(16)),b=>b.toString(16).padStart(2,'0')).join('')
export const beijing=(now:number):Date=>new Date((now+28800)*1000)
export const dateOf=(now:number):string=>beijing(now).toISOString().slice(0,10)
export function isToday(item:Item,now:number):boolean{
  return Number.isSafeInteger(now)&&now>0&&now<8640000000000-28800&&item.state.day===dateOf(now)
}
export function todaySeconds(item:Item,now:number):number|null{
  const seconds=item.state.used
  return !item.conflict&&isToday(item,now)&&Number.isSafeInteger(seconds)&&seconds>=0&&seconds<=86400?seconds:null
}
// A zero adjusted limit is exhausted. Only the configured policy can be unlimited.
export function dailyLeft(item:Item,now:number):number|null{
  const used=todaySeconds(item,now)
  const limit=effectivePolicy(item).daily_seconds
  if(used===null||!item.policy.enabled||!item.policy.daily_seconds||!Number.isSafeInteger(limit)||limit<0)return null
  const left=Math.max(0,limit-used)
  const reported=item.time_plan?.daily_remaining_seconds
  return reported===undefined||reported===left?left:null
}
// Older gateways include spent session grants in bonus_seconds. Derive the
// active amounts from their limits, not the daily award budget.
export function adjustments(item:Item){
  const t=item.time_plan,p=item.policy
  const penalty=t?.penalty_seconds??0
  const daily=t?.daily_bonus_seconds??(t?.daily_seconds?Math.max(0,t.daily_seconds+penalty-p.daily_seconds):0)
  const session=t?.session_bonus_seconds??Math.max(0,(t?.session_seconds??0)-p.session_seconds)
  const tomorrow=t?.tomorrow_penalty_seconds??Math.max(0,p.daily_seconds-(t?.tomorrow_daily_seconds??p.daily_seconds))
  return {daily,session,penalty,tomorrow}
}
// Keep previews out of persisted totals, reward eligibility and quota edits.
export function projectedSeconds(item:Item,plan:Snapshot,now:number):number{
  const {projection:clock,native,state:s,policy:p}=item
  if(!clock||!p.enabled||plan.mode==='preview'||plan.error||item.reason||item.conflict||item.time_plan?.restricted||
     s.gap||s.pending||s.frozen||s.rest_until||!isToday(item,now)||now<plan.server_time||now-plan.server_time>7||
     !Number.isSafeInteger(s.last_sample)||s.last_sample>plan.server_time||plan.server_time-s.last_sample>3||
     !Number.isSafeInteger(clock.from)||!Number.isSafeInteger(clock.until)||clock.from<=0||clock.from>s.last_sample||
     !isToday(item,clock.from)||clock.until<=clock.from)return 0
  if(native?(!native.online||!native.ready||!native.confirmed||native.enabled||native.last_sample!==s.last_sample)
           :(!plan.healthy||plan.meter==='off'))return 0
  const limits=effectivePolicy(item)
  if(p.clock==='traffic'&&limits.session_seconds&&(!Number.isSafeInteger(s.session_used)||s.session_used<0))return 0
  return Math.max(0,Math.min(Math.min(now,clock.until)-clock.from,
    (p.daily_seconds?limits.daily_seconds:86400)-s.used,
    p.clock==='traffic'&&limits.session_seconds?limits.session_seconds-s.session_used:86400))
}
export function sessionLeft(item:Item,now:number):number|null{
  const {state:s,policy:p}=item
  const limit=effectivePolicy(item).session_seconds
  if(!p.enabled||!Number.isSafeInteger(limit)||limit<=0||item.conflict||item.reason||s.pending||s.gap||s.frozen||
     item.native?.ready===false||!isToday(item,now))return null
  if(p.clock==='elapsed'&&s.deadline>0)return Number.isSafeInteger(s.deadline)?Math.max(0,Math.min(limit,s.deadline-now)):null
  return Number.isSafeInteger(s.session_used)&&s.session_used>=0?Math.max(0,limit-s.session_used):null
}
export const clock=(n:number):string=>[Math.floor(n/60),n%60].map(i=>String(i).padStart(2,'0')).join(':')
export const timeSpan=(w:Period):string=>clock(w.start_minute)+'–'+clock(w.end_minute)
export const daysLabel=(w:Period):string=>{
  if(w.date)return w.date
  const list=w.weekdays??[]
  return list.length===7?'每天':list.join()==='1,2,3,4,5'?'周一至周五':list.join()==='6,7'?'周末':list.length?'周'+list.map(n=>week[n-1]).join('、'):'未选日期'
}
export const describe=(w:Period):string=>daysLabel(w)+' · '+timeSpan(w)
export const award=(g:Grant|Rule):string=>targetNames[g.target]+' +'+g.seconds/60+' 分钟'
export const goal=(r:Rule):string=>r.app+' · '+(r.threshold_seconds===1?'首次确认活跃':'累计满 '+r.threshold_seconds/60+' 分钟')
export const applies=(w:Period,now:number):boolean=>w.date?w.date===dateOf(now):!!w.weekdays?.includes(beijing(now).getUTCDay()||7)
export function todayWindows(plan:TimePlan,now:number):Period[]{
  const matching=plan.windows.filter(w=>applies(w,now))
  const special=matching.some(w=>w.date)
  return matching.filter(w=>!!w.date===special).sort((a,b)=>a.start_minute-b.start_minute)
}
export function targets(p:Policy):Target[]{
  const options:Target[]=[]
  if(p.daily_seconds)options.push('daily')
  if(p.session_seconds)options.push('session')
  if(options.length===2)options.push('both')
  return options
}
export function checkPeriod(w:Period):string{
  if(!w.date&&!w.weekdays?.length)return '请选择日期或重复星期。'
  if(w.start_minute<0||w.end_minute>1440||w.start_minute>=w.end_minute)return '结束须晚于开始，跨天请按零点分成两个时段。'
  return ''
}
export function overlaps(a:Period,b:Period):boolean {
  return a.date===b.date&&a.start_minute<b.end_minute&&b.start_minute<a.end_minute&&
    (!!a.date||!!a.weekdays?.some(n=>b.weekdays?.includes(n)))
}
export function checkAward(p:Policy,amount:number,limit:number,target:Target):string{
  if(!Number.isInteger(amount/60)||amount<=0||amount>limit)return '加时须为整分钟，最多 '+Math.max(0,Math.floor(limit/60))+' 分钟。'
  if(!targets(p).includes(target))return '请先设置对应的每日或每段时长。'
  if((target!=='session'&&p.daily_seconds+amount>86400)||(target!=='daily'&&p.session_seconds+amount>86400))return '加时后的上限不能超过 24 小时。'
  return ''
}
export function checkPlan(plan:TimePlan,item:Item):string{
  if(!plan.windows.length&&!item.policy.daily_seconds&&!item.policy.session_seconds)return '仅按时段控制时需要至少一个时段。'
  for(const [i,w] of plan.windows.entries()){
    const issue=checkPeriod(w)
    if(issue)return '时段 '+(i+1)+' · '+issue
    if(plan.windows.slice(0,i).some(earlier=>overlaps(w,earlier)))return '时段 '+(i+1)+' 与已有时段重叠，请调整。'
  }
  if(!Number.isInteger(plan.cap_seconds/60)||plan.cap_seconds<60||plan.cap_seconds>86400)return '每日加时上限须为 1 到 1440 整分钟。'
  for(const [i,r] of plan.rules.entries()){
    const prefix='奖励 '+(i+1)+' · '
    if(!r.title.trim())return prefix+'请填写名称。'
    if(!r.app||r.enabled&&!item.time_plan?.apps?.includes(r.app))return prefix+'请选择已受管的应用。'
    const issue=checkPeriod(r.period)||checkAward(item.policy,r.seconds,plan.cap_seconds,r.target)
    if(issue)return prefix+issue
    if(!Number.isInteger(r.threshold_seconds)||r.threshold_seconds<1||r.threshold_seconds>(r.period.end_minute-r.period.start_minute)*60)return prefix+'达标时间须在奖励时段长度以内。'
  }
  return ''
}
