import {useState,type FormEvent} from 'react'
import {ArrowRight,Eye,EyeOff,LockKeyhole,UserRound,ShieldCheck,Wifi,Smartphone,Laptop} from 'lucide-react'
import {post,message} from './shared'

export type Session={authenticated:boolean;username:string;expires:number;download:boolean}
export function Brand(){
  return <span className="wordmark"><img width="36" height="36" alt="" src="/app-icon.svg"/>LAN Steward</span>
}

function RouterArt(){
  return <div className="art" aria-hidden="true">
    <img src="/assets/kitten-router.svg" alt="" width="200" height="168"/>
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
