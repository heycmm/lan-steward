import { useCallback, useEffect, useRef, useState, type JSX, type ReactNode } from "react";
import { CalendarClock, Check, ChevronDown, Download, Pause, Play, RefreshCw, Search, Sparkles, X } from "lucide-react";
import { dateTime, duration, fmt, message, post, request, type Device, type Notify } from "./shared";
import { DeviceTarget } from "./DeviceTarget";
import { blockingScope, NativeNotice, ruleScope } from "./Library";
import "./maintenance.css";

type Props = {notify: Notify; client: string};
type Row = {category:string; apps:string[]; queries:number; refused:number; high:boolean; until:number};
type DeviceState = {client:string; clients:string[]; rows:Row[]; blocked:string[]; budget:number; model:boolean; preview:boolean; demo:boolean; warning:string; version:string};
type Catalog = {version:string; domains:Record<string,string[]>};
type Decision = {app:{name:string;category:string};refused:boolean;blocked:boolean};
type Advice = {category:string; advice:{action:"observe"|"review"|"limit";reason:string}};
type Mapping = {key:string; name:string; category:string; subcategory:string; id?:number; domain:string; count:number; approved:string};
type Queue = {source:"file"|"gateway"|"demo";pending:Mapping[];approved:Mapping[];received:number;excluded:number;covered:number;generic:number;expires:string;paused:Record<string,number>};
type Schedule = {id:"subscribe"|"collect"|"publish";enabled:boolean;time:string};
type Job = Schedule & {ready:boolean;reason:string;lastAt:string;nextAt:string;message:string;running:boolean;status:"idle"|"running"|"success"|"failed"};
type Plan = {standalone?:boolean;managed:boolean;source:string;revision:number;updated:string;jobs:Job[]};
type Approval = {title:string; details:ReactNode; button:string; confirm:()=>Promise<void>};
const clock=(stamp:string):string=>stamp && !stamp.startsWith("0001") ? dateTime(Date.parse(stamp)/1000) : "暂无";
const second=():number=>Math.floor(Date.now()/1000);

function useSeconds():number {
  const [now,setNow]=useState(second);
  useEffect(()=>{
    const timer=setInterval(()=>setNow(second()),1000);
    return ()=>clearInterval(timer);
  },[]);
  return now;
}

function usePanel<T>(path:string,notify:Notify) {
  const [data,setData]=useState<T|null>(null);
  const [error,setError]=useState("");
  const [readError,setReadError]=useState("");
  const [busy,setBusy]=useState(false);
  const [approval,ask]=useState<Approval|null>(null);
  const locked=useRef(false);
  const seq=useRef(0);
  const read=useCallback(async():Promise<T>=>{
    const version=++seq.current;
    const next=await request<T>(path);
    if(version===seq.current){setData(next);setReadError("");}
    return next;
  },[path]);
  const refresh=useCallback(async():Promise<void>=>{
    if(locked.current)return;
    const version=seq.current+1;
    try{await read();}catch(e){if(version===seq.current)setReadError(message(e));}
  },[read]);
  useEffect(()=>{void refresh();return ()=>{seq.current++;};},[refresh]);
  const run=async(work:()=>Promise<void>):Promise<void>=>{
    if(locked.current)return;
    locked.current=true;
    seq.current++;
    setBusy(true);
    setError("");
    try{await work();}catch(e){setError(message(e));}
    finally{locked.current=false;setBusy(false);}
  };
  const confirm=(title:string,details:ReactNode,button:string,action:()=>Promise<void>):void=>{
    ask({title,details,button,confirm:()=>run(async()=>{ask(null);await action();})});
  };
  const problems=<>
    {(error||readError)&&<div className="lsm-error" role="alert">{error||readError}
      <button disabled={busy} onClick={()=>{setError("");void refresh();}}>重新读取</button></div>}
    {!data && !readError && <p role="status">正在读取…</p>}
    {approval && <Confirmation approval={approval} close={()=>ask(null)}/>}
  </>;
  return {data,read,refresh,run,busy,confirm,problems,notify};
}

function Confirmation({approval,close}:{approval:Approval;close:()=>void}):JSX.Element {
  const modal=useRef<HTMLDialogElement>(null);
  useEffect(()=>{
    const dialog=modal.current!;
    dialog.showModal();
    return ()=>dialog.close();
  },[]);
  return <dialog className="lsm lsm-modal" ref={modal} aria-label={approval.title} onCancel={e=>{e.preventDefault();close();}}>
    <div className="lsm-line"><h2>{approval.title}</h2><button onClick={close} aria-label="关闭"><X size={16}/></button></div>
    {approval.details}
    <div className="lsm-actions"><button onClick={close}>取消</button><button className="lsm-primary" onClick={approval.confirm}>
      <Check size={16}/>{approval.button}</button></div>
  </dialog>;
}

