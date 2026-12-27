import { useEffect, useState, type JSX } from "react";
import { Plus, RefreshCw, Trash2 } from "lucide-react";
import { message, post, request, type Notify } from "./shared";

type DomainBlock = { id:string; client:string; domain:string; ips:string[]; rule_id:number; created:number };
type View = { supported:boolean; blocks:DomainBlock[] };

export function DomainBlocks({client,notify,revision}:{client:string;notify?:Notify;revision:number}):JSX.Element {
  const [blocks,setBlocks]=useState<DomainBlock[]>([]);
  const [supported,setSupported]=useState(true);
  const [loading,setLoading]=useState(true);
  const [busy,setBusy]=useState(false);
  const [domain,setDomain]=useState("");
  const [error,setError]=useState("");
  const [readError,setReadError]=useState("");
  const disabled=busy||loading||!!readError||!supported;

  useEffect(()=>{
    if(!client||busy)return;
    let current=true;
    setLoading(true);setReadError("");
    request<View>("/api/domain-blocks?client="+encodeURIComponent(client)).then(view=>{
      if(!current)return;
      setSupported(view.supported!==false);
      setBlocks((view.blocks||[]).filter(b=>b.client===client));
    }).catch(e=>{if(current)setReadError(message(e))})
      .finally(()=>{if(current)setLoading(false)});
    return ()=>{current=false};
  },[client,revision,busy]);

  async function add():Promise<void> {
    const value=domain.trim().toLowerCase();
    if(!client||!value||disabled)return;
    if(!window.confirm("为 "+client+" 添加 "+value+" 的域名阻断？将立即拦截该设备到解析 IP 的 80、443 和 8080 端口，可能影响其他共用该 IP 的网站。"))return;
    setBusy(true);setError("");
    try {
      const view=await post<View>("/api/domain-blocks/add",{client,domain:value});
      setBlocks((view.blocks||[]).filter(b=>b.client===client));
      setDomain("");
      notify?.("已添加域名阻断 · "+value);
    } catch(e) {
      setError(message(e));
    } finally { setBusy(false); }
  }

  async function remove(block:DomainBlock):Promise<void> {
    if(disabled)return;
    if(!window.confirm("删除该域名阻断？将移除设备 "+block.client+" 到 "+block.domain+" 对应 IP 的爱快阻断规则。"))return;
    setBusy(true);setError("");
    try {
      const view=await post<View>("/api/domain-blocks/delete",{id:block.id});
      setBlocks((view.blocks||[]).filter(b=>b.client===client));
      notify?.("已删除域名阻断 · "+block.domain);
    } catch(e) {
      setError(message(e));
    } finally { setBusy(false); }
  }

  return <div className="stack" style={{marginTop:16,paddingTop:16,borderTop:"1px solid var(--line, #dce5f2)"}}>
    {supported&&<p className="hint">仅阻断解析 IP 的 80、443 和 8080 端口，可能影响共用 IP 的网站。IP 变更后需重新添加。</p>}
    {!supported && <p className="hint">当前实例未连接爱快，无法使用爱快域名阻断。</p>}
    {error && <p role="alert">上次操作未确认。{error}</p>}
    {readError && <p role="alert">无法核对域名规则，请刷新。{readError}</p>}
    {loading&&<p role="status">正在读取域名规则…</p>}
    {blocks.map(block=><div key={block.id} className="between" style={{padding:"8px 0",borderBottom:"1px solid var(--line, #eef2f7)"}}>
      <div>
        <strong>{block.domain}</strong>
        <p className="hint" style={{margin:"3px 0 0"}}>解析 IP：{block.ips.join("、")} · 爱快 ACL #{block.rule_id} · {new Date(block.created*1000).toLocaleString("zh-CN")}</p>
      </div>
      <button type="button" disabled={disabled} onClick={()=>void remove(block)} aria-label={"删除域名阻断 "+block.domain}><Trash2 size={15}/>删除</button>
    </div>)}
    {supported&&<div className="lsl-line" style={{gap:8,alignItems:"center"}}>
      <label style={{flex:1}}>
        <input type="text" aria-label="添加域名阻断" placeholder="完整域名" value={domain} disabled={disabled}
          autoComplete="off" spellCheck={false} onChange={e=>setDomain(e.target.value)}
          onKeyDown={e=>{if(e.key==="Enter"){e.preventDefault();void add();}}} />
      </label>
      <button type="button" className="lsl-primary" disabled={disabled||!domain.trim()} onClick={()=>void add()}>
        {busy?<RefreshCw size={15}/>:<Plus size={15}/>} {busy?"处理中…":"添加阻断"}
      </button>
    </div>}
  </div>;
}
