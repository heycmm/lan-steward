import {useId, useState, type JSX} from 'react'
import {ArrowDown, ArrowUp, RotateCcw} from 'lucide-react'
import type {Item} from './Quotas'
import './liveTraffic.css'

type Rate = [number,number] | [number] | null
export type TrafficMinute = {end:number;samples:Rate[]}
type Props = {item:Item;now:number;at:(time:number)=>string}

function size(bytes:number):string {
  if(bytes<1024)return bytes+' B'
  const power=bytes<1024**2?1:bytes<1024**3?2:3
  const amount=bytes/1024**power
  return amount.toFixed(amount<10&&!Number.isInteger(amount)?1:0)+' '+['','KiB','MiB','GiB'][power]
}

const speed=(bytes:number|undefined):string=>bytes===undefined?'—':size(bytes)+'/s'
const x=(index:number):number=>4+index*312/59

function Series({samples,scale,index,column}:{samples:Rate[];scale:number;index:number;column:0|1}):JSX.Element{
  const id=useId()
  const y=(value:number)=>104-value/scale*98
  const segments:JSX.Element[]=[]
  let start=0, path=''
  for(let i=0;i<=samples.length;i++){
    const value=samples[i]?.[column]
    if(value!==undefined){
      if(!path)start=i
      path+=(path?' L':'M')+x(i)+' '+y(value)
    }else if(path){
      const end=i-1
      segments.push(<g key={start}>
        {start===end?<circle cx={x(start)} cy={y(samples[start]![column]!)} r="2" fill="currentColor"/>:<>
          <path d={path+' L'+x(end)+' 104 L'+x(start)+' 104 Z'} fill={'url(#'+id+')'}/>
          <path d={path} fill="none" stroke="currentColor" strokeLinejoin="round" strokeWidth="2.3" vectorEffect="non-scaling-stroke"/>
        </>}
      </g>)
      path=''
    }
  }
  const point=samples[index]?.[column]
  return <g className={column===0?'flow-down':'flow-up'}>
    <defs><linearGradient id={id} x1="0" y1="0" x2="0" y2="1">
      <stop stopColor="currentColor" stopOpacity=".22"/><stop offset="1" stopColor="currentColor" stopOpacity=".025"/>
    </linearGradient></defs>
    {segments}
    {point!==undefined&&<circle cx={x(index)} cy={y(point)} r="3.6" fill="currentColor" stroke="var(--panel)" strokeWidth="1.5"/>}
  </g>
}

export function LiveTraffic({item,now,at}:Props):JSX.Element|null {
  const [selected,select]=useState<number>()
  const {traffic,native}=item
  if(!traffic||native&&(!native.online||!native.ready||!native.confirmed))return null
  const {end,samples}=traffic
  if(!Number.isSafeInteger(end)||end<=0||end>now+1||!Array.isArray(samples)||samples.length!==60||
     !samples.every(p=>p===null||Array.isArray(p)&&p.length===(native?2:1)&&p.every(n=>Number.isSafeInteger(n)&&n>=0)))return null
  const values=samples.flatMap(p=>p?[p[0]+(p[1]??0)]:[])
  const title=native?'设备流量':'匹配流量'
  if(!values.length)return <small>{title} · 等待采样</small>
  const start=end-59, peak=Math.max(...values), scale=Math.max(1,peak)
  const pinned=selected!==undefined&&selected>=start&&selected<end
  const index=pinned?selected-start:59
  const stale=now-end>3
  const point=stale&&!pinned?null:samples[index]
  const label=!point?'无采样':native?'下载 '+speed(point[0])+'，上传 '+speed(point[1]):'匹配 '+speed(point[0])
  return <section className="flow-minute" aria-label={title}>
    <div><b>{title}</b>{pinned?
      <button type="button" onClick={()=>select(undefined)}><RotateCcw size={14}/>{at(start+index)} · 回到实时</button>
      :<small>{stale?'已暂停 · '+at(end):'近 60 秒'}</small>}</div>
    <div>
      <strong className="flow-down"><ArrowDown size={16}/>{native?'下载':'匹配'} {speed(point?.[0])}</strong>
      {native&&<strong className="flow-up"><ArrowUp size={16}/>上传 {speed(point?.[1])}</strong>}
    </div>
    <div className="flow-plot">
      <svg viewBox="0 0 320 110" preserveAspectRatio="none" aria-hidden="true">
        {[6,39,72,104].map(y=><path key={y} d={'M4 '+y+'H316'} stroke="var(--border)" fill="none"/>)}
        {pinned&&<path d={'M'+x(index)+' 4 V104'} stroke="var(--muted)" fill="none"/>}
        <Series samples={samples} scale={scale} index={index} column={0}/>
        {native&&<Series samples={samples} scale={scale} index={index} column={1}/>}
      </svg>
      <input type="range" min={0} max={59} step={1} value={index} aria-label={title+'，最近 60 秒'}
        aria-valuetext={at(start+index)+'，'+label}
        onChange={e=>select(start+e.currentTarget.valueAsNumber)}/>
    </div>
    <div><small>{at(start)}</small><small>{at(end)}</small></div>
    <div><small>合计 {size(values.reduce((sum,n)=>sum+n,0))}</small><small>峰值 {speed(peak)}</small>
      {values.length<60&&<small>有效 {values.length} 秒</small>}</div>
  </section>
}
