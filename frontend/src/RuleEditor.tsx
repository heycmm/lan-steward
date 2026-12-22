import { useEffect, useMemo, useRef, useState, type JSX } from "react";
import { createPortal } from "react-dom";
import { CheckCheck, ListChecks, X } from "lucide-react";
import { RulePicker, type RuleEntry, type RuleGroup, type RuleSelection } from "./RulePicker";
import { message, post, request } from "./shared";
import "./rule-editor.css";

type Target = { id:string; client:string; rule:number };
type Scope = RuleSelection & {
  version:string; client:string; mac:string; rule_id:number; enabled:boolean;
  blocking:boolean; video_app?:string; prior_labels?:string[]; entries:RuleEntry[]; available_groups:RuleGroup[];
};
type Step = "edit"|"review"|"discard"|"saved"|"uncertain";

function catalog(scope:Scope):RuleEntry[] {
  const parents=new Set(scope.entries.flatMap(e=>[e.category,e.subcategory].filter(name=>name&&name!==e.name)));
  const names=new Set(scope.entries.map(e=>e.name));
  const selected=new Set([...(scope.prior_labels||[]),...scope.protocols,...scope.available_groups.flatMap(g=>g.members)]);
  const entries=scope.entries.map(e=>parents.has(e.name)?{...e,category:"整类规则"}:e);
  return [...entries,...[...selected].filter(name=>!names.has(name)).map(name=>({
    name,category:parents.has(name)?"整类规则":"其他"
  }))];
}

function members(selection:RuleSelection,groups:RuleGroup[]):Set<string> {
  const selected=new Set(selection.groups);
  return new Set([...selection.protocols,...groups.filter(g=>selected.has(g.name)).flatMap(g=>g.members)]);
}

function same(a:string[],b:string[]):boolean {
  const chosen=new Set(a);
  return chosen.size===b.length && b.every(name=>chosen.has(name));
}
const changed=(a:RuleSelection,b:RuleSelection):boolean=>!same(a.protocols,b.protocols)||!same(a.groups,b.groups);
const difference=(a:Set<string>,b:Set<string>):string[]=>[...a].filter(name=>!b.has(name));

function ChangeList({title,names}:{title:string;names:string[]}):JSX.Element|null {
  if(!names.length)return null;
  const heading=title+" "+names.length+" 项";
  if(names.length<=10)return <p><b>{heading}</b>{names.join("、")}</p>;
  return <details><summary>{heading} · 展开名单</summary>{names.join("、")}</details>;
}

function Review({scope,draft,entries}:{scope:Scope;draft:RuleSelection;entries:RuleEntry[]}):JSX.Element {
  const before=members(scope,scope.available_groups), after=members(draft,scope.available_groups);
  const added=difference(after,before),removed=difference(before,after);
  const joined=difference(new Set(draft.groups),new Set(scope.groups));
  const detached=difference(new Set(scope.groups),new Set(draft.groups));
  const broad=entries.filter(e=>e.category==="整类规则").map(e=>e.name);
  const removedNames=new Set(removed);
  const former=new Set(broad.filter(name=>removedNames.has(name)));
  const retained=new Set(broad.filter(name=>after.has(name)));
  const covers=(names:Set<string>,e:RuleEntry):boolean=>names.has(e.category)||names.has(e.subcategory||"");
  const covered=entries.filter(e=>removedNames.has(e.name)&&covers(retained,e));
  const excluded=entries.filter(e=>covers(former,e)&&!after.has(e.name)&&!covers(retained,e)).map(e=>e.name);
  return <div className="re-review">
    <h3>核对修改 · {before.size} 项 → {after.size} 项</h3>
    <ChangeList title="按当前目录，移出整类覆盖范围" names={excluded}/>
    <ChangeList title="取消规则" names={removed}/>
    <ChangeList title="新增规则" names={added}/>
    {!!joined.length&&<p><b>选中协议组</b>{joined.join("、")}</p>}
    {!!detached.length&&<p><b>解除本设备的组引用</b>{detached.join("、")}。保留的单项不再跟随该组更新，其他设备不变。</p>}
    {!removed.length&&!added.length&&<p>应用名单相同，仅调整单项与协议组的引用。</p>}
    {!!covered.length&&<p className="re-warning">{covered.map(e=>e.name).join("、")} 仍可能被选中的整类规则覆盖。</p>}
    {scope.video_app&&removed.includes(scope.video_app)&&<p className="re-warning">已移除估算应用「{scope.video_app}」，该应用的独立观看估算设置将保留。</p>}
    <small>只调整此设备的计时和拦截范围。保留今日累计、休息时间与启停状态。</small>
  </div>;
}

