import {Monitor} from 'lucide-react'
import type {Device} from './shared'

type DevicePage='overview'|'library'|'tools'|'network'|'rewards'
export function deviceLink(page:DevicePage,ip:string):string {
  return '#'+page+'?client='+encodeURIComponent(ip)
}

export function policyLink(ip:string,id:string):string {
  const query=new URLSearchParams({client:ip,policy:id});
  return "#overview?"+query.toString();
}
const labels={overview:'查看设备',library:'规则设备',tools:'策略设备',network:'查看设备'}
const describe=(device:Device):string=>[device.name,device.ip].filter(Boolean).join(' · ')

export function DeviceTarget({page,devices,client,allowAll=false}:{page:keyof typeof labels;devices:Device[];client:string;allowAll?:boolean}){
  const label=labels[page]
  const selected=devices.find(d=>d.ip===client)
  if(selected&&(page==='library'||page==='tools'||!allowAll&&devices.length===1)){
    return <div className="device-target"><Monitor size={17}/><span>{describe(selected)}</span></div>
  }
  return <label className="device-target">
    <span>{label}</span>
    <select aria-label={label} value={client} onChange={e=>{location.hash=e.currentTarget.value?deviceLink(page,e.currentTarget.value):"#"+page}}>
      <option value="" disabled={!allowAll}>{allowAll?"全部受管设备":"请选择受管设备"}</option>
      {devices.map(device=><option key={device.ip} value={device.ip}>{describe(device)}</option>)}
    </select>
  </label>
}
