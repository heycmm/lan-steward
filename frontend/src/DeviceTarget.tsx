import {Monitor} from 'lucide-react'
import type {Device} from './shared'

type DevicePage='overview'|'library'|'tools'|'quotas'
export function deviceLink(page:DevicePage,ip:string):string {
  return '#'+page+'?client='+encodeURIComponent(ip)
}

const labels={overview:'查看设备',library:'拦截设备',tools:'策略设备'}
const describe=(device:Device):string=>[device.name,device.ip].filter(Boolean).join(' · ')

export function DeviceTarget({page,devices,client}:{page:keyof typeof labels;devices:Device[];client:string}){
  const label=labels[page]
  if(devices.length===1 && devices[0].ip===client){
    return <div className="device-target"><Monitor size={17}/><span>{describe(devices[0])}</span></div>
  }
  return <label className="device-target">
    <span>{label}</span>
    <select aria-label={label} value={client} onChange={e=>{location.hash=deviceLink(page,e.currentTarget.value)}}>
      <option value="" disabled>请选择受管设备</option>
      {devices.map(device=><option key={device.ip} value={device.ip}>{describe(device)}</option>)}
    </select>
  </label>
}
