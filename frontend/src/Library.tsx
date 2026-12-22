import { useEffect, useMemo, useRef, useState, type JSX } from "react";
import { Ban, BookOpen, ChevronDown, ChevronLeft, ChevronRight, CircleAlert, CircleCheck, FolderOpen, Globe, Layers, Monitor, RefreshCw, Search, ShieldCheck, Undo2, X } from "lucide-react";
import { dateTime, fmt, message, post, request, type Device, type Notify } from "./shared";
import { DeviceTarget,deviceLink } from "./DeviceTarget";
import "./library.css";

type Props = { devices:Device[]; client:string; notify:Notify; onChange:()=>void; };
type Entry = { name:string; category:string; subcategory:string; id?:number };
type Group = { name:string; members:string[] };
type Legacy = { name:string; enabled:boolean; apps:string[]; groups:string[] };
type Inventory = { entries:Entry[]; groups:Group[]; legacy:Legacy[]; captured:number };
type Catalog = { ikuai?:Omit<Inventory,"entries">; entries:Entry[]; domains:Record<string,string[]>; version:string };
type State = {
  client:string; clients:string[]; blocked:string[]; version:string; revision:number;
  demo:boolean; preview:boolean; source:string; warning:string; rows:{category:string; until:number}[]
};
type Live = { catalog:Catalog; state:State|null };
type App = Entry & { domains:string[]; blocked:boolean; terms:string };
type Review = { block:App[]; unblock:App[]; state:State };
type BlockReceipt = { blocked:string[] };
type Comparison = {
  name:string; enabled?:boolean; groups:string[]; missingGroups:string[]; categories:string[];
  hit:string[]; missing:string[]; terms:string; coverage:string;
};

export const blockingScope="限制该设备匹配的普通 DNS 查询。启用连接识别后，还会阻断已识别的目标连接。缓存内容和未识别的流量仍可能播放。";
export function ruleScope(domains:string[]):string {
  const local=domains.some(host=>host.startsWith("~"))?"以 ~ 开头的本地正则只匹配固定域名前紧邻的一段。":"";
  return "*. 覆盖根域及子域。"+local+"其余规则只匹配完整域名。精确域名和子域规则优先。";
}

const tabs = ["可执行","已拦截","全部目录","旧规则","协议组"] as const;
type Tab = typeof tabs[number];
const pageSize = 10;
const humanOrder = new Intl.Collator("zh-CN",{numeric:true});
const normalize = (s:string):string=>s.normalize("NFKC").trim().toLowerCase();
const unique = (list:string[]):string[]=>[...new Set(list.map(v=>v.trim()).filter(Boolean))];
const empty:Inventory = {entries:[],groups:[],legacy:[],captured:0};
const simulated = (s:State):boolean=>s.demo || s.preview;
const hosts = (catalog:Catalog,name:string):string[]=>{
  const list=Object.hasOwn(catalog.domains,name) ? catalog.domains[name] : [];
  return [...new Set(list)].sort();
};

async function readGateway(client:string):Promise<Live> {
  const [catalog,state]=await Promise.all([
    request<Catalog>("/api/catalog"),
    client ? request<State>("/api/state?client="+encodeURIComponent(client)) : null
  ]);
  if(!catalog.version || !Array.isArray(catalog.entries) || !catalog.domains) throw new Error("规则库数据不完整，请刷新。");
  if(Object.values(catalog.domains).some(list=>!Array.isArray(list) || list.some(item=>typeof item!=="string" || !item.trim()))) {
    throw new Error("域名列表格式异常，请重新同步规则。");
  }
  if(state && (state.client!==client || !state.clients.includes(client) || state.version!==catalog.version ||
    !Array.isArray(state.blocked))) throw new Error("设备或规则版本已变化，请刷新后核对。");
  return {catalog,state};
}

