import {useState,type FormEvent} from 'react'
import {ArrowRight,Eye,EyeOff,LockKeyhole,UserRound,ShieldCheck,Wifi,Smartphone,Laptop} from 'lucide-react'
import {post,message} from './shared'

export type Session={authenticated:boolean;username:string;expires:number;download:boolean}
export function Brand(){
  return <span className="wordmark"><img width="36" height="36" alt="" src="/app-icon.svg"/>LAN Steward</span>
}

function RouterArt(){
  return <div className="art" aria-hidden>
    <svg viewBox="0 0 590 400" fill="none">
      <defs>
        <linearGradient id="base" x2=".8" y2="1"><stop stopColor="#fefeff"/><stop offset="1" stopColor="#e6f2ff"/></linearGradient>
        <linearGradient id="edge"><stop stopColor="#abc6fa"/><stop offset=".45" stopColor="#e9f6ff"/><stop offset=".53" stopColor="#f6fdff"/><stop offset="1" stopColor="#82a5ed"/></linearGradient>
        <linearGradient id="glass" x2="1" y2=".7"><stop stopColor="#a6dcff"/><stop offset=".6" stopColor="#4f95ff"/><stop offset="1" stopColor="#104ae0"/></linearGradient>
        <filter id="blur" x="-50%" y="-50%" width="200%" height="200%"><feGaussianBlur stdDeviation="13"/></filter>
        <path id="lid" d="M152 190Q132 178 153 166L267 102Q294 87 322 102L437 166Q458 178 437 190L321 254Q294 269 267 254Z"/>
        <path id="shell" d="M143 178V210Q143 217 154 224L267 288Q293 303 321 288L437 224Q447 218 447 210V178L309 243H275Z"/>
      </defs>
      {[240,304,372].map(n=><ellipse key={n} cx="295" cy="216" rx={n} ry={n*.485} stroke="white" strokeWidth="1.6" opacity=".38"/>)}
      <path stroke="#fff" strokeDasharray="4 7" strokeWidth="2.5" d="M85 112L260 207M500 120L310 215M466 323L286 220"/>
      <use href="#lid" transform="translate(0 104)" fill="#1534a2" opacity=".6" filter="url(#blur)"/>
      <use href="#shell" transform="translate(0 39)" fill="url(#glass)"/>
      <use href="#lid" transform="translate(0 39)" fill="#83d7ff" stroke="#d8faff" strokeWidth="3"/>
      <use href="#lid" transform="translate(0 45)" fill="#2857d5" opacity=".9" filter="url(#blur)"/>
      <use href="#shell" fill="url(#edge)"/>
      <use href="#lid" fill="url(#base)" stroke="white" strokeWidth="3"/>
      <g stroke="#5589fc" strokeLinecap="round" strokeLinejoin="round" strokeWidth="8"><path d="M253 170L295 147L337 170L295 193Z M253 187L295 210L337 187"/></g>
      {[0,1,2,3].map(n=><circle key={n} cx={176+n*14} cy={218+n*7.8} r="4" fill={n<2?'#05c899':'#648af3'}/>)}
      {[0,1,2,3,4,5,6,7].map(n=><path key={n} stroke="#668cdc" strokeWidth="3.3" strokeLinecap="round" d={'M'+(360+9*n)+' '+(245-5*n)+' v12'}/>)}
    </svg>
    <span><Laptop/></span><span><Wifi/></span><span><Smartphone/></span>
  </div>
}

export function Login({onLogin}:{onLogin:(s:Session)=>void}){
  const [visible,show]=useState(false), [busy,wait]=useState(false), [error,fail]=useState('')
  async function submit(e:FormEvent<HTMLFormElement>){
    e.preventDefault()
    const input=new FormData(e.currentTarget)
    wait(true); fail('')
    try{
      const session=await post<Session>('/auth/login',{username:String(input.get('username')).trim(),password:input.get('password'),remember:input.has('remember')})
      if(!session.authenticated)throw new Error('登录未生效，请检查浏览器的 Cookie 设置')
      onLogin(session)
    }catch(err){fail(message(err))}finally{wait(false)}
  }
  return <main className="login">
    <aside className="splash"><Brand/><RouterArt/><div><h2>家里的网络，心里有数。</h2><p>看设备、管时间、设规则，一处就够。</p></div></aside>
    <section><form method="post" onSubmit={submit} autoComplete="on">
      <Brand/><h1>登录控制台</h1><p>使用家庭网络的独立管理账号</p>
      <label htmlFor="username">账号</label>
      <div className="input"><UserRound/><input id="username" type="text" autoCapitalize="none" autoCorrect="off" name="username" placeholder="请输入管理账号" autoComplete="username" required/></div>
      <label htmlFor="password">密码</label>
      <div className="input"><LockKeyhole/><input id="password" type={visible?'text':'password'} name="password" autoComplete="current-password" placeholder="请输入密码" required/>
        <button type="button" aria-label={visible?'隐藏密码':'显示密码'} onClick={()=>show(!visible)}>{visible?<EyeOff/>:<Eye/>}</button></div>
      <label className="remember"><input name="remember" type="checkbox" defaultChecked/>在此设备上保持登录 30 天</label>
      {error&&<p role="alert">{error}</p>}
      <button className="action primary" disabled={busy} type="submit">{busy?'正在登录…':'登录'}<ArrowRight size={19}/></button>
      <div className="secure"><ShieldCheck size={16}/>{location.protocol==='http:'?'局域网 HTTP · 请在可信网络登录':'仅限局域网访问'}</div>
    </form></section>
  </main>
}
