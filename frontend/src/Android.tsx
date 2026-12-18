import {useCallback,useEffect,useRef,useState} from 'react'
import {CheckCircle2,Copy,Download,RefreshCw,Smartphone} from 'lucide-react'
import {QRCodeSVG} from 'qrcode.react'
import {message,request} from './shared'
import './android.css'

interface Release {version:string;size:number;sha256:string;notes:string[]|null}
const installed=navigator.userAgent.match(/(?:LANSteward|iKuaiNexus)Android\/(\d+\.\d+\.\d+)/)?.[1]
const pageURL=location.origin+'/#android'
const versions=new Intl.Collator('en',{numeric:true})
const needsBrowser=!!installed&&versions.compare(installed,'1.1.3')<0

export function useAndroidRelease(enabled:boolean){
  const [file,save]=useState<Release>()
  const [busy,setBusy]=useState(false)
  const [error,fail]=useState('')
  const sequence=useRef(0)
  const check=useCallback(async()=>{
    if(!enabled)return
    const id=++sequence.current
    setBusy(true);fail('')
    try{
      const info=await request<Release>('/admin/android')
      if(id===sequence.current)save(info)
    }catch(e){
      if(id===sequence.current){save(undefined);fail(message(e))}
    }finally{if(id===sequence.current)setBusy(false)}
  },[enabled])
  useEffect(()=>{
    const visible=()=>{if(!document.hidden)void check()}
    visible()
    window.addEventListener('steward-resume',visible)
    document.addEventListener('visibilitychange',visible)
    return ()=>{sequence.current++;window.removeEventListener('steward-resume',visible);document.removeEventListener('visibilitychange',visible)}
  },[check])
  const available=!!installed&&!!file?.version&&versions.compare(file.version,installed)>0
  return {file,busy,error,available,check}
}

function BrowserLink(){
  const input=useRef<HTMLInputElement>(null)
  const [note,setNote]=useState('')
  function copy(){
    const field=input.current
    if(!field)return
    field.focus();field.select();field.setSelectionRange(0,pageURL.length)
    setNote(document.execCommand('copy')?'已复制，请在手机浏览器粘贴打开':'请长按链接复制，在手机浏览器打开')
  }
  return <div className="apk-link">
    <input type="text" aria-label="手机浏览器地址" ref={input} readOnly value={pageURL}/>
    <button onClick={copy}><Copy size={16}/>复制链接</button>
    {note&&<small role="status">{note}</small>}
  </div>
}

export function Android({release}:{release:ReturnType<typeof useAndroidRelease>}){
  const {file,busy,error,available,check}=release
  const older=!!installed&&!!file?.version&&versions.compare(installed,file.version)>0
  const title=!installed?'安卓家长端':available?'发现新版本':older?'本机版本较新':file?.version?'已是最新版本':'安卓家长端'
  const size=file?.size?Math.ceil(file.size/1024).toLocaleString('zh-CN')+' KB':''
  return <section className="stack apk-page">
    <header className="heading"><h1>安卓应用</h1>
      <button className="link" disabled={busy} onClick={()=>void check()}><RefreshCw size={16}/>{busy?'检查中…':'检查更新'}</button>
    </header>
    {error&&<p role="alert">{error}</p>}
    {file&&<article className="panel apk-grid">
      <div className="apk-info">
        <header><img alt="" src="/app-icon.svg" width="60"/><div><small>LAN Steward</small><h2>{title}</h2></div></header>
        <div className="apk-build">
          {installed&&<span>本机 {installed}</span>}
          <span>{file.version?'可用版本 '+file.version:'安装包'}</span><span>{size}</span>
        </div>
        {!!file.notes?.length&&<ul>{file.notes.map(n=><li key={n}><CheckCircle2 size={16}/>{n}</li>)}</ul>}
        {older?<p>请保留本机版本。</p>:needsBrowser?<div className="apk-legacy">
          <b>请用手机浏览器完成本次升级</b>
          <p>复制下方地址，在家庭 Wi-Fi 下用浏览器打开。登录后下载安装包，直接覆盖原版。</p>
          <BrowserLink/>
        </div>:<>
          <a className="action primary apk-get" href="/downloads/lan-steward.apk"><Download size={18}/>{installed?'保存安卓安装包':'下载安卓安装包'}{file.version?' '+file.version:''}</a>
          <p>{installed?'选择保存位置后，在文件管理器打开安装包，按系统提示安装。':'在安卓手机上打开下载的 APK，按系统提示安装。已有旧版时请直接覆盖，不用卸载。'}</p>
        </>}
        {file.sha256&&<details><summary>安装包 SHA-256</summary><code>{file.sha256}</code></details>}
      </div>
      {!installed&&<aside className="apk-scan">
        <QRCodeSVG value={pageURL} level="M" size={170} marginSize={4} title="扫描打开家长端下载页"/>
        <b><Smartphone size={17}/>手机扫码下载</b>
        <small>连接家庭 Wi-Fi，扫码后登录控制台。二维码仅含内网地址。</small>
        <BrowserLink/>
      </aside>}
    </article>}
  </section>
}