function prepare(live:Live|null, inventory:Inventory):App[] {
  const entries=new Map(inventory.entries.map(item=>[item.name,item]));
  const blocked=new Set(live?.state?.blocked);
  const active=new Set<string>();
  for(const item of live?.catalog.entries || []) {
    entries.set(item.name,{...item,id:item.id ?? entries.get(item.name)?.id});
    active.add(item.name);
  }
  for(const name of blocked) {
    if(!entries.has(name)) entries.set(name,{name,category:"未收录",subcategory:""});
  }
  return [...entries.values()].map(item=>{
    const domains=live && active.has(item.name) ? hosts(live.catalog,item.name) : [];
    return {...item,domains,blocked:blocked.has(item.name),
      terms:normalize([item.name,item.category,item.subcategory,item.id,...domains].join(" "))};
  }).sort((a,b)=>Number(!!b.domains.length)-Number(!!a.domains.length) || humanOrder.compare(a.name,b.name));
}

// Compare imported labels to live applications. Only unambiguous names may count.
function comparisons(apps:App[], inventory:Inventory):Record<"旧规则"|"协议组",Comparison[]> {
  const byName=new Map(apps.map(app=>[app.name,app]));
  const folded=new Map<string,App|null>();
  for(const app of apps) {
    const key=normalize(app.name);
    folded.set(key,folded.has(key)?null:app);
  }
  const groups=new Map(inventory.groups.map(group=>[group.name,group.members || []]));
  const categories=new Map<string,Set<string>>();
  for(const item of inventory.entries) {
    for(const label of [item.category,item.subcategory].filter(Boolean)) {
      if(!categories.has(label)) categories.set(label,new Set());
      categories.get(label)!.add(item.name);
    }
  }
  function compare(name:string,names:string[],refs:string[],enabled?:boolean):Comparison {
    const labels=unique([...names,...refs.flatMap(group=>groups.get(group)||[])]);
    const missingGroups=refs.filter(group=>!groups.get(group)?.length);
    const expanded=labels.filter(label=>!byName.has(label) && categories.has(label));
    const members=unique(labels.flatMap(label=>expanded.includes(label)?[...categories.get(label)!]:[label]));
    const hit:string[]=[],missing:string[]=[];
    for(const label of members) {
      const app=byName.get(label) || folded.get(normalize(label));
      if(app?.domains.length) hit.push(app.name);
      else missing.push(label);
    }
    const coverage=!hit.length?"无匹配":missing.length || missingGroups.length?"部分匹配":"全部匹配";
    const terms=normalize([name,...refs,...labels,...members,...hit].join(" "));
    return {name,enabled,groups:refs,missingGroups,categories:expanded,hit:unique(hit),missing,coverage,terms};
  }
  return {
    "旧规则":inventory.legacy.map(r=>compare(r.name,r.apps||[],unique(r.groups||[]),r.enabled)),
    "协议组":inventory.groups.map(g=>compare(g.name,g.members||[],[]))
  };
}

function CompareRow({item}:{item:Comparison}):JSX.Element {
  const total=item.hit.length+item.missing.length;
  return <details className="lsl-comparison">
    <summary>
      <span className="lsl-item">
        <span className="lsl-mark">{item.enabled===undefined?<Layers/>:<BookOpen/>}</span>
        <span><strong>{item.name || "未命名"}</strong>
          <small>{item.enabled!==undefined && (item.enabled?"原规则已启用 · ":"原规则已停用 · ")}
            {item.groups.length>0 && "引用 "+item.groups.length+" 组 · "}已匹配 {fmt(item.hit.length)} / {fmt(total)} 项</small>
        </span>
      </span>
      <span className={item.coverage==="全部匹配"?"lsl-good":"lsl-warn"}>{item.coverage}</span>
      <ChevronDown size={17}/>
    </summary>
    <div className="lsl-match">
      {item.groups.length>0 && <p>引用协议组　{item.groups.join("、")}</p>}
      {item.categories.length>0 && <p>按旧目录展开分类　{item.categories.join("、")}</p>}
      {item.missingGroups.length>0 && <p className="lsl-warn">未找到成员的组　{item.missingGroups.join("、")}</p>}
      {total===0 && <p>没有可比对的应用成员。</p>}
      {item.hit.length>0 && <div><strong className="lsl-good">已有域名规则 · {fmt(item.hit.length)}</strong><p>{item.hit.join("、")}</p></div>}
      {item.missing.length>0 && <div><strong className="lsl-warn">缺少对应域名 · {fmt(item.missing.length)}</strong><p>{item.missing.join("、")}</p></div>}
    </div>
  </details>;
}