function DeviceTools({client,notify}:Props): JSX.Element {
  const panel=usePanel<DeviceState>("/api/state?client="+encodeURIComponent(client),notify);
  const {data,busy,run,refresh,confirm,read}=panel;
  const [term,setTerm]=useState("");
  const [result,setResult]=useState<Decision|null>(null);
  const [advice,setAdvice]=useState<Advice|null>(null);
  const now=useSeconds();
  useEffect(()=>{
    const timer=setInterval(()=>{if(!document.hidden)void refresh();},15000);
    return ()=>clearInterval(timer);
  },[refresh]);
  if(!data)return panel.problems;
  if(data.client!==client || !data.clients.includes(client))return <div role="alert">设备状态已变化，请重新选择。</div>;
  const preview=data.preview||data.demo;
  const rows=data.rows.filter(row=>row.category && row.apps?.length);
  const inspect=(row:Row):Promise<void>=>run(async()=>{
    const catalog=await request<Catalog>("/api/catalog");
    if(catalog.version!==data.version || row.apps.some(name=>!Object.hasOwn(catalog.domains,name))){
      await read();
      throw new Error("应用范围已更新，请重新审阅。");
    }
    const hosts=row.apps.flatMap(name=>catalog.domains[name]);
    const pause=row.until<=second();
    const verb=pause?"暂停 30 分钟":"恢复分类";
    confirm(verb+"？",<>
      <p>{preview?"预览 · ":""}{data.client} · {row.category} · {row.apps.length} 个应用</p>
      <p>{row.apps.join("、")}</p>
      <details><summary>{fmt(hosts.length)} 条域名规则 <ChevronDown size={14}/></summary>
        <p>{ruleScope(hosts)}</p>
        <div className="lsm-hosts">{hosts.map(host=><code key={host}>{host}</code>)}</div>
      </details>
      <p>{pause?blockingScope+"临时暂停在重启后清除。":"仅解除该分类的暂停。"}单个应用拦截和使用配额不变。</p>
    </>,verb,async()=>{
      if(!pause && row.until<=second()){await read();throw new Error("暂停已经到期。");}
      await post("/api/policy",{client:data.client,category:row.category,action:pause?"pause":"resume",version:catalog.version});
      const updated=await read();
      const found=updated.rows.find(item=>item.category===row.category);
      if(!found||(found.until>second())!==pause)throw new Error("未读到预期的分类状态，请刷新核对。");
      setResult(null);
      notify((preview?"模拟 · ":"")+row.category+(pause?" 已暂停 30 分钟":" 已恢复"));
    });
  });
  const decision=result?.blocked ? (data.blocked?.includes(result.app.name)?"拒绝 · 应用拦截":"拒绝 · 使用配额") : result?.refused?"拒绝 · 分类暂停":"放行";
  return <>
    {panel.problems}
    <div className="lsm-line">
      <p>{preview?"模拟操作，不改变真实网络。":"临时暂停仅作用于这台设备。"}</p>
      <button aria-label="刷新设备统计" disabled={busy} onClick={refresh}><RefreshCw size={15}/></button>
    </div>
    {data.warning&&<p className="lsm-warn">{data.warning}</p>}
    <div className="lsm-layout">
      <div className="lsm-card">
        <h2>分类暂停</h2>
        <p>今日共 {fmt(data.rows.reduce((sum,row)=>sum+row.queries,0))} 次 DNS 查询。计数包含后台请求，不能代表时长。</p>
        {rows.map(row=>{
          const active=row.until>now;
          return <div className="lsm-row" key={row.category}>
            <div><b>{row.category}</b>{row.high&&<span className="lsm-pill">高频</span>}
              <small>{row.apps.length} 个应用 · 查询 {fmt(row.queries)} 次 · 拒绝 {fmt(row.refused)} 次</small>
              {active&&<small className="lsm-warn">剩余 {duration(row.until-now)}</small>}</div>
            <button disabled={busy} onClick={()=>inspect(row)} aria-label={row.category+(active?" 恢复":" 暂停 30 分钟")}>
              {active?<Play size={14}/>:<Pause size={14}/>}{active?"恢复":"暂停 30 分钟"}
            </button>
          </div>;
        })}
        {!rows.length&&<p>当前没有可暂停的应用分类。</p>}
      </div>
      <div className="lsm-side">
        <div className="lsm-card">
          <h2>规则试算</h2>
          <p>输入完整域名，仅在本机匹配策略，不发起网站访问。</p>
          <form className="lsm-test" onSubmit={e=>{e.preventDefault();void run(async()=>{
            setResult(null);
            setResult(await post<Decision>("/api/check",{client:data.client,host:term.trim()}));
          });}}>
            <input type="text" aria-label="试算域名" placeholder="输入完整域名" maxLength={253} autoComplete="off" disabled={busy}
              value={term} onChange={e=>{setResult(null);setTerm(e.target.value);}}/>
            <button disabled={busy||!term.trim()} type="submit" className="lsm-primary">试算</button>
          </form>
          {result&&<div className="lsm-result" role="status">
            <b className={result.refused?"lsm-warn":"lsm-good"}>{decision}</b>
            <p>{result.app.name ? result.app.name+" · "+result.app.category : "未命中应用映射"}</p>
          </div>}
        </div>
        <div className="lsm-card">
          <h2>AI 分类分析</h2>
          <p>{data.model?"只向已配置模型发送分类名称、查询次数与参考值。模型仅给出建议。":"尚未配置模型。请在服务端设置 AI_ENDPOINT 与 AI_MODEL 后重启。"}</p>
          {data.model&&<button disabled={busy||!rows.some(row=>row.queries>0)} onClick={()=>run(async()=>{
            setAdvice(null);
            setAdvice(await post<Advice>("/api/advise",{client:data.client}));
          })}><Sparkles size={16}/>分析今日请求</button>}
          {data.model&&!rows.some(row=>row.queries>0)&&<small>今天尚无已分类的请求。</small>}
          {advice&&<div className="lsm-result" role="status"><b>{advice.category} · {({observe:"继续观察",review:"人工复核",limit:"考虑限制"})[advice.advice.action]}</b><p>{advice.advice.reason}</p></div>}
        </div>
      </div>
    </div>
  </>;
}