function Editor({target,close}:{target:Target;close:()=>void}):JSX.Element {
  const dialog=useRef<HTMLDialogElement>(null);
  const body=useRef<HTMLDivElement>(null);
  const [scope,load]=useState<Scope>();
  const [draft,select]=useState<RuleSelection>({protocols:[],groups:[]});
  const [step,show]=useState<Step>("edit");
  const [saving,save]=useState(false);
  const [error,fail]=useState("");
  const [revision,reload]=useState(0);
  const path="/api/rule-scope/"+encodeURIComponent(target.id);
  const entries=useMemo(()=>scope?catalog(scope):[],[scope]);
  const dirty=!!scope&&changed(scope,draft);
  const count=scope?members(draft,scope.available_groups).size:0;
  useEffect(()=>{
    const node=dialog.current!;
    node.showModal();
    return ()=>node.close();
  },[]);
  useEffect(()=>{
    let current=true;
    load(undefined);fail("");show("edit");
    request<Scope>(path).then(data=>{
      if(!current)return;
      if(data.client!==target.client||data.rule_id!==target.rule||!data.version||
        !Array.isArray(data.entries)||!Array.isArray(data.available_groups)||
        !Array.isArray(data.protocols)||!Array.isArray(data.groups)){
        throw new Error("设备或规则信息已变化，关闭后请刷新页面。");
      }
      load(data);select({protocols:data.protocols,groups:data.groups});
    }).catch(e=>{if(current)fail(message(e))});
    return ()=>{current=false};
  },[path,target.client,target.rule,revision]);
  useEffect(()=>{body.current?.scrollTo(0,0)},[step]);
  function cancel():void {
    if(saving)return;
    if(step==="review"||step==="discard")show("edit");
    else if(step==="edit"&&dirty)show("discard");
    else close();
  }
  async function submit():Promise<void>{
    if(!scope||!dirty||!count||saving||step!=="review")return;
    save(true);fail("");
    try{
      const receipt=await post<RuleSelection>(path,{version:scope.version,...draft});
      if(changed(draft,receipt))throw new Error("回读结果与选择不一致，请重新读取。");
      show("saved");
      window.dispatchEvent(new Event("steward-resume"));
    }catch(e){
      fail(message(e));show("uncertain");
    }finally{save(false)}
  }
  return <dialog className="re-editor" aria-label="选择规则" ref={dialog} onCancel={event=>{event.preventDefault();cancel()}}>
    <header>
      <div><h2>选择规则 <span>爱快 #{target.rule}</span></h2>
      <small>{target.client}{scope&&" · "+scope.mac}</small></div>
      <button type="button" aria-label="关闭规则选择" onClick={cancel} disabled={saving}><X size={20}/></button>
    </header>
    <div ref={body} className="re-body">
      {error&&<p role="alert">{error}</p>}
      {!scope&&!error&&<p role="status">正在核对爱快规则和协议组…</p>}
      {scope&&<>
        {(step==="edit"||step==="review")&&<p className={scope.blocking?"re-warning":"re-status"}>
          {scope.blocking?"当前正在拦截，保存后立即调整拦截范围。":scope.enabled?"达到限额或进入休息时拦截所选应用。":"此配额已停用，保存范围不会启用配额。"}
        </p>}
        <div hidden={step!=="edit"}>
          {!scope.entries.length&&<p className="re-warning">未读取到完整爱快目录，仅列出现有协议及组成员。</p>}
          <RulePicker entries={entries} availableGroups={scope.available_groups} selection={draft} onChange={select} disabled={saving}/>
        </div>
        {step==="review"&&<Review scope={scope} draft={draft} entries={entries}/>}
        {step==="discard"&&<p>还有未保存的修改，确定要放弃吗？</p>}
        {step==="saved"&&<p className="re-done" role="status"><CheckCheck size={22}/>已保存，爱快回读一致。共 {count} 项，含 {draft.groups.length} 个组。</p>}
        {step==="uncertain"&&<p>本次未确认保存成功。请重新读取实际范围后再修改。</p>}
      </>}
    </div>
    <footer>
      {step==="edit"&&scope&&<>
        <span>{count?"已选 "+count+" 项":"至少保留一项"}</span>
        <button type="button" disabled={!dirty} onClick={()=>select({protocols:scope.protocols,groups:scope.groups})}>重置</button>
        <button type="button" className="re-primary" disabled={!count||!dirty} onClick={()=>show("review")}>核对修改</button>
      </>}
      {step==="review"&&<>
        <button type="button" disabled={saving} onClick={cancel}>返回调整</button>
        <button type="button" className="re-primary" disabled={saving} onClick={()=>void submit()}>{saving?"保存并回读中…":"确认保存"}</button>
      </>}
      {step==="discard"&&<>
        <button type="button" onClick={close}>放弃修改</button>
        <button type="button" className="re-primary" onClick={cancel}>继续编辑</button>
      </>}
      {error&&<button type="button" onClick={()=>reload(v=>v+1)}>重新读取</button>}
      {(step==="saved"||!scope||step==="uncertain")&&<button type="button" className="re-primary" onClick={close}>{step==="saved"?"完成":"关闭"}</button>}
    </footer>
  </dialog>;
}

export function RuleEditor({target,disabled}:{target:Target;disabled:boolean}):JSX.Element {
  const [open,setOpen]=useState(false);
  return <>
    <button type="button" className="lsq-primary re-open" disabled={disabled} onClick={()=>setOpen(true)}>
      <ListChecks size={17}/>选择规则
    </button>
    {open&&createPortal(<Editor target={target} close={()=>setOpen(false)}/>,document.body)}
  </>;
}