function sameSelection(names:string[], expected:Set<string>):boolean {
  return names.length===expected.size && new Set(names).size===expected.size && names.every(name=>expected.has(name));
}

function matchesReview(live:Live, review:Review, expected:Set<string>):boolean {
  const state=live.state;
  return !!state && state.client===review.state.client && state.version===review.state.version &&
    state.revision===review.state.revision && simulated(state)===simulated(review.state) &&
    sameSelection(state.blocked,expected) && [...review.block,...review.unblock].every(app=>
      JSON.stringify(hosts(live.catalog,app.name))===JSON.stringify(app.domains));
}

function ReviewList({apps,title}:{apps:App[];title:string}):JSX.Element|null {
  if(!apps.length)return null;
  return <section className="lsl-diff">
    <h3>{title} · {fmt(apps.length)} 项</h3>
    {apps.map(app=><details key={app.name}>
      <summary><strong>{app.name}</strong><small>{fmt(app.domains.length)} 条域名规则</small><ChevronDown size={15}/></summary>
      <p>{ruleScope(app.domains)}</p>
      <ul className="lsl-hosts" aria-label={app.name+"的全部域名规则"} tabIndex={0}>{app.domains.map(d=><li key={d}>{d}</li>)}</ul>
    </details>)}
  </section>;
}

function Confirm({review,busy,error,close,save}:{review:Review;busy:boolean;error:string;close:()=>void;save:()=>void}):JSX.Element {
  const dialog=useRef<HTMLDialogElement>(null);
  useEffect(()=>{
    const node=dialog.current!;
    node.showModal();
    return ()=>node.close();
  },[]);
  const {block,unblock,state}=review;
  const paused=state.rows?.some(r=>r.until>Date.now()/1000 && unblock.some(app=>app.category===r.category));
  return <dialog ref={dialog} className="lsl-modal" aria-labelledby="lsl-confirm-title"
    onCancel={e=>{e.preventDefault();if(!busy)close();}}>
    <div className="lsl-line"><h2 id="lsl-confirm-title">核对手动拦截</h2>
      <button className="lsl-icon" aria-label="关闭" onClick={close} disabled={busy}><X/></button></div>
    <div className="lsl-impact">
      <strong><Monitor size={18}/>{simulated(state)?"模拟设备":"仅此设备"}　{state.client}</strong>
      <small>{state.source} · {state.revision?"订阅版本 "+state.revision:"本地规则"}</small>
    </div>
    <div className="lsl-diff-body">
      <ReviewList apps={block} title="新增拦截"/>
      <ReviewList apps={unblock} title="解除拦截"/>
      {!!block.length && <p>{blockingScope}同名应用的规则更新会继续生效。</p>}
      {!!unblock.length && <p>仅解除手动拦截，分类暂停和使用配额仍可能限制访问。</p>}
      {paused && <p className="lsl-warn">有待解除的应用所在分类正在暂停中。</p>}
      <p>{simulated(state)?"当前为模拟模式，重启后清除。":"确认后保存在网关，重启后仍然有效。"}</p>
    </div>
    {error && <p role="alert">{error}</p>}
    <div className="lsl-actions">
      <button disabled={busy} onClick={close}>{error?"返回核对":"取消"}</button>
      <button disabled={busy || !!error} className="lsl-primary" onClick={save}>
        {busy?"正在核对…":"确认保存 "+fmt(block.length+unblock.length)+" 项"}
      </button>
    </div>
  </dialog>;
}