const sources={
  demo:["读取示例","演示使用虚构域名，仅在本次运行中生效。"],
  file:["读取本地候选","读取最近 24 小时的本地候选快照。"],
  gateway:["从爱快读取","近期访问记录仅在本机处理，点击后提取候选。"]
};

function Reviews({notify}:{notify:Notify}):JSX.Element {
  const panel=usePanel<Queue>("/api/reviews",notify);
  const {data,busy,run,confirm,refresh,read}=panel;
  const [pending,setPending]=useState(true);
  const [term,setTerm]=useState("");
  const now=useSeconds();
  if(!data)return panel.problems;
  const [verb,note]=sources[data.source];
  const expires=Date.parse(data.expires)/1000;
  const fresh=expires>now;
  const staged=fresh?data.pending||[]:[];
  const saved=data.approved||[];
  const items=(pending?staged:saved).filter(m=>[m.name,m.domain,m.category,m.subcategory,m.id].join(" ").toLowerCase().includes(term.trim().toLowerCase()));
  function inspect(item:Mapping):void {
    const action=pending?"批准":"撤销";
    confirm(action+"域名映射？",<>
      <p><b>{item.domain}</b> · {item.name} · {item.category}</p>
      <p>{pending?"仅匹配这个完整域名，不包括其子域。已生效的应用策略可能覆盖它。":"撤销此映射后，该域名不再按这条映射归类。"}</p>
      <p>{data?.source==="demo"?"操作仅用于模拟。":"将更新本机应用映射，作用于所有受管设备，不会发布到公共仓库。"}</p>
    </>,"确认"+action,async()=>{
      if(pending && expires<=second())throw new Error("候选已到期，请重新读取。");
      await post("/api/reviews/"+(pending?"approve":"revoke"),{key:item.key});
      const next=await read();
      const applied=next.approved?.some(m=>m.domain===item.domain&&m.name===item.name) || false;
      if(applied!==pending)throw new Error("映射状态与预期不符，请重新核对。");
      notify("已"+action+"映射 · "+item.name);
    });
  }
  return <>
    {panel.problems}
    <div className="lsm-line">
      <p>{note} 仅审阅重复出现且归属唯一的完整域名。</p>
      <div className="lsm-buttons">
        <button disabled={busy} aria-label="刷新审阅状态" onClick={refresh}><RefreshCw size={15}/></button>
        <button disabled={busy} className="lsm-primary" onClick={()=>run(async()=>{
          await post("/api/reviews/load",{});
          const next=await read();
          setTerm("");
          setPending(true);
          notify("已读取 "+next.received+" 条记录");
        })}><Download size={15}/>{busy?"处理中…":verb}</button>
      </div>
    </div>
    <div className="lsm-card">
      <div className="lsm-line">
        <div className="lsm-buttons">
          <button aria-pressed={pending} onClick={()=>setPending(true)}>待审阅 · {staged.length}</button>
          <button aria-pressed={!pending} onClick={()=>setPending(false)}>已批准 · {saved.length}</button>
        </div>
        <label className="lsm-search"><Search size={16}/><input type="search" aria-label="搜索映射" placeholder="搜索应用、域名或分类" value={term} onChange={e=>setTerm(e.target.value)}/></label>
      </div>
      {pending && fresh&&<p>读取 {data.received} 条 · 已覆盖 {data.covered} · 通用分类 {data.generic} · 排除 {data.excluded} · {duration(Math.floor(expires-now))} 后过期</p>}
      {items.map(m=>{
        const paused=pending?data.paused[m.category]||0:0;
        return <div className="lsm-row" key={m.key}>
          <div><b>{m.name}</b><small>{[m.category,m.subcategory,m.id!=null?"AppID "+m.id:""].filter(Boolean).join(" / ")}</small></div>
          <div className="lsm-host"><code>{m.domain}</code><small>{paused?paused+" 台设备暂停了此分类，请恢复后刷新":pending?"出现 "+m.count+" 次":clock(m.approved)+" 批准"}</small></div>
          <button disabled={busy||paused>0} onClick={()=>inspect(m)}>{pending?"审阅":"撤销"}</button>
        </div>;
      })}
      {!items.length&&<p className="lsm-empty">{term?"未匹配到应用或域名":!pending?"尚未批准映射":fresh?"没有待审阅的候选":"暂无有效候选，请读取新一批记录。"}</p>}
    </div>
  </>;
}

