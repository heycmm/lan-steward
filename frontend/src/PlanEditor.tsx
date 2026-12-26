import {useState} from 'react'
import {ChevronRight,Plus,Trash2} from 'lucide-react'
import type {Item} from './Quotas'
import {award,beijing,clock,dateOf,days,describe,goal,id,overlaps,targetNames,targets,week,weekdays,type Period,type Rule,type Target,type TimePlan} from './timePlan'

function TimeField({title,value,change}:{title:string;value:number;change:(n:number)=>void}){
  return <label>{title}<input type="time" required value={clock(value%1440)} onChange={e=>{
    const [hours,minutes]=e.currentTarget.value.split(':').map(Number)
    change(e.currentTarget.value?hours*60+minutes:-1)
  }}/></label>
}
function PeriodFields({value:w,today,change}:{value:Period;today:string;change:(w:Period)=>void}){
  const list=w.weekdays??[]
  const repeat=(next:number[])=>change({weekdays:next,start_minute:w.start_minute,end_minute:w.end_minute})
  const once=(date:string)=>change({date,start_minute:w.start_minute,end_minute:w.end_minute})
  return <div className="rw-period">
    <div className="rw-chips">
      <button type="button" aria-pressed={!!w.weekdays} onClick={()=>repeat(list.length?list:days)}>每周重复</button>
      <button type="button" aria-pressed={!w.weekdays} onClick={()=>once(w.date||today)}>指定日期</button>
    </div>
    {w.weekdays?<><div className="rw-chips">
      <button type="button" onClick={()=>repeat(days)}>每天</button>
      <button type="button" onClick={()=>repeat(weekdays)}>工作日</button>
      <button type="button" onClick={()=>repeat([6,7])}>周末</button>
    </div>
    <div className="rw-days">{days.map(n=><button type="button" key={n} aria-label={'周'+week[n-1]} aria-pressed={list.includes(n)} onClick={()=>repeat(list.includes(n)?list.filter(day=>day!==n):[...list,n].sort())}>{week[n-1]}</button>)}</div></>:
    <label>日期<input type="date" min={today} required value={w.date??''} onChange={e=>once(e.currentTarget.value)}/></label>}
    <div className="rw-pair">
      <TimeField title="开始" value={w.start_minute} change={start_minute=>change({...w,start_minute})}/>
      <TimeField title="截止（不含）" value={w.end_minute} change={n=>change({...w,end_minute:n===0?1440:n})}/>
    </div>
    <small>截止 00:00 即当天结束，跨天请分两段。</small>
  </div>
}

export function Minutes({label,seconds,max,change}:{label:string;seconds:number;max:number;change:(n:number)=>void}){
  return <label>{label}（分钟）<input type="number" inputMode="numeric" min={1} step={1} max={max} value={seconds>0?seconds/60:''} onChange={e=>change(Number(e.currentTarget.value)*60)}/></label>
}

export function TargetField({options,value,change}:{options:Target[];value:Target;change:(target:Target)=>void}){
  return <label>加到哪里<select value={value} onChange={e=>change(e.currentTarget.value as Target)}>{options.map(option=>
    <option key={option} value={option}>{targetNames[option]}</option>)}</select>
    <small>{value==='daily'?'仅限今天，每段时长不变。':value==='session'?'延长当前或下一段，受今日总额限制。':'同时增加，额度只扣一次。'}{value!=='daily'&&'休息后本段加时失效。'}</small>
  </label>
}
function RuleFields({rule:r,item,cap,today,change}:{rule:Rule;item:Item;cap:number;today:string;change:(r:Rule)=>void}){
  const apps=item.time_plan?.apps??[]
  const [term,filter]=useState('')
  const query=term.trim().toLocaleLowerCase()
  const matches=query?apps.filter(name=>name.toLocaleLowerCase().includes(query)):apps
  const quickPick=query!==''&&matches.length<=6
  const choose=(app:string)=>{
    change({...r,app})
    filter('')
  }
  return <div className="rw-form">
    <label className="rw-switch"><input type="checkbox" checked={r.enabled} onChange={e=>change({...r,enabled:e.currentTarget.checked})}/>启用自动奖励</label>
    <label>奖励名称<input value={r.title} maxLength={40} onChange={e=>change({...r,title:e.currentTarget.value})}/></label>
    {apps.length>12&&<label>搜索视频应用
      <input type="search" placeholder={'搜索 '+apps.length+' 个应用'} autoComplete="off" value={term} onChange={e=>filter(e.currentTarget.value)}/>
      {query&&<small role="status">{matches.length?'找到 '+matches.length+' 个应用，请选择':'没有匹配的受管应用，请换个关键词'}</small>}
      {quickPick&&r.app&&<small>当前选择 · {r.app}{!apps.includes(r.app)&&'（已移出）'}</small>}
    </label>}
    {quickPick?matches.length>0&&<div className="rw-chips" role="group" aria-label="匹配的应用">
      {matches.map(name=><button type="button" key={name} aria-pressed={name===r.app} onClick={()=>choose(name)}>{name}</button>)}
    </div>:
    <label>视频应用<select value={r.app} onChange={e=>choose(e.currentTarget.value)}>
      <option value="">选择受管应用</option>
      {r.app&&!matches.includes(r.app)&&<option value={r.app} disabled>{r.app}{apps.includes(r.app)?'（当前选择）':'（已移出）'}</option>}
      {matches.map(name=><option key={name}>{name}</option>)}
    </select></label>}
    <PeriodFields today={today} value={r.period} change={period=>change({...r,period})}/>
    <div className="rw-chips">
      <button type="button" aria-pressed={r.threshold_seconds===1} onClick={()=>change({...r,threshold_seconds:1})}>首次确认</button>
      <button type="button" aria-pressed={r.threshold_seconds!==1} onClick={()=>change({...r,threshold_seconds:300})}>累计满</button>
    </div>
    {r.threshold_seconds===1?<small>确认活跃 1 秒即发放。</small>:
      <Minutes label="累计活跃" max={r.period.end_minute-r.period.start_minute} seconds={r.threshold_seconds} change={threshold_seconds=>change({...r,threshold_seconds})}/>}
    <Minutes label="奖励时长" max={cap/60} seconds={r.seconds} change={seconds=>change({...r,seconds})}/>
    <TargetField options={targets(item.policy)} value={r.target} change={target=>change({...r,target})}/>
  </div>
}
function nextWindow(existing:Period[]):Period{
  const choices=[{weekdays,start_minute:1020,end_minute:1200},{weekdays:[6,7],start_minute:540,end_minute:720},{weekdays,start_minute:1260,end_minute:1440}]
  return choices.find(w=>!existing.some(other=>overlaps(w,other)))??choices[0]
}

