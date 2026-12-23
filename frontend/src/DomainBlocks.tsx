import { useEffect, useState, type JSX } from "react";
import { Plus, RefreshCw, ShieldAlert, Trash2 } from "lucide-react";
import { message, post, request, type Notify } from "./shared";

type DomainBlock = { id:string; client:string; domain:string; ips:string[]; rule_id:number; created:number };
type View = { supported:boolean; blocks:DomainBlock[] };

export function DomainBlocks({client,notify}:{client:string;notify?:Notify}):JSX.Element {
  const [blocks,setBlocks]=useState<DomainBlock[]>([]);
  const [supported,setSupported]=useState(true);
  const [loading,setLoading]=useState(true);
  const [busy,setBusy]=useState(false);
  const [domain,setDomain]=useState("");
  const [error,setError]=useState("");

  async function load():Promise<void> {
    if(!client){setBlocks([]);setLoading(false);return;}
    setLoading(true);setError("");
    try {
      const view=await request<View>("/api/domain-blocks?client="+encodeURIComponent(client));
      setSupported(view.supported!==false);
      setBlocks((view.blocks||[]).filter(b=>b.client===client));
    } catch(e) {
      setError(message(e));
    } finally { setLoading(false); }
  }
  useEffect(()=>{void load();},[client]);

  async function add():Promise<void> {
    const value=domain.trim().toLowerCase();
    if(!client||!value||busy)return;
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
    if(busy)return;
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
    <div className="between">
      <div>
        <h3 style={{margin:0}}>域名级阻断</h3>
        <p className="hint" style={{margin:"4px 0 0"}}>精确到完整域名，解析为公网 IPv4 后下发到爱快 ACL；可在本页和安卓 App 中管理，不需要手工改路由器。仅支持已绑定爱快的设备。</p>
      </div>
      <button type="button" className="icon" disabled={loading||busy} onClick={()=>void load()} aria-label="刷新域名阻断"><RefreshCw size={16}/></button>
    </div>
    {!supported && <p className="hint">当前实例未连接爱快，无法使用爱快域名阻断。</p>}
    {error && <p role="alert">{error}</p>}
    {!loading && !blocks.length && <p className="hint">暂无域名阻断规则。</p>}
    {blocks.map(block=><div key={block.id} className="between" style={{padding:"8px 0",borderBottom:"1px solid var(--line, #eef2f7)"}}>
      <div>
        <strong>{block.domain}</strong>
        <p className="hint" style={{margin:"3px 0 0"}}>解析 IP：{block.ips.join("、")} · 爱快 ACK #{block.rule_id} · {new Date(block.created*1000).toLocaleString("zh-CN")}</p>
      </div>
      <button type="button" disabled={busy} onClick={()=>void remove(block)} aria-label={"删除域名阻断 "+block.domain}><Trash2 size={15}/>删除</button>
    </div>)}
    <div className="lsl-line" style={{gap:8,alignItems:"center"}}>
      <label style={{flex:1}}>
        <span className="hint" style={{display:"block",marginBottom:4}}>添加域名（完整主机名，如 gate-obt.nqf.qq.com）</span>
        <input type="text" aria-label="添加域名阻断" placeholder="gate-obt.nqf.qq.com" value={domain} disabled={busy||!supported}
          autoComplete="off" spellCheck={false} onChange={e=>setDomain(e.target.value)}
          onKeyDown={e=>{if(e.key==="Enter"){e.preventDefault();void add();}}} />
      </label>
      <button type="button" className="lsl-primary" disabled={busy||!supported||!domain.trim()} onClick={()=>void add()}>
        {busy?<RefreshCw size={15}/>:<Plus size={15}/>} {busy?"处理中…":"添加阻断"}
      </button>
    </div>
    <p className="hint"><ShieldAlert size={14}/> 添加后会创建一条仅限本设备的爱快 ACL：阻断到解析 IP 的 80/443/8080 端口；删除后立即撤销。IP 变更后需删除后重新添加。</p>
  </div>;
}