const jobTitles={
  subscribe:["订阅公共规则","从 GitHub 读取规则并验签，通过后在本实例启用。"],
  collect:["采集爱快规则","本机只读采集爱快官方应用目录、已识别的应用 ID 和待审域名。采集范围不含厂商私有 DPI 特征库。新域名须先审核，采集不会自动拦截。"],
  publish:["发布公共规则","将已审核的公共规则签名并发布到 heycmm/lan-steward-rules。"]
};
const jobLabels={idle:"尚未运行",running:"运行中",success:"运行成功",failed:"运行失败"};
type UpdateAction={id:Schedule["id"]}|Schedule;

function JobRow({job,managed,busy,running,submit}:{
  job:Job;managed:boolean;busy:boolean;running:boolean;submit:(action:UpdateAction)=>void;
}):JSX.Element {
  const [draft,setDraft]=useState<Schedule|null>(null);
  const {id}=job;
  const [title,note]=jobTitles[id];
  const enabled=draft?.enabled??job.enabled;
  const time=job.ready?draft?.time??job.time:job.time;
  const changed=enabled!==job.enabled||time!==job.time;
  const status=job.running?"running":job.status;
  useEffect(()=>{
    if(!changed || !managed || (!job.ready&&!job.enabled))setDraft(null);
  },[changed,managed,job.ready,job.enabled]);
  return <article className="lsm-card lsm-job" data-job={id} aria-label={title}>
    <div>
      <div className="lsm-buttons"><h2>{title}</h2><span className={"lsm-pill "+(status==="failed"?"lsm-warn":status==="success"?"lsm-good":"")}>{jobLabels[status]}</span></div>
      <p>{note}</p>
      {job.reason&&<p className="lsm-warn">{job.reason}</p>}
    </div>
    <div className="lsm-controls">
      <label><input type="checkbox" role="switch" aria-label={title+"每日定时"} checked={enabled}
        disabled={!managed||busy||(!job.ready&&!job.enabled)} onChange={e=>setDraft({id,time,enabled:e.target.checked})}/>每日定时</label>
      <input type="time" step={60} aria-label={title+"北京时间"} disabled={!managed||busy||!job.ready}
        value={time} onChange={e=>setDraft({id,enabled,time:e.target.value.slice(0,5)})}/>
      <button className="lsm-primary" disabled={busy||!managed||(!job.ready&&enabled)||!changed||!time}
        onClick={()=>submit({id,time,enabled})}>保存设置</button>
      <button disabled={busy||!managed||!job.ready||running} onClick={()=>submit({id})}>
        {job.running?"运行中…":"立即运行"}
      </button>
    </div>
    <div className="lsm-dates">
      <small><CalendarClock size={14}/>上次运行 {clock(job.lastAt)}　下次运行 {job.enabled?clock(job.nextAt):"定时关闭"}</small>
      {changed&&<small className="lsm-warn">设置尚未保存</small>}
      {job.message&&<p className={status==="failed"?"lsm-warn":""} role="status">{job.message}</p>}
    </div>
  </article>;
}