export function NativeNotice({devices,client,page}:{devices:Device[];client:string;page:"library"|"tools"}):JSX.Element {
  return <section className="panel stack">
    <DeviceTarget page={page} devices={devices} client={client}/>
    <div><h2>此设备由爱快管理</h2>
      <p className="hint">爱快识别应用并执行原有阻断规则，NAS 负责计时。此设备不使用旁路网关的应用拦截或分类暂停。</p>
    </div>
    <a href={deviceLink("quotas",client)}>查看爱快规则与配额</a>
  </section>;
}

export function Library({devices,client,notify,onChange}:Props):JSX.Element {
  const [tab,setTab]=useState<Tab>("可执行");
  const [live,setLive]=useState<Live|null>(null);
  const [archive,setArchive]=useState<Inventory>(empty);
  const [loading,setLoading]=useState(true);
  const [error,setError]=useState("");
  const [term,setTerm]=useState("");
  const [category,setCategory]=useState("");
  const [sub,setSub]=useState("");
  const [page,setPage]=useState(0);
  const [review,setReview]=useState<Review|null>(null);
  const [pending,setPending]=useState<Set<string>>(()=>new Set());
  const [onlySelected,setOnlySelected]=useState(false);
  const [busy,setBusy]=useState(false);
  const [saveError,setSaveError]=useState("");
  const generation=useRef(0);
  const locked=useRef(false);
  const toolbar=useRef<HTMLDivElement>(null);

  async function load():Promise<void> {
    const token=++generation.current;
    setLoading(true);
    setPending(new Set());
    setOnlySelected(false);
    setError("");
    const [current,imported]=await Promise.allSettled([readGateway(client),request<Inventory>("/admin/catalog")]);
    if(token!==generation.current)return;
    const failures:string[]=[];
    if(current.status==="fulfilled")setLive(current.value);
    else {setLive(null);failures.push("网关规则读取失败。"+message(current.reason));}
    if(current.status==="fulfilled" && current.value.catalog.ikuai){
      const {catalog}=current.value;
      setArchive({entries:catalog.entries,...current.value.catalog.ikuai});
    }else if(imported.status==="fulfilled") {
      const data=imported.value;
      setArchive({entries:data.entries||[],groups:data.groups||[],legacy:data.legacy||[],captured:data.captured});
    } else {setArchive(empty);failures.push("旧目录读取失败。"+message(imported.reason));}
    setError(failures.join(" "));
    setLoading(false);
  }
  useEffect(()=>{
    setReview(null);
    setSaveError("");
    setBusy(false);
    void load();
    return ()=>{++generation.current;};
  },[client]);

  const dirty=pending.size>0;
  useEffect(()=>{
    if(!dirty && !busy)return;
    function guard(event:HashChangeEvent):void {
      if(!locked.current && window.confirm("手动拦截有未保存的修改，放弃并离开？"))return;
      event.stopImmediatePropagation();
      history.replaceState(history.state,"",event.oldURL);
    }
    function warn(event:BeforeUnloadEvent):void { event.preventDefault(); }
    window.addEventListener("hashchange",guard,true);
    window.addEventListener("beforeunload",warn);
    return ()=>{
      window.removeEventListener("hashchange",guard,true);
      window.removeEventListener("beforeunload",warn);
    };
  },[dirty,busy]);

  async function save():Promise<void> {
    if(!review || review.state.client!==client || locked.current || saveError)return;
    const {block,unblock,state}=review;
    const token=generation.current;
    locked.current=true;
    setBusy(true);
    try {
      const before=await readGateway(client);
      if(token!==generation.current)return;
      if(!matchesReview(before,review,new Set(state.blocked))) {
        throw new Error("设备状态或域名规则已变更，请刷新列表后重新选择。");
      }
      const expected=new Set(state.blocked);
      for(const app of block)expected.add(app.name);
      for(const app of unblock)expected.delete(app.name);
      let receiptError="";
      try {
        const result=await post<BlockReceipt>("/api/blocks/batch",{
          client,version:state.version,expected:state.blocked,block:block.map(app=>app.name),unblock:unblock.map(app=>app.name)
        });
        if(!Array.isArray(result.blocked) || !sameSelection(result.blocked,expected))receiptError="网关回执与预期不一致。";
      } catch(e) {
        receiptError=message(e);
      }
      // Even a failed POST response may have been committed. Reconcile with
      // a read before reporting the outcome, without resending the operation.
      if(token!==generation.current)return;
      const after=await readGateway(client).catch((e:unknown)=>{
        throw new Error(receiptError+" 无法读回保存结果，请刷新核对。"+message(e));
      });
      if(token!==generation.current)return;
      if(!matchesReview(after,review,expected))throw new Error(receiptError+" 未读回预期状态，请刷新列表后核对。");
      setLive(after);
      setReview(null);
      setPending(new Set());
      notify(receiptError?receiptError+" 当前回读已符合选择，未重复提交。":(simulated(state)?"模拟 · ":"")+client+" · 已拦截 "+block.length+" 项，解除 "+unblock.length+" 项");
      onChange();
    } catch(e) {
      if(token===generation.current)setSaveError(message(e));
    } finally {
      locked.current=false;
      if(token===generation.current)setBusy(false);
    }
  }

  const apps=useMemo(()=>prepare(live,archive),[live,archive]);
  const compared=useMemo(()=>comparisons(apps,archive),[apps,archive]);
  const counts:Record<Tab,number>={
    "可执行":apps.filter(app=>app.domains.length).length,"已拦截":apps.filter(app=>app.blocked).length,
    "全部目录":apps.length,"旧规则":compared.旧规则.length,"协议组":compared.协议组.length
  };
  const matches=tab==="旧规则" || tab==="协议组";
  const pool=apps.filter(app=>tab==="可执行"?app.domains.length:tab==="已拦截"?app.blocked:true);
  const categories=matches?["全部匹配","部分匹配","无匹配"]:unique(pool.map(a=>a.category)).sort(humanOrder.compare);
  const children=unique(pool.filter(a=>a.category===category).map(a=>a.subcategory));
  const keywords=normalize(term).split(/[\s,，、]+/).filter(Boolean);
  const found=(value:string):boolean=>!term || keywords.some(word=>value.includes(word));
  const chosen=(app:App):boolean=>app.blocked!==pending.has(app.name);
  const selectedCount=apps.filter(chosen).length;
  const changes=apps.filter(app=>pending.has(app.name));
  const removing=changes.filter(app=>app.blocked).length;
  const shown=pool.filter(app=>(!category || app.category===category) && (!sub || app.subcategory===sub) && (!onlySelected || chosen(app)) && found(app.terms));
  const editable=shown.filter(app=>app.domains.length);
  const checked=editable.filter(chosen).length;
  const reports=matches?compared[tab].filter(row=>(!category||row.coverage===category)&&found(row.terms)):[];
  const total=matches?reports.length:shown.length;
  const pages=Math.max(1,Math.ceil(total/pageSize));
  const selected=Math.min(page,pages-1);
  const start=selected*pageSize;
  const state=live?.state?.client===client?live.state:null;
  const reset=():void=>{setTerm("");setCategory("");setSub("");setPage(0);setOnlySelected(false);};
  function turn(value:number):void {
    setPage(value);
    toolbar.current?.scrollIntoView({block:"start"});
  }
  function open(items:App[]):void {
    if(!state || loading || busy || !items.length || items.some(item=>!item.domains.length))return;
    setSaveError("");
    setReview({state,block:items.filter(item=>!item.blocked),unblock:items.filter(item=>item.blocked)});
  }
  function selectApps(items:App[]):void {
    const toggled=new Set(pending);
    for(const item of items){
      if(pending.has(item.name))toggled.delete(item.name);
      else toggled.add(item.name);
    }
    setPending(toggled);
  }
  function refresh():void {
    if(!dirty || window.confirm("刷新会放弃未保存的修改，是否继续？"))void load();
  }
  return <section className="lsl">
    <div className="lsl-line lsl-title">
      <div><h1>应用规则库</h1><p>按设备管理应用拦截，爱快应用标签仅供比对。</p></div>
      <button disabled={loading || busy} onClick={refresh}><RefreshCw size={16}/>{loading?"读取中":"刷新"}</button>
    </div>
    {error && <p role="alert">{error}</p>}
    {state?.warning && <p className="lsl-warn">{state.warning}</p>}
    <div className="lsl-panel">
      <div className="lsl-line lsl-device">
        <DeviceTarget page="library" client={client} devices={devices}/>
        <small>{live?(!state?"网关目录":simulated(state)?"模拟设备":state.revision?"订阅版本 "+state.revision:"本地规则")+" · "+fmt(counts.可执行)+" 个应用可执行":loading?"正在同步状态…":"未连接网关"}</small>
      </div>
      <div className="lsl-tabs" role="group" aria-label="目录视图">
        {tabs.map(name=><button key={name} aria-pressed={name===tab} onClick={()=>{setTab(name);reset();}}>
          {name}<span>{name==="已拦截"&&!state?"—":fmt(counts[name])}</span>
        </button>)}
      </div>
      <div className="lsl-controls" ref={toolbar}>
        <label className="lsl-query"><Search size={18}/><input type="search" autoComplete="off" aria-label="搜索应用规则" value={term}
          placeholder={matches?"搜索名称、协议组或成员":"应用、分类、域名或 AppID"}
          onChange={e=>{setTerm(e.target.value);setPage(0);}}/>
          {term && <button type="button" aria-label="清除搜索" onClick={()=>{setTerm("");setPage(0);}}><X size={16}/></button>}
        </label>
        <select aria-label={matches?"匹配状态":"应用分类"} value={category} onChange={e=>{setCategory(e.target.value);setSub("");setPage(0);}}>
          <option value="">{matches?"全部状态":"全部分类"}</option>
          {categories.map(c=><option key={c}>{c}</option>)}
        </select>
        {!matches && !!category && !!children.length && <select aria-label="应用子类" value={sub} onChange={e=>{setSub(e.target.value);setPage(0);}}>
          <option value="">全部子类</option>
          {children.map(c=><option key={c}>{c}</option>)}
        </select>}
      </div>
      {state && !matches && !loading && <div className="lsl-batch">
        <div className="lsl-batch-line">
          <span>勾选拦截，取消勾选解除</span>
          <button aria-pressed={onlySelected} onClick={()=>{setOnlySelected(!onlySelected);setPage(0);}}>仅看勾选 {fmt(selectedCount)}</button>
        </div>
        <div className="lsl-batch-line">
          <span>结果已选 {checked} / {editable.length}</span>
          <button disabled={busy || checked===editable.length} onClick={()=>selectApps(editable.filter(app=>!chosen(app)))}>全选结果</button>
          <button disabled={busy || checked===0} onClick={()=>selectApps(editable.filter(chosen))}>取消勾选结果</button>
        </div>
        <small>批量操作覆盖筛选结果的所有页。{keywords.length>1?"匹配任一关键词。":"多个关键词用空格分隔。"}</small>
      </div>}
      {matches && <p className="lsl-hint"><BookOpen size={16}/>
        <span>{archive.captured>0?(live?.catalog.ikuai?"爱快采集于 ":"导入于 ")+dateTime(archive.captured)+" · ":""}只读比对。仅统计同名应用的 DNS 覆盖，原规则的启用状态、设备与时段不会自动生效。</span></p>}
      {!matches && tab==="全部目录" && <p className="lsl-hint"><Globe size={16}/>网关与爱快目录按名称合并。仅有标签的应用需要补充域名后才能拦截。</p>}
      {!state && !loading && !matches && <p className="lsl-hint"><CircleAlert size={16}/>选择设备后可以查看或更改它的拦截规则。</p>}
      {loading ? <div className="lsl-empty" role="status">正在读取网关和应用目录…</div>
        : !live && matches ? <div className="lsl-empty"><CircleAlert/><strong>网关不可用，无法核对域名覆盖。</strong></div>
        : !total ? <div className="lsl-empty"><FolderOpen size={28}/>
          <strong>{term || category || onlySelected?"未找到匹配项":tab==="已拦截"?(state?"当前设备没有应用拦截":"尚未选择设备"):matches?"未导入"+tab:"暂无可用应用"}</strong>
          {(term || category || onlySelected) && <button onClick={reset}>清除筛选</button>}</div>
        : matches ? reports.slice(start,start+pageSize).map((r,i)=><CompareRow key={tab+r.name+i} item={r}/>)
        : <div className="lsl-list">
          <div className="lsl-grid lsl-labels"><span>应用</span><span>分类</span><span>域名规则</span><span>设备操作</span></div>
          {shown.slice(start,start+pageSize).map(app=><div key={app.name} className={"lsl-grid lsl-row"+(pending.has(app.name)?" lsl-staged":"")}>
            <label className="lsl-item">
              {state && app.domains.length>0 && <input type="checkbox" aria-label={"拦截 "+app.name}
                checked={chosen(app)} disabled={busy} onChange={()=>selectApps([app])}/>}
              <span className={'lsl-mark'+(app.blocked?' is-blocked':!app.domains.length?' is-label':'')}>
              {app.blocked?<Ban/>:app.domains.length?<ShieldCheck/>:<Layers/>}</span>
              <span><strong>{app.name}</strong>{app.id!=null && <small>AppID {app.id}</small>}
              {app.blocked && <small className="lsl-warn">已拦截</small>}</span>
            </label>
            <span className="lsl-type">{app.category}{app.subcategory && <small>{app.subcategory}</small>}</span>
            <span className="lsl-dns">{app.domains.length ?
              <details><summary>{fmt(app.domains.length)} 条规则<ChevronDown size={14}/></summary>
                {app.domains.some(host=>host.startsWith("~"))&&<small>{ruleScope(app.domains)}</small>}
                <ul>{app.domains.map(host=><li key={host}>{host}</li>)}</ul></details>:<small>仅目录标签</small>}</span>
            <div className="lsl-row-action">{app.domains.length?
              pending.has(app.name)?<button className="lsl-revert" disabled={busy} onClick={()=>selectApps([app])}
                aria-label={"撤销对"+app.name+"的修改"}><Undo2 size={15}/>{app.blocked?"待解除":"待拦截"}</button>:
              <button disabled={!state || busy} onClick={()=>dirty?selectApps([app]):open([app])} aria-label={(app.blocked?"解除拦截 ":"拦截 ")+app.name}>
                {app.blocked?<CircleCheck size={15}/>:<Ban size={15}/>}{app.blocked?"解除拦截":"拦截"}</button>
              :<small>暂无映射</small>}</div>
          </div>)}
        </div>}
      {!loading && !!(live || !matches) && total>0 && <div className="lsl-line lsl-pager">
        <small role="status">共 {fmt(total)} 项</small>
        <div>
          <button aria-label="上一页" disabled={!selected} onClick={()=>turn(selected-1)}><ChevronLeft size={16}/></button>
          <select aria-label="跳转页码" value={selected} onChange={e=>turn(Number(e.target.value))}>
            {Array.from({length:pages},(_,i)=><option key={i} value={i}>{i+1} / {pages}</option>)}
          </select>
          <button aria-label="下一页" disabled={selected+1>=pages} onClick={()=>turn(selected+1)}><ChevronRight size={16}/></button>
        </div>
      </div>}
    </div>
    {dirty && state && <div className="lsl-pending">
      <span role="status">待拦截 {changes.length-removing} · 待解除 {removing}</span>
      <button disabled={busy} onClick={()=>setPending(new Set())}>还原</button>
      <button disabled={busy} className="lsl-primary" onClick={()=>open(changes)}>核对修改</button>
    </div>}
    {review && review.state.client===client && <Confirm review={review} busy={busy} error={saveError}
      close={()=>setReview(null)} save={()=>void save()}/>}
  </section>;
}