export type PlanSection='windows'|'rules'
export function PlanEditor({draft,item,now,change,initial}:{draft:TimePlan;item:Item;now:number;change:(p:TimePlan)=>void;initial:PlanSection}){
  const [tab,switchTo]=useState(initial)
  const [open,show]=useState('')
  const {windows,rules,mode,cap_seconds:cap}=draft
  const opts=targets(item.policy)
  const apps=item.time_plan?.apps??[]
  const today=dateOf(now)
  const addRule=()=>{
    const rule:Rule={id:id(),title:'早看视频奖励',enabled:true,period:{date:dateOf(now+(beijing(now).getUTCHours()>=18?86400:0)),start_minute:0,end_minute:1080},
      app:apps.length===1?apps[0]:'',threshold_seconds:1,seconds:Math.min(600,cap),target:opts[0]}
    change({...draft,rules:[...rules,rule]})
    show(rule.id)
  }
  const edit=(key:string)=>show(open===key?'':key)
  return <>
    <div className="lsq-tabs"><button aria-pressed={tab==='windows'} onClick={()=>switchTo('windows')}>使用时段 · {windows.length}</button>
      <button aria-pressed={tab==='rules'} onClick={()=>switchTo('rules')}>自动奖励 · {rules.length}</button></div>
    <div key={tab} className="lsq-body rw-edit">
      {tab==='windows'?<>
        <div className="rw-chips">
          <button aria-pressed={mode==='allow'} onClick={()=>change({...draft,mode:'allow'})}>只允许这些时段</button>
          <button aria-pressed={mode==='block'} onClick={()=>change({...draft,mode:'block'})}>禁止这些时段</button>
        </div>
        <p>北京时间 · 指定日期优先，其他日期沿用原安排。</p>
        {!windows.length&&<small>全天按配额使用。</small>}
        {windows.map((w,i)=><section className="rw-part" key={i}>
          <div className="rw-row"><button aria-expanded={open==='window'+i} onClick={()=>edit('window'+i)}>{describe(w)}<ChevronRight size={15}/></button>
            <button aria-label={'移除时段 '+(i+1)} onClick={()=>{change({...draft,windows:windows.filter((_,j)=>i!==j)});show('')}}><Trash2 size={16}/></button></div>
          {open==='window'+i&&<PeriodFields value={w} today={today} change={next=>change({...draft,windows:windows.map((v,j)=>j===i?next:v)})}/>}
        </section>)}
        <button disabled={windows.length>=16} onClick={()=>{show('window'+windows.length);change({...draft,windows:[...windows,nextWindow(windows)]})}}><Plus size={16}/>添加时段</button>
      </>:<>
        <Minutes label="每日加时上限" seconds={cap} max={1440} change={cap_seconds=>change({...draft,cap_seconds})}/>
        <p>每条每天一次，手动与自动共用上限。后台流量也可能计入。</p>
        {rules.map((r,i)=><section className="rw-part" key={r.id}>
          <div className="rw-row"><button aria-expanded={open===r.id} onClick={()=>edit(r.id)}>{r.title||'未命名奖励'} · {r.enabled?'已开启':'已暂停'}<ChevronRight size={15}/></button>
            <button aria-label={'移除奖励 '+(i+1)} onClick={()=>change({...draft,rules:rules.filter(v=>v.id!==r.id)})}><Trash2 size={16}/></button></div>
          {open===r.id?<RuleFields rule={r} item={item} cap={cap} today={today} change={next=>change({...draft,rules:rules.map(v=>v.id===r.id?next:v)})}/>:
            <small>{describe(r.period)} · {goal(r)} · {award(r)}</small>}
        </section>)}
        <button disabled={rules.length>=12||!opts.length||!apps.length} onClick={addRule}><Plus size={16}/>添加奖励规则</button>
        {(!opts.length||!apps.length)&&<small>请先设置受管应用和每日或每段时长。</small>}
      </>}
    </div>
  </>
}