function Updates({notify}:{notify:Notify}): JSX.Element {
  const panel=usePanel<Plan>("/api/updates",notify);
  const {data,busy,confirm,run,refresh,read}=panel;
  const running=!!data?.jobs?.some(job=>job.running||job.status==="running");
  useEffect(()=>{
    if(!data?.managed)return;
    const timer=setInterval(()=>{if(!document.hidden)void refresh();},running?1800:30000);
    return ()=>clearInterval(timer);
  },[running,refresh,data?.managed]);
  if(!data)return panel.problems;
  if(data.standalone)return <>
    {panel.problems}
    <div className="lsm-line">
      <div><b>独立网关 · 离线规则</b>
        <p>{data.source}{data.revision?" · 版本 "+data.revision:""}{data.updated?" · "+clock(data.updated):""}</p></div>
      <button onClick={refresh} disabled={busy}><RefreshCw size={15}/>刷新状态</button>
    </div>
    <p>网关使用本地规则。外部订阅、爱快采集和 GitHub 发布已关闭。</p>
  </>;
  function submit(action:UpdateAction):void {
    const settings="enabled" in action;
    const commit=async():Promise<void>=>{
      await post<Plan>("/api/updates/"+(settings?"settings":"run"),action);
      const next=await read();
      const job=next.jobs.find(j=>j.id===action.id);
      if(!job || (settings && (job.enabled!==action.enabled || job.time!==action.time))){
        throw new Error("读回设置与请求不一致，请刷新任务状态。");
      }
      notify(jobTitles[action.id][0]+(settings?" · 设置已保存并核对":" · 已提交，请查看运行结果"));
    };
    if(action.id==="publish" && (!settings || action.enabled)){
      confirm(settings?"确认启用定时发布？":"确认立即发布？",<>
        <p>{settings?"每天北京时间 "+action.time:"本次"}将向公开仓库 <b>heycmm/lan-steward-rules</b> 发布签名规则。</p>
        <p>任何人都能查看已发布内容。只包含已审核的公共规则，不包含家庭访问记录、设备信息和私有候选。</p>
      </>,settings?"确认启用":"确认发布",commit);
    }else void run(commit);
  }
  return <>
    {panel.problems}
    <div className="lsm-line">
      <div><b>管理整个 Docker 实例 · 北京时间</b>
        <p>{data.source} · {data.revision?"版本 "+data.revision:"未切换签名版本"} · 更新于 {clock(data.updated)}</p></div>
      <button onClick={refresh} disabled={busy}><RefreshCw size={15}/>刷新状态</button>
    </div>
    {!data.managed&&<p className="lsm-warn">当前模式仅供查看。请在 Docker 主机运行 <code>sh start.sh review</code> 或 <code>sh start.sh gateway</code> 后管理任务。</p>}
    {data.jobs.map(job=><JobRow key={job.id} job={job} managed={data.managed} busy={busy} running={running} submit={submit}/>)}
    <p>立即运行不会改变定时计划。GitHub 令牌和签名密钥只在 Docker 主机配置。</p>
  </>;
}

const sections={policy:"设备策略",reviews:"规则审阅",updates:"规则更新"};
type Section = keyof typeof sections;
export function Maintenance({notify,client,devices,native}:Props & {devices:Device[];native:boolean}): JSX.Element {
  if(native)return <NativeNotice devices={devices} client={client} page="tools"/>;
  return <LocalMaintenance devices={devices} client={client} notify={notify}/>;
}

function LocalMaintenance({notify,client,devices}:Props & {devices:Device[]}): JSX.Element {
  const [section,setSection]=useState<Section>("policy");
  return <section className="lsm">
    <div className="lsm-tabs" role="group" aria-label="策略和维护">
      {(Object.keys(sections) as Section[]).map(key=><button key={key} aria-pressed={section===key}
        onClick={()=>setSection(key)}>{sections[key]}</button>)}
    </div>
    {section==="policy"&&<>
      <DeviceTarget page="tools" devices={devices} client={client}/>
      {client?<DeviceTools key={client} client={client} notify={notify}/>:<p>选择设备后可以管理分类暂停、试算规则和分析活动。</p>}
    </>}
    {section==="reviews"&&<Reviews notify={notify}/>}
    {section==="updates"&&<Updates notify={notify}/>}
  </section>;
}
