import { useEffect, useMemo, useRef, useState, type JSX, type ReactNode, type PointerEvent as ReactPointerEvent, type MouseEvent as ReactMouseEvent } from "react";
import { Gift, Activity, ArrowLeft, Check, ChevronDown, ChevronRight, Coffee, Copy, Ellipsis, Monitor, Pause, Pencil, Play, Plus, Radio, RefreshCw, Search, Timer, Trash2, X } from "lucide-react";
import { duration as elapsed, message as errorText, fmt, request, post, type Device } from "./shared";
import { RulePicker, type RuleEntry, type RuleGroup } from "./RulePicker";
import { RuleEditor } from "./RuleEditor";
import {policyLink} from "./DeviceTarget";
import {effectivePolicy, rewardLink, sessionLeft, todaySeconds, type TimePlan, type PlanStatus, type Ledger} from "./timePlan";
import "./quotas.css";

type Props = {devices: Device[]; nativeClients:string[]; lanAccess:boolean; initialClient: string; initialPolicy?:string; notify: (message: string) => void};
export type VideoPolicy={video_app?:string;video_gap_seconds?:number};
export type Policy = VideoPolicy & {
  plan?:TimePlan;
  id: string; enabled: boolean; clients: string[]; apps: string[]; clock: "elapsed"|"traffic";
  daily_seconds: number; session_seconds: number; rest_seconds: number; threshold_bps: number;
};
export type Inspection = {enabled:boolean; ready:boolean; identified:number; tracked:number; denied:number};
export type Coverage = {app_flows?:Record<string,number>; app_connections?:Record<string,number>};
export type TrafficSample = {estimated_today?:number;estimated_session?:number;last_sample:number; last_charged?:number; pending?:boolean; gap:boolean; frozen:boolean; rest_until:number};
type SessionReading = {
  mode:"compare"|"enforce"; since:number; reports:number; candidate_seconds:number;
  estimated_seconds:number; charged_seconds:number; last_report_at:number; last_added:number;
  status:string; min_bytes:number;
};
type TrialReading = {
  since:number; charged_seconds:number; estimated_seconds:number; buffered_seconds:number; pending_seconds:number;
  periodic_events:number; batches:number; observed_seconds:number; missing_seconds:number; report_interval_seconds:number;
  cutoff_seconds:number; learned:boolean; buffer_seconds:number; bytes_per_second:number; rate_samples:number;
  votes:number; trees:number; status:string;
};
export type LocalSession={
  session?:SessionReading & {window_seconds:number;peak_bytes:number};
};
export type LocalOptions={
  observe_only?:boolean;
  local_session_mode?:"off"|SessionReading["mode"];
  local_connection_only?:boolean;
};
export const connectionScope="连接级阻断，未识别连接放行。已收录域名仍受 DNS 限制，不按 IP 拦截或计时。";
export type NativeRule={
  session?:SessionReading;
  trial?:TrialReading;
  ready:boolean;online:boolean;confirmed:boolean;enabled:boolean;status:string;last_sample:number;
  rule_id:number;protocols:string[];groups:string[];group_details?:RuleGroup[];
  report_window_seconds?:number;candidate_seconds?:number;last_batch_at?:number;last_batch_seconds?:number;batch_status?:string;
};
type AppActivity={name:string;bytes:number;source:"connection"|"dns"|"both"|"ikuai"};
export type NetworkActivity={at:number;bytes:number;apps:AppActivity[];history:string;last_at:number;last_apps:string[];
  pending_seconds?:number;last_estimate?:number;last_estimate_at?:number};
export type Item = Coverage & LocalSession & {
  native?:NativeRule;
  activity?:NetworkActivity;
  time_plan?:PlanStatus;
  policy: Policy; confirmed: boolean; reason: ""|"daily"|"rest"|"schedule"; flows: number; conflict: boolean;
  state: TrafficSample & {rewards?:Ledger; day?: string; used: number; session_used: number; deadline: number; gaps: number};
};
export type Snapshot = LocalOptions & {
  time_plans?:boolean;
  inspection?: Inspection;
  sample_seconds?:number;
  mode: "gateway"|"preview"; meter: "ebpf"|"packet"|"off"; server_time: number;
  healthy: boolean; error: string; last_sample: number; clients: string[]; apps: string[]; policies: Item[];
};
type Timing=Pick<Snapshot,"observe_only"|"healthy"|"last_sample"|"error"|"sample_seconds">;
export function freshSample(plan:Timing,now:number):boolean {
  const age=now-plan.last_sample;
  return plan.healthy && !plan.error && plan.last_sample>0 && age>=0 && age<=(plan.sample_seconds===1?2:7);
}

export function trafficStatus(sample:TrafficSample,plan:Timing,now:number):string {
  const {last_sample:at,last_charged:charged}=sample;
  if(charged===undefined)return "";
  if(!freshSample(plan,now) || sample.pending || sample.gap || sample.frozen || sample.rest_until ||
     !Number.isInteger(at) || at!==plan.last_sample || !Number.isInteger(charged) || charged<0 || charged>at)return "等待有效采样";
  return charged===at?"计时中":"暂停计时";
}

export function currentActivity(sample:TrafficSample,activity:NetworkActivity|undefined,plan:Timing,now:number):NetworkActivity|undefined {
  if(!activity || plan.sample_seconds!==1 || activity.at<=0 || activity.at!==sample.last_sample ||
     !Number.isInteger(activity.bytes) || activity.bytes<0 || !freshSample(plan,now) || sample.gap ||
     sample.pending || sample.frozen || sample.rest_until || sample.last_sample!==plan.last_sample)return;
  return activity;
}

type Catalog = {ikuai?:{groups:LegacyGroup[]};entries: RuleEntry[]};
type LegacyGroup = {name: string; members: string[]};
type Confirmation = {action: "delete"|"rest"|"resume"; item: Item};
type Selection = {values: string[]; change: (next: string[])=>void};
const endpoint = "/api/quotas";
const sampleTime = new Intl.DateTimeFormat("zh-CN", {timeZone:"Asia/Shanghai", hourCycle:"h23",hour:"2-digit",minute:"2-digit",second:"2-digit"});
const at = (n: number): string => n ? sampleTime.format(n * 1000) : "暂无采样";
const dayNumber=(seconds:number):number=>Math.floor((seconds+28800)/86400);
const sameSet = (a: string[], b: string[]): boolean => a.length===b.length && a.every(v=>b.includes(v));
function eventTime(seconds:number,now:number):string {
  const offset=dayNumber(now)-dayNumber(seconds);
  return (offset===0?"":offset===1?"昨天 ":offset+" 天前 ")+at(seconds);
}
const suggestedGap=120;
const disableVideo=(p:Policy):Policy=>({...p,video_app:undefined,video_gap_seconds:undefined});
export function ruleState(native:NativeRule):string {
  return !native.confirmed?"阻断开关待核对":native.enabled?"阻断已开启":"阻断已关闭";
}

export function nativeTiming(plan:Timing,native:NativeRule|undefined):Timing {
  return native ? {...plan,last_sample:native.last_sample,healthy:native.ready&&native.online,error:""} : plan;
}

export function batchRule(clock:string,native:NativeRule|undefined):NativeRule|undefined {
  return clock==="traffic" && native?.session?.mode!=="enforce" && (native?.report_window_seconds??0)>0 ? native : undefined;
}

type SessionItem = LocalSession & {policy:VideoPolicy & {enabled:boolean;clock:string;threshold_bps:number}; state:TrafficSample; native?:NativeRule; reason:string; conflict:boolean};

export function localReading(item:SessionItem):LocalSession["session"] {
  if(item.native || item.policy.clock!=="traffic" || (item.policy.video_app && item.session?.mode==="enforce"))return;
  return item.session;
}

export const sessionEnforced=(item:SessionItem):boolean=>
  (item.native?item.native.session:localReading(item))?.mode==="enforce";

export function SessionReport({item,plan,now}:{item:SessionItem;plan:Timing;now:number}):JSX.Element|null {
  const {native,policy,state}=item;
  const local=localReading(item);
  const reading=native?.session??local;
  if(!reading)return null;
  const compare=reading.mode==="compare";
  const timing=nativeTiming(plan,native);
  const status=!policy.enabled?(plan.observe_only?"已暂停观察":"配额已停用"):policy.clock!=="traffic"?"固定倒计时期间暂停对照":
    item.reason||state.pending||state.rest_until?"限制期间暂停计时":item.conflict?"地址归属冲突":
    native&&!native.ready?"爱快未就绪":native&&!native.online?"设备离线":
    state.gap||state.frozen||(native&&!native.confirmed)||!freshSample(timing,now)||state.last_sample!==timing.last_sample?"等待有效采样":"";
  const delta=reading.estimated_seconds-reading.charged_seconds;
  const recent=reading.last_report_at>0 && reading.last_report_at<=now;
  return <section className="lsq-session" aria-label="会话计时">
    <div className="lsq-heading">
      <b>{local&&"独立网关 · "}{compare?"会话计时对照":"按会话估算扣时"}</b>
      {compare&&<span className="lsq-session-note">{plan.observe_only?"仅观察 · 不限时":"仅对照 · 不额外扣时"}</span>}
    </div>
    <small>{reading.since>0&&reading.since<=now?"本轮自 "+eventTime(reading.since,now)+" 起":"等待本轮开始"} · {fmt(reading.reports)} 批</small>
    <dl>
      <div><dt>C 会话估算</dt><dd>{elapsed(reading.estimated_seconds)}</dd></div>
      <div><dt>{plan.observe_only?"同期网络活跃":"同期实际扣时"}</dt><dd>{elapsed(reading.charged_seconds)}</dd></div>
      {compare&&<div><dt>{plan.observe_only?"估算与活跃之差":"估算与实际之差"}</dt><dd>{delta>0?"+":delta<0?"−":""}{elapsed(Math.abs(delta))}</dd></div>}
    </dl>
    <p>{status||reading.status||(native?"等待爱快上报":"等待本地采样")}
      {!status&&reading.candidate_seconds>0&&<span className="lsq-pending"> · {reading.candidate_seconds} 秒待确认{!plan.observe_only&&(local&&compare?"，不额外扣时":"，未扣时")}</span>}
    </p>
    {recent&&<small>最近上报 {eventTime(reading.last_report_at,now)} · 本批新增估算 {reading.last_added} 秒</small>}
    {local?<small>每 {local.window_seconds} 秒统计一批。同一应用再次达标才确认；中间最长 90 秒的静默作为缓存播放合并补计，重叠区间只算一次，超过 90 秒或中断采样会清除候选。每批该应用至少 {fmt(local.min_bytes)} 字节，且至少一秒达到 {fmt(Math.max(local.peak_bytes,policy.threshold_bps))} 字节。缓存、暂停和后台传输可能影响估算。</small>:
      <small>同一应用有两批达标才确认会话，中间可隔一批。每批该应用新增至少 {fmt(reading.min_bytes)} 字节，设备至少一秒达到 {fmt(Math.max(32768,policy.threshold_bps))} 字节。缓存和后台下载可能产生误差。</small>}
  </section>;
}

export function TrialReport({native,now}:{native:NativeRule;now:number}):JSX.Element|null {
  const r=native.trial;
  if(!r)return null;
  const difference=r.estimated_seconds-r.charged_seconds;
  const stale=native.ready&&native.online&&native.last_sample>0&&now-native.last_sample>2;
  return <section className="lsq-session" aria-label="计时算法对照">
    <div className="lsq-heading"><b>计时算法对照</b><span className="lsq-session-note">仅试算 · 不影响阻断</span></div>
    <small>本轮自 {at(r.since)} 起 · {stale?"等待新采样":r.status}
      {!stale&&r.pending_seconds>0&&<span className="lsq-pending"> · {r.pending_seconds} 秒待确认</span>}
    </small>
    <dl>
      <div><dt>同期实际扣时</dt><dd>{elapsed(r.charged_seconds)}</dd></div>
      <div><dt>新算法试算</dt><dd>{elapsed(r.estimated_seconds)}</dd></div>
      <div><dt>试算与扣时之差</dt><dd>{difference>0?"+":difference<0?"−":""}{elapsed(Math.abs(difference))}</dd></div>
    </dl>
    {r.missing_seconds>0&&<small className="lsq-warning">有 {fmt(r.missing_seconds)} 秒缺少可比数据，差值包含这些时段的实际扣时。</small>}
    <details className="lsq-trial">
      <summary>查看试算依据</summary>
      <p>有效观测 {elapsed(r.observed_seconds)} · 疑似心跳 {fmt(r.periodic_events)} 次 · 集中上报 {fmt(r.batches)} 批
        {r.report_interval_seconds>0&&" · 最近上报间隔 "+r.report_interval_seconds+" 秒"}</p>
      {(r.buffered_seconds>0||r.cutoff_seconds>0)&&<p>视频补计 {elapsed(r.buffered_seconds)}，已含在试算中。只补计两次强信号之间的时间。</p>}
      {r.cutoff_seconds>0&&<p>{r.learned?"自适应间隔":"沿用设定间隔"} {r.cutoff_seconds} 秒 · 估计缓存剩余 {r.buffer_seconds} 秒 ·
        {r.rate_samples<3?" 初始假设速率 ":" 历史中位速率 "}{fmt(Math.round(r.bytes_per_second/1024))} KiB/s</p>}
      {r.batches>0&&<p>集中上报的批次按设备活跃秒数和应用流量占比估算，跳过逐秒分类。</p>}
      {!(native.report_window_seconds??0)&&<p>按 5、10、30 秒窗口确认活跃。最近匹配中最高前台票数 {r.votes}/{r.trees}。分类器用合成样本训练，无法直接观测屏幕或播放状态。</p>}
    </details>
  </section>;
}

export function BatchReport({native,timing,state,now}:{native:NativeRule;timing:Timing;state:TrafficSample;now:number}):JSX.Element {
  const fresh=freshSample(timing,now) && state.last_sample===native.last_sample && !state.gap && !state.frozen && !state.pending && !state.rest_until;
  const candidate=fresh ? native.candidate_seconds??0 : 0;
  const latest=native.last_batch_at??0;
  return <>
    {fresh&&<small className="lsq-budget-status">{native.batch_status||"等待爱快汇总应用流量"}</small>}
    {candidate>0&&<small className="lsq-pending">设备活跃 {candidate} 秒待确认，尚未扣时</small>}
    {latest>0 && latest<=now && native.last_batch_seconds!==undefined && <small className="lsq-estimate">
      上次确认 {eventTime(latest,now)} · 计入 {native.last_batch_seconds} 秒</small>}
  </>;
}

// Exact app identity is derived only from the supplied policy or verified iKuai scope.
function scopeData(apps:string[], native?:NativeRule) {
  if(!native)return {names:[...new Set(apps)],groups:[] as RuleGroup[],unknown:[] as string[],direct:[] as string[]};
  const direct=native.protocols||[], selected=native.groups||[], details=native.group_details||[];
  const groups=details.filter(g=>selected.includes(g.name));
  return {
    names:[...new Set([...direct,...groups.flatMap(g=>g.members)])],
    groups,unknown:selected.filter(name=>!groups.some(g=>g.name===name)),direct
  };
}
function scopeLabel(apps:string[],native?:NativeRule):string {
  const {names,unknown}=scopeData(apps,native);
  return unknown.length?`已核对 ${names.length} 项 · ${unknown.length} 组待核对`:
    native?`${names.length} 项应用`:`${names.length} 个应用`;
}
function ScopeList({apps,native,counts,connections}:{apps:string[];native?:NativeRule;counts?:Record<string,number>;connections?:Record<string,number>}):JSX.Element {
  const [term,setTerm]=useState("");
  const data=scopeData(apps,native);
  const query=term.trim().toLocaleLowerCase();
  const shown=data.names.filter(name=>name.toLocaleLowerCase().includes(query)||
    data.groups.some(group=>group.members.includes(name)&&group.name.toLocaleLowerCase().includes(query)));
  return <div className="scope-list">
    <SearchBox name="搜索应用或协议组" value={term} onChange={setTerm}/>
    <small role="status">{shown.length} / {data.names.length} 项{data.unknown.length?" · 另有 "+data.unknown.length+" 组待核对":""}</small>
    {data.unknown.length>0&&<p className="lsq-warning">成员待核对：{data.unknown.join("、")}。仅显示已取得的成员。</p>}
    {counts&&<p>仅 DNS 指新域名查询限制。缓存和未识别的流量仍可能播放。</p>}
    <ul aria-label="应用清单">{shown.map(name=>{
      const memberships=data.groups.filter(group=>group.members.includes(name)).map(group=>group.name);
      const coverage=counts?coverageLabel(counts[name],connections?.[name]??0):undefined;
      return <li key={name}><div><b>{name}</b>{native&&<small>{[data.direct.includes(name)?"单独选择":"",...memberships].filter(Boolean).join(" · ")}</small>}</div>{coverage&&<small className={coverage==="仅 DNS"?"lsq-warning":""}>{coverage}</small>}</li>
    })}</ul>
    {!shown.length&&<p>没有符合搜索的应用。</p>}
  </div>;
}
function ScopeLink({apps,native,counts,connections,prefix=""}:{apps:string[];native?:NativeRule;counts?:Record<string,number>;connections?:Record<string,number>;prefix?:string}):JSX.Element {
  const [open,setOpen]=useState(false);
  return <><button type="button" className="compact-scope" onClick={()=>setOpen(true)}>{prefix}{scopeLabel(apps,native)}<ChevronRight size={16}/></button>
    {open&&<Modal title="应用范围" busy={false} close={()=>setOpen(false)} compact><div className="lsq-body"><ScopeList apps={apps} native={native} counts={counts} connections={connections}/></div></Modal>}</>;
}
export function NativeScope({native,target}:{native:NativeRule;target?:{id:string;client:string;disabled:boolean}}):JSX.Element {
  return <div className="lsq-native">
    <div className="lsq-heading"><b>爱快规则 #{native.rule_id}</b>
      <span className={native.confirmed?"":"lsq-warning"}>{ruleState(native)}</span>
    </div>
    <p>{native.status} · {native.online?"设备在线":"设备离线"} · {native.last_sample?"采样 "+at(native.last_sample):"暂无采样"}</p>
    <ScopeLink apps={[]} native={native}/>
    {target&&<RuleEditor target={{id:target.id,client:target.client,rule:native.rule_id}} disabled={target.disabled}/>}
  </div>;
}

const samePolicy = (a: Policy,b: Policy): boolean => sameSet(a.apps,b.apps) && sameSet(a.clients,b.clients) &&
  (a.video_app||"")===(b.video_app||"") && (a.video_gap_seconds??0)===(b.video_gap_seconds??0) &&
  a.clock===b.clock && a.daily_seconds===b.daily_seconds && a.session_seconds===b.session_seconds &&
  JSON.stringify(a.plan)===JSON.stringify(b.plan) && a.rest_seconds===b.rest_seconds && a.threshold_bps===b.threshold_bps && a.enabled===b.enabled;
const toggle = (values:string[], key:string):string[] => values.includes(key) ? values.filter(v=>v!==key) : [...values,key];
const merge = (values:string[], add:string[]):string[] => Array.from(new Set([...values,...add]));
const macID = (value:string):string => value.replace(/[-:.\s]/g,"").toLowerCase();
const blank = (initial:string):Policy=>({id:"",clients:initial?[initial]:[],apps:[],enabled:true,clock:"traffic",
  daily_seconds:7200,session_seconds:1800,rest_seconds:900,threshold_bps:1024});

const observation=(p:Policy):Policy=>({...disableVideo(p),clock:"traffic",daily_seconds:0,session_seconds:0,rest_seconds:0});

const canResume=(item:Item,now:number):boolean=>item.policy.enabled && !item.conflict && item.confirmed &&
  item.reason==="rest" && item.state.rest_until>now;

function verifyResume(before:Item,start:number,after:Item,end:number):boolean {
  const prior=before.state, next=after.state;
  const sameDay=prior.day && next.day ? prior.day===next.day : dayNumber(start)===dayNumber(end);
  if(after.reason==="rest" || next.rest_until!==0 || (sameDay && next.used<prior.used))return false;
  if(next.deadline===0 && next.session_used===0)return true;
  // A fresh activity sample can start a new session before the readback.
  if(next.last_sample<start || next.session_used<0 || next.session_used>=effectivePolicy(after).session_seconds)return false;
  if(after.policy.clock==="traffic")return next.deadline===0 && next.used-(sameDay?prior.used:0)>=next.session_used;
  const began=next.deadline-effectivePolicy(after).session_seconds;
  return began>=start && began<=end && next.session_used<=end-began;
}

export function Modal({title,busy,close,children,compact=false}:{title:string; busy:boolean; close:()=>void; children:ReactNode;compact?:boolean}): JSX.Element {
  const dialog=useRef<HTMLDialogElement>(null);
  useEffect(()=>{
    const node=dialog.current!;
    node.showModal();
    return ()=>node.close();
  },[]);
  return <dialog className={"lsq lsq-modal"+(compact?" compact-dialog":"")} ref={dialog} aria-label={title} onCancel={e=>{e.preventDefault();if(!busy)close();}}>
    <div className="lsq-heading"><h2>{title}</h2><button type="button" disabled={busy} onClick={close} aria-label="关闭"><X size={18}/></button></div>
    {children}
  </dialog>;
}

function SearchBox({value,onChange,name}:{value:string;onChange:(text:string)=>void;name:string}): JSX.Element {
  return <label className="lsq-search"><Search size={17} aria-hidden/><input type="search" aria-label={name}
    placeholder={name} value={value} autoComplete="off" onChange={e=>onChange(e.target.value)}/></label>;
}

function DevicePicker({devices,values,change,join,onJoin,editing,mergeError,lanAccess}:Selection & {
  lanAccess:boolean;
  devices:Device[];join:boolean;onJoin:(value:boolean)=>void;editing:boolean;mergeError:string;
}):JSX.Element {
  const [term,setTerm]=useState("");
  const [tab,setTab]=useState("全部");
  const q=term.trim().toLowerCase();
  const visible=devices.filter(d=>(tab==="全部" || (tab==="已选" && values.includes(d.ip)) ||
    (tab==="有活动" && d.online) || (tab==="已接入" && d.managed)) &&
    (!q || [d.name,d.ip,d.mac].join(" ").toLowerCase().includes(q) || !!macID(q) && macID(d.mac).includes(macID(q))));
  return <>
    <SearchBox name="搜索设备名称、IP 或 MAC" value={term} onChange={setTerm}/>
    <div className="lsq-chips">{["全部","有活动","已接入","已选"].map(t=><button key={t} aria-pressed={tab===t}
      onClick={()=>{setTab(t);if(t==="已选")setTerm("");}}>{t==="已接入"&&lanAccess?"受管":t}{t==="已选"?" "+values.length:""}</button>)}</div>
    <div className="lsq-device-list" aria-label="设备名单">
      {visible.map(d=><label key={d.ip} className="lsq-client">
        <input type="checkbox" value={d.ip} disabled={!d.managed} checked={values.includes(d.ip)} onChange={()=>change(toggle(values,d.ip))}/>
        <span><b>{d.name || "未命名设备"}</b><small>{d.ip} · {d.mac || "MAC 未知"}</small></span>
        <span className={d.online?"lsq-good":""}>{!d.managed&&lanAccess?"未受管":d.online?"有活动":"未观测到"}{!d.managed && !lanAccess && <small>未接入</small>}</span>
      </label>)}
      {!visible.length && <p>没有符合条件的设备。</p>}
    </div>
    <p>活动状态仅依据网关最近观测到的流量。{devices.some(d=>!d.managed) && (lanAccess?"只能给受管设备分配配额。未受管设备可通过本网关上网。":"未接入的设备不在网关受管名单内，暂时无法分配配额。")}</p>
    {values.length>1 && <div className="lsq-box">
      {!editing && <label><input type="radio" name="lsq-group" checked={!join} onChange={()=>onJoin(false)}/>独立创建 · 每个地址单独计时</label>}
      <label><input type="radio" name="lsq-group" checked={join} disabled={editing} onChange={()=>onJoin(true)}/>同一终端多地址合并 · 共享一份额度</label>
      <p>{join ? mergeError || "仅合并同一设备的地址。请核对 MAC 和地址归属。" : "按选择顺序逐条保存。中途失败会保留已成功的配额。"}</p>
    </div>}
  </>;
}

function LegacyGroups({apps,values,change,imported}:Selection & {apps:string[];imported?:LegacyGroup[]}):JSX.Element {
  const [groups,setGroups]=useState<LegacyGroup[]|null>(null);
  const [error,setError]=useState("");
  useEffect(()=>{
    let mounted=true;
    if(imported){setGroups(imported);return;}
    request<{groups:LegacyGroup[]}>("/admin/catalog").then(data=>{
      if(mounted)setGroups(data.groups || []);
    }).catch(e=>{if(mounted)setError(errorText(e));});
    return ()=>{mounted=false;};
  },[imported]);
  return <details className="lsq-group lsq-legacy">
    <summary><ChevronDown size={16}/>引用旧协议组<small>{groups?.length ?? "…"}</small></summary>
    <p>{error?"无法读取旧协议组。"+error:!groups?"正在读取协议组…":!groups.length?"暂无旧协议组。":"按整个组操作，仅包含本地可匹配的应用，不受上方筛选影响。保存后不会跟随原组变化。"}</p>
    {groups?.map(group=>{
      const members=Array.from(new Set((group.members||[]).map(n=>n.trim()).filter(Boolean)));
      const matching=members.flatMap(member=>{
        if(apps.includes(member))return [member];
        const found=apps.filter(n=>n.toLowerCase()===member.toLowerCase());
        return found.length===1?found:[];
      });
      const usable=Array.from(new Set(matching));
      const included=usable.filter(name=>values.includes(name)).length;
      return <div key={group.name} className="lsq-heading">
        <div><b>{group.name}</b><p>可用 {usable.length} 项 · 未映射 {members.length-matching.length} 项</p></div>
        <div className="lsq-chips">
          <button disabled={included===usable.length} onClick={()=>change(merge(values,usable))}>选中本组 {usable.length-included}</button>
          <button disabled={!included} onClick={()=>change(values.filter(name=>!usable.includes(name)))}>取消本组 {included}</button>
        </div>
      </div>;
    })}
  </details>;
}

function AppPicker({values,change,apps,categories,imported}: Selection & {apps:string[];imported?:LegacyGroup[]|null;categories:Map<string,RuleEntry>}):JSX.Element {
  const entries=useMemo(()=>apps.map(name=>categories.get(name)??{name,category:"未分类"}),[apps,categories]);
  return <>
    <RulePicker entries={entries} availableGroups={[]} selection={{protocols:values,groups:[]}}
      onChange={next=>change(next.protocols)} disabled={false}/>
    {imported!==null&&<LegacyGroups imported={imported} values={values} change={change} apps={apps}/>}
  </>;
}

const periods=[
  ["daily_seconds","每日总额",[60,90,120]],
  ["session_seconds","每段时长",[15,30,45]],
  ["rest_seconds","休息时长",[5,10,15]]
] as const;

function VideoSettings({policy:p,change,native}:{policy:Policy;native?:NativeRule;change:(next:Policy)=>void}):JSX.Element {
  const choose=(name:string):void=>change(name
    ? {...p,clock:"traffic",video_app:name,video_gap_seconds:p.video_gap_seconds||suggestedGap}
    : disableVideo(p));
  return <fieldset className="lsq-box lsq-video">
    <legend>连续观看估算 · 可选</legend>
    <div>
      {native?<p>估算应用 · {p.video_app}</p>:<label>估算应用
        <select aria-label="估算应用" value={p.video_app||""} onChange={e=>choose(e.target.value)}>
          <option value="">关闭，仅按流量计时</option>
          {p.video_app&&!p.apps.includes(p.video_app)&&<option value={p.video_app} disabled>请重新选择应用</option>}
          {p.apps.map(name=><option key={name} value={name}>{name}</option>)}
        </select>
      </label>}
      {p.video_app&&<label>最大间隔（秒）
        <input aria-label="最大间隔（秒）" type="number" min="1" max="180" step="1"
          value={Number.isFinite(p.video_gap_seconds)?p.video_gap_seconds:""}
          onChange={e=>change({...p,video_gap_seconds:e.target.valueAsNumber})}/>
      </label>}
    </div>
    {p.video_app?<><p>可设 1 至 180 秒，推荐 120 秒。仅所选应用在同一设备上单秒达到 64 KiB 且达到计时阈值，或在连续 5 秒内累计达到 128 KiB 且至少一秒达到 32 KiB 和计时阈值时，才算一次有效信号。</p>
      <p>两次信号间隔未超过设定值，才补计期间未计时的秒数。等待时不预扣，超时、休息或采样中断时丢弃。预加载也可能触发估算。</p></>:
      <p>可为一个分段加载视频的应用估算间隔用时。其他应用仍按流量计时。</p>}
  </fieldset>;
}

function Limits({policy:p,change,plan,native}:{policy:Policy;native?:NativeRule;change:(next:Policy)=>void;plan:Snapshot}):JSX.Element {
  const enforce=native?.session?.mode==="enforce";
  const localEnforced=!native&&plan.local_session_mode==="enforce"&&p.clock==="traffic"&&!p.video_app;
  return <>
    <div className="lsq-periods">{periods.map(([key,title,options])=>{
      const locked=key==="rest_seconds" && !p.session_seconds;
      const set=(minutes:number):void=>change({...p,[key]:minutes*60});
      return <div key={key}><label>{title}（分钟）
        <input type="number" min={key==="rest_seconds"?1:0} max="1440" step="1" disabled={locked}
          value={locked?0:Number.isFinite(p[key])?Number((p[key]/60).toFixed(4)):""} onChange={e=>set(e.target.valueAsNumber)}/></label>
        <div className="lsq-chips">{options.map(m=><button key={m} disabled={locked} aria-pressed={p[key]===m*60} onClick={()=>set(m)}>{m}</button>)}</div>
      </div>;
    })}</div>
    <p>每日总额或每段时长填 0 可单独关闭。每日活跃用时按北京时间零点清零。</p>
    {enforce?<p>按会话估算扣时，分段方式已锁定。</p>:native&&p.video_app&&<p>计时模式 · 按流量累计活跃时间</p>}
    {!enforce && (!native||!p.video_app) && p.session_seconds>0 && <fieldset className="lsq-box">
      <legend>分段计时</legend>
      <label><input type="radio" name="lsq-clock" checked={p.clock==="traffic"} onChange={()=>change({...p,clock:"traffic"})}/>按流量累计活跃时间</label>
      <label><input type="radio" name="lsq-clock" checked={p.clock==="elapsed"} onChange={()=>change(disableVideo({...p,clock:"elapsed"}))}/>首次命中后固定倒计时</label>
      <p>{p.clock==="elapsed"?"首次匹配流量达标后，停刷或离线仍会倒计时。每日总额仍按活跃流量累计。":
        batchRule(p.clock,native)?"爱快分批上报应用流量。确认前不扣时，达到上限后可能要等下一次上报才开始休息。":
        "各应用流量合并计时，同一秒最多计一次。"}</p>
    </fieldset>}
    <label className="lsq-number">计时阈值（字节/秒）
      <input type="number" min="0" max="1000000000" value={Number.isFinite(p.threshold_bps)?p.threshold_bps:""}
        onChange={e=>change({...p,threshold_bps:e.target.valueAsNumber})}/></label>
    {enforce?<p>会话计时的设备阈值最低为每秒 32 KiB。同一应用需有两批流量达标。</p>:
      localEnforced?<p>应用的单秒流量门槛最低为 32 KiB，填写更大数值时按设定值执行。</p>:
      <p>阈值为 0 时，有匹配流量即计时。后台活动也可能计入。{!native&&"DNS 查询次数不会折算为用时。"}</p>}
    {!native&&plan.local_session_mode==="enforce"&&<p>{!localEnforced?
      "固定倒计时和连续观看估算均按原方式计时。":"此配额按独立网关的会话估算扣时，同一应用再次达标才确认，最长合并补计 90 秒静默。设置连续观看估算后将改用单应用估算。"}</p>}
    {!enforce && (native?p.video_app:plan.sample_seconds===1||p.video_app) && (p.clock==="traffic"||!p.session_seconds) && <VideoSettings policy={p} change={change} native={native}/>}
    <label className="lsq-enable"><input type="checkbox" checked={p.enabled} onChange={e=>change({...p,enabled:e.target.checked})}/>启用这条配额</label>
  </>;
}

function Editor({plan,devices,categories,initial,busy,save,close,imported,lanAccess}:{
  lanAccess:boolean;
  imported?:LegacyGroup[];
  plan:Snapshot;devices:Device[];categories:Map<string,RuleEntry>;initial:Policy;busy:boolean;
  save:(policies:Policy[],verified:(ip:string)=>void)=>Promise<void>;close:()=>void;
}): JSX.Element {
  const [p,change]=useState(initial);
  const native=initial.id?plan.policies.find(i=>i.policy.id===initial.id)?.native:undefined;
  const observe=plan.observe_only===true;
  const lastStep=observe?1:2;
  const [step,setStep]=useState(native?2:observe&&initial.clients.length?1:0);
  const [join,setJoin]=useState(!!initial.id);
  const [failure,setFailure]=useState("");
  const multi=p.clients.length>1;
  const merged=multi && join;
  const macs=p.clients.map(ip=>macID(devices.find(d=>d.ip===ip)?.mac||""));
  const unchanged=!!p.id && sameSet(initial.clients,p.clients);
  const missing=macs.some(m=>!/^[a-f0-9]{12}$/.test(m)||/^0+$/.test(m)||parseInt(m.slice(0,2),16)%2===1);
  const mergeError=new Set(macs.filter(Boolean)).size>1 ? "这些地址的 MAC 不同，不能合并。" :
    missing && !unchanged ? "地址缺少可信 MAC，暂不能合并。请分别创建。" : "";
  const overlap=plan.policies.find(({policy:other})=>other.id!==p.id &&
    p.clients.some(ip=>other.clients.includes(ip)) && p.apps.some(app=>other.apps.includes(app)))?.policy;
  const clean=observe?observation(p):{...p,rest_seconds:p.session_seconds?p.rest_seconds:0};
  const parts=periods.map(([key])=>clean[key]);
  const errors=[
    native?"":!p.clients.length?"请选择受管设备。":merged?mergeError:"",
    native?"":!p.apps.length?"请至少选择一个应用。":overlap&&observe?"此设备已观察 "+p.apps.find(app=>overlap.apps.includes(app))+"，请编辑原观察项。":overlap?"已有重复配额 · "+p.clients.find(ip=>overlap.clients.includes(ip))+" / "+p.apps.find(app=>overlap.apps.includes(app))+"。请调整选择或编辑原配额。":"",
    observe?"":parts.some(v=>!Number.isInteger(v)||v<0||v>86400)?"时长须在 0 至 1440 分钟内。":
    !p.daily_seconds&&!p.session_seconds&&!p.plan?.windows?.length?"请设置每日总额、每段时长或使用时段。":
    p.daily_seconds && p.session_seconds>p.daily_seconds?"每段时长不能超过每日总额。":
    p.session_seconds && !p.rest_seconds?"请设置休息时长。":
    !Number.isInteger(p.threshold_bps)||p.threshold_bps<0||p.threshold_bps>1e9?"阈值须为 0 至 10 亿之间的整数。":
    !native && p.video_app && (p.clock!=="traffic" || !p.apps.includes(p.video_app))?"请重新选择估算应用或关闭连续观看估算。":
    p.video_app && (!Number.isInteger(p.video_gap_seconds) || (p.video_gap_seconds??0)<1 || (p.video_gap_seconds??0)>180)?"最大间隔须为 1 至 180 秒的整数。":""
  ];
  const problem=errors.findIndex(Boolean);
  const count=merged?1:p.clients.length;
  const submit=async():Promise<void>=>{
    if(problem!==-1){setStep(problem);return;}
    setFailure("");
    const batch=merged?[clean]:p.clients.map(ip=>({...clean,clients:[ip]}));
    try{
      await save(batch,ip=>change(old=>({...old,clients:old.clients.filter(value=>value!==ip)})));
    }catch(err){setFailure(errorText(err));}
  };
  return <Modal title={observe?(p.id?"调整观察应用":"新增观察"):(p.id?"编辑配额":"新增配额")} busy={busy} close={close}>
    {!native&&<div className="lsq-tabs">{["设备 · "+p.clients.length,"应用 · "+p.apps.length,"时间设置"].slice(0,lastStep+1).map((name,i)=>
      <button key={i} disabled={busy} aria-pressed={step===i} onClick={()=>setStep(i)}>{name}</button>)}</div>}
    <div className="lsq-body" key={step} inert={busy}>
      {step===0 && <DevicePicker lanAccess={lanAccess} devices={devices} values={p.clients} join={join} onJoin={setJoin} editing={!!p.id} mergeError={mergeError}
        change={clients=>{change({...p,clients});if(!p.id)setJoin(false);}}/>}
      {observe&&step===1&&<p>{p.clients.join("、")} · 只记录所选应用的网络活跃时间，阈值 {rate(p.threshold_bps)}。</p>}
      {step===1 && <AppPicker imported={observe?null:imported} categories={categories} apps={plan.apps} values={p.apps} change={apps=>change({...p,apps})}/>}
      {!observe&&step===2 && <>{native?<><h3>{p.clients.join("、")}</h3><NativeScope native={native}/></>:<div className="lsq-summary">
        <button onClick={()=>setStep(0)}>{merged?"合并计时":"独立计时"} · {p.clients.join("、") || "未选设备"}</button>
        <button onClick={()=>setStep(1)}>{p.apps.length?scopeLabel(p.apps):"未选应用"} · 点击调整</button>
      </div>}<Limits native={native} policy={p} change={change} plan={plan}/></>}
    </div>
    <div className="lsq-bottom">
      {(failure || errors[step] || step===lastStep && problem>=0) && <p role="alert">{failure || errors[step] || errors[problem]}</p>}
      <div className="lsq-heading"><button disabled={busy} onClick={()=>step&&!native?setStep(step-1):close()}>{step&&!native?"上一步":"取消"}</button>
        {step<lastStep?<button className="lsq-primary" disabled={busy||!!errors[step]} onClick={()=>setStep(step+1)}>下一步</button>:
         <button className="lsq-primary" disabled={busy||observe&&problem>=0} onClick={submit}>{busy?"保存中…":observe?"保存观察":count>1?"分别保存 "+count+" 条":"保存配额"}</button>}</div>
    </div>
  </Modal>;
}

export function countDNSOnly(apps:string[],coverage:Coverage):number {
  return apps.filter(name=>coverage.app_flows?.[name]===0 && (coverage.app_connections?.[name]??0)===0).length;
}

function coverageLabel(ips:number,connections:number):string {
  if(!Number.isInteger(ips)||ips<0||!Number.isInteger(connections)||connections<0)return "范围未知";
  if(!ips&&!connections)return "仅 DNS";
  return ["DNS",ips?fmt(ips)+" 个独立 IP":"",connections?fmt(connections)+" 条连接":""].filter(Boolean).join(" + ");
}


const evidenceNames={ikuai:"爱快识别",connection:"连接识别",dns:"DNS 映射",both:"连接和 DNS"};
const rate=(n:number):string=>{
  if(n<1024 || n<1024*16 && n%1024!==0)return fmt(n)+" B/s";
  if(n<1024*1024)return fmt(Math.floor(n/1024))+" KiB/s";
  return (n/1048576).toFixed(1)+" MiB/s";
};

function MinuteStrip({history}:{history:string}):JSX.Element|null {
  if(!/^[01be-]{60}$/.test(history))return null;
  const seconds=history.split("");
  const charged=seconds.filter(v=>v==="1").length;
  const estimated=seconds.filter(v=>v==="e").length;
  const low=seconds.filter(v=>v==="b").length;
  const missing=seconds.filter(v=>v==="-").length;
  const idle=60-charged-estimated-low-missing;
  return <div className="lsq-history">
    <div className="lsq-heading"><small>最近 60 秒</small><small>{missing===60?"暂无有效采样":"计时 "+(charged+estimated)+" 秒"+(estimated?"，含估算 "+estimated+" 秒":"")}</small></div>
    <div className="lsq-strip" role="img" aria-label={"从左到右，流量计时 "+charged+" 秒、估算补计 "+estimated+" 秒、未达阈值 "+low+" 秒、无匹配 "+idle+" 秒、无有效采样或休息 "+missing+" 秒"}>
      {seconds.map((v,i)=><i key={i} data-mark={v}/>)}
    </div>
    <div className="lsq-key">
      <span><i data-mark="1"/>流量计时</span>{estimated>0&&<span><i data-mark="e"/>估算补计</span>}<span><i data-mark="b"/>未达标</span>
      <span><i data-mark="0"/>无匹配</span><span><i data-mark="-"/>无采样或休息</span>
    </div>
  </div>;
}

function TrafficDetails({item,plan,now}:{item:Item;plan:Snapshot;now:number}):JSX.Element|null {
  const {activity,state,policy}=item;
  if(sessionEnforced(item))return null;
  const batch=batchRule(policy.clock,item.native);
  if(batch){
    const timing=nativeTiming(plan,batch);
    return <div className="lsq-traffic">
      <b>按批次估算活跃用时</b>
      {policy.enabled&&!item.conflict&&!item.reason&&<BatchReport native={batch} timing={timing} state={state} now={now}/>}
      <small>每次爱快更新后，按受管应用的流量占比，估算设备达标的活跃秒数。最多回看 {batch.report_window_seconds} 秒，已确认的估算计入用时。</small>
    </div>;
  }
  if(!activity || plan.sample_seconds!==1 || plan.mode==="preview" || (!item.native&&plan.meter==="off"))return null;
  const current=policy.enabled && !item.reason && !item.conflict ? currentActivity(state,activity,nativeTiming(plan,item.native),now) : undefined;
  const last=activity.last_at>0 && activity.last_at<=now;
  const apps=current?.apps?.slice(0,3) || [];
  const billed=current && current.at===state.last_charged;
  const pending=policy.video_app ? current?.pending_seconds??0 : 0;
  const estimateAt=activity.last_estimate_at??0;
  const estimate=activity.last_estimate??0;
  return <div className="lsq-traffic">
    {current?<div className="lsq-heading lsq-rate">
      <span>匹配流量 <b>{rate(current.bytes)}</b></span>
      <span>计时阈值 <b>{rate(policy.threshold_bps)}</b></span>
    </div>:<small>{item.reason?"限制期间暂停计时":!policy.enabled?"已停用计时":item.native&&!item.native.online?(state.deadline?"设备离线，本段继续倒计时":"设备离线，暂停计时"):"等待有效采样"} · 阈值 {rate(policy.threshold_bps)}</small>}
    {apps.length>0 && <div className="lsq-attribution">
      <small>{billed?"本秒计时应用":"本秒匹配应用"}</small>
      <ul>{apps.map(a=><li key={a.name}><b>{a.name}</b><small>{evidenceNames[a.source]}</small><span>{rate(a.bytes)}</span></li>)}</ul>
    </div>}
    {current && current.bytes===0 && <small>本秒没有匹配到所选应用的流量。</small>}
    {pending>0 && <small className="lsq-pending">{policy.video_app} · {pending} 秒待确认，尚未扣时</small>}
    <MinuteStrip history={activity.history}/>
    {estimate>0 && estimateAt>0 && estimateAt<=now && <small className="lsq-estimate">
      最近补计 {eventTime(estimateAt,now)} · 估算 {estimate} 秒，已含在用时中</small>}
    <small className="lsq-recent">{last?"最近计时 "+eventTime(activity.last_at,now):"网关启动或配置生效后暂无计时记录"}</small>
    {last&&!!activity.last_apps?.length&&<ScopeLink apps={activity.last_apps} prefix="最近计时 · "/>}
  </div>;
}

export function Summary({item,plan,devices,now,busy=false,edit,toggleEnabled,confirm,ordinal}:{
  item:Item;plan:Snapshot;devices:Device[];now:number;busy?:boolean;edit?:()=>void;
  toggleEnabled?:()=>void;confirm?:(action:Confirmation["action"])=>void;ordinal?:string;
}): JSX.Element {
  const {state:s,reason,confirmed,conflict,app_flows}=item;
  const p=effectivePolicy(item);
  const observe=plan.observe_only===true;
  const first=devices.find(d=>d.ip===p.clients[0]);
  const preview=plan.mode==="preview";
  const running=p.enabled && !!s.deadline && !reason && p.clock==="elapsed";
  const remaining=observe?null:sessionLeft(item,now);
  const totalUsed=todaySeconds(item,now);
  const limit=!observe&&p.enabled&&p.daily_seconds>0&&totalUsed!==null?p.daily_seconds:0;
  const dailyRemaining=limit&&totalUsed!==null?Math.max(0,limit-totalUsed):null;
  const stale=reason==="rest" && s.rest_until>0 && s.rest_until<=now;
  const applied=!!reason && !preview && !conflict && confirmed && !stale;
  const native=item.native;
  const enforce=sessionEnforced(item);
  const timing=nativeTiming(plan,native);
  const batch=batchRule(p.clock,native);
  const activity=enforce||batch ? (freshSample(timing,now)&&!s.gap&&s.last_sample===timing.last_sample?(enforce?"按会话计时":"按批次计时"):"等待有效采样"):
    p.clock==="traffic" && (native||plan.meter!=="off") ? trafficStatus(s,timing,now) : "";
  const status=!p.enabled ? (s.frozen?"倒计时冻结":"已停用") : conflict?"归属冲突":
    reason==="schedule"?"当前时段禁用":reason==="daily"?"已达每日上限":stale?"正在更新休息状态":reason==="rest"?(s.rest_until>now?"休息中 · "+elapsed(s.rest_until-now):"即将休息"):
    preview?"预览启用":native&&!native.ready?"爱快未就绪":running?(remaining?"倒计时中":"等待确认"):native&&!native.online?"设备离线":
    !native&&plan.meter==="off"?"计量关闭":!timing.healthy?"采样异常":
    p.session_seconds && p.clock==="elapsed"?"等待首次命中":activity || "已启用";
  const info=native?"":conflict ? "地址归属冲突，执行已暂停。请核对设备 MAC。" :
    reason ? preview?"模拟限制，未影响网络。":stale?"休息时间已到，等待网关更新。":
    !confirmed?"限时规则等待下发。":"限时规则已下发。"+(app_flows?"":"网关未返回逐应用明细。")+"网关无法确认手机是否停止播放。" :
    s.gap?"采样中断，缺失时段不补计。":"";
  const [dialog,setDialog]=useState<"actions"|"scope"|null>(null);
  const [expanded,setExpanded]=useState(false);
  const [samples,setSamples]=useState(false);
  const [copied,setCopied]=useState("");
  const held=useRef<{id:number;x:number;y:number;start:number}|null>(null);
  const suppress=useRef(0);
  const title=first?.name||p.clients[0]||"未知设备";
  const direct=!!edit;
  const label=scopeLabel(p.apps,native);
  const href=policyLink(p.clients[0]||"",p.id);
  const progress=limit&&totalUsed!==null?Math.min(100,totalUsed/limit*100):0;
  const reading=totalUsed===null?"待核对":elapsed(totalUsed);
  const balance=dailyRemaining!==null?"全天剩余 "+elapsed(dailyRemaining):remaining!==null?"本段剩余 "+elapsed(remaining):"";
  const metric=observe?"今日网络活跃":"今日已用";
  const cancelHold=()=>{held.current=null};
  function showActions(){cancelHold();setCopied("");setDialog("actions")}
  function pointerDown(e:ReactPointerEvent<HTMLDivElement>){
    if(e.pointerType==="mouse"||!e.isPrimary||e.button!==0||(e.target as Element).closest("a,button,input,select,summary"))return;
    cancelHold();
    held.current={id:e.pointerId,x:e.clientX,y:e.clientY,start:performance.now()};
  }
  function pointerMove(e:ReactPointerEvent<HTMLDivElement>){
    const h=held.current;
    if(h&&h.id===e.pointerId&&Math.hypot(e.clientX-h.x,e.clientY-h.y)>12)cancelHold();
  }
  function pointerUp(e:ReactPointerEvent<HTMLDivElement>){
    const h=held.current;
    cancelHold();
    if(!h||h.id!==e.pointerId||performance.now()-h.start<550)return;
    // Open only after release: a still-down finger must never land on a new menu action.
    e.preventDefault();suppress.current=performance.now()+400;
    showActions();
  }
  function contextMenu(e:ReactMouseEvent<HTMLDivElement>){
    if((e.target as Element).closest("input,select,a,button,summary"))return;
    e.preventDefault();
    if(held.current||performance.now()<suppress.current)return;
    showActions();
  }
  function details(){setDialog(null);setExpanded(value=>!value);setSamples(false)}
  function openDetails(){setDialog(null);setExpanded(true);setSamples(true)}
  async function copyAddresses(){
    const value=p.clients.join("\n");
    if(!value)return;
    let ok=false;
    try{if(navigator.clipboard){await navigator.clipboard.writeText(value);ok=true}}catch{/* HTTP consoles may lack Clipboard API */}
    if(!ok){
      const field=document.createElement("textarea");field.value=value;field.readOnly=true;
      field.style.position="fixed";field.style.opacity="0";
      const host=document.querySelector("dialog[open]")||document.body;
      const focused=document.activeElement as HTMLElement|null;
      host.append(field);field.select();
      try{ok=document.execCommand("copy")}catch{/* provide exact address for manual copy */}
      field.remove();focused?.focus();
    }
    setCopied(ok?"已复制": "请在下方选择地址复制");
  }
  const classState="lsq-state"+(reason||conflict||!preview&&!timing.healthy?" lsq-warning":!enforce&&!batch&&p.enabled&&s.last_charged===s.last_sample&&s.last_sample>0&&freshSample(timing,now)?" lsq-good":"");
  // Chromium may retarget the released touch's compatibility click to the new top-layer dialog.
  // Guard the entire card including its dialog; a real subsequent pointerdown or keyboard action passes.
  return <article className="lsq-card compact-policy" data-policy={p.id}
    onPointerDownCapture={()=>{suppress.current=0}}
    onClickCapture={e=>{if(e.detail>0&&performance.now()<suppress.current){suppress.current=0;e.preventDefault();e.stopPropagation()}}}>
    <div className="compact-face" onPointerDown={pointerDown} onPointerMove={pointerMove} onPointerUp={pointerUp}
      onPointerCancel={cancelHold} onPointerLeave={cancelHold} onContextMenu={contextMenu}>
      <header className="compact-card-head">
        <button type="button" className="compact-identity" onClick={details} aria-expanded={expanded}
          aria-label={title+" · 查看配额详情"+(ordinal?" "+ordinal:"")} title={title}>
          <span className="compact-device-icon"><Monitor size={19}/></span><span className="compact-name">{title}</span>
        </button>
        <div className="compact-actions">{ordinal&&<small className="compact-ordinal">{ordinal}</small>}
          <button type="button" className="compact-more" onClick={showActions} aria-label={title+" · 更多操作"+(ordinal?" "+ordinal:"")}><Ellipsis size={22}/></button>
        </div>
      </header>
      <div className="compact-main">
        <button type="button" className="compact-metrics" aria-label={title+" · 查看计时详情，"+metric+" "+reading+" "+balance} onClick={details} aria-expanded={expanded}>
          {limit>0&&<span className="compact-ring" style={{"--used":progress+"%"} as import("react").CSSProperties} aria-hidden><b><Timer size={23}/></b></span>}
          <span className="compact-time"><small>{metric}</small><strong>{reading}</strong>
            {balance&&<small>{balance}</small>}</span>
        </button>
        <div className="compact-status">
          <button type="button" className={classState} onClick={details} aria-expanded={expanded}>{status}<ChevronDown size={14}/></button>
          {totalUsed!==null&&!!s.estimated_today&&<small>含估算</small>}
          {!observe&&totalUsed!==null&&!!item.time_plan?.bonus_seconds&&<a className="compact-text compact-earned" href={rewardLink(item)} aria-label={"今日加时 +"+item.time_plan.bonus_seconds/60+" 分钟"}><Gift size={15} aria-hidden/>+{item.time_plan.bonus_seconds/60} 分钟</a>}
        </div>
      </div>
      {(conflict||(!preview&&reason&&!confirmed))&&<p className="lsq-warning">{conflict?"地址归属冲突，待核对 MAC。":"限时规则等待下发。"}</p>}
      {native&&reason&&!preview&&<small className={!native.confirmed?"lsq-warning":""}>{ruleState(native)}</small>}
      {!native&&applied&&app_flows&&countDNSOnly(p.apps,item)>0&&<small className="lsq-warning">{countDNSOnly(p.apps,item)} 个应用仅 DNS</small>}
      <footer className="compact-links">
        <button type="button" className="compact-scope" aria-label={(observe?"共享观察 · ":"共享配额 · ")+label} onClick={()=>{setDialog("scope");setCopied("")}}>
          {observe?"共享观察 · ":""}{label}<ChevronRight size={16}/>
        </button>
        {expanded&&<button type="button" className="compact-text" aria-expanded={expanded} onClick={details}>收起详情<ChevronDown size={15}/></button>}
        {direct?<button type="button" className="compact-text" data-action="edit" disabled={busy||conflict} onClick={edit}><Pencil size={14}/>{observe?"调整应用":native?"编辑时间":"编辑配额"}</button>:
          <a href={href} className="compact-text" aria-label={observe?"管理此观察":"管理此配额"}>管理<ChevronRight size={15}/></a>}
      </footer>
    </div>
    {expanded&&<section className="compact-evidence" aria-label="计时与策略详情">
      <div className="compact-addresses"><b>设备地址</b>{p.clients.map(ip=><small key={ip}>{ip}{devices.find(d=>d.ip===ip)?.mac?" · "+devices.find(d=>d.ip===ip)?.mac:""}</small>)}<button type="button" className="compact-text" onClick={()=>{setCopied("");setDialog("actions")}}>复制地址 / 更多操作<ChevronRight size={15}/></button></div>
      {native&&<NativeScope native={native} target={direct?{id:p.id,client:p.clients[0],disabled:busy||conflict}:undefined}/>}
      {applied&&app_flows&&<ScopeLink apps={p.apps} counts={app_flows} connections={item.app_connections} prefix="限制范围 · "/>}
      <div className="lsq-bars">
        {remaining!==null&&<div><small>本段剩余</small><b>{elapsed(remaining)}</b><progress aria-label="本段已用时长" value={p.session_seconds-remaining} max={p.session_seconds}/><small>共 {elapsed(p.session_seconds)}</small>
          {!!s.estimated_session&&<small className="lsq-estimate">本段含估算 {elapsed(s.estimated_session)}</small>}</div>}
        {totalUsed!==null&&<div><small>{dailyRemaining!==null?"今日剩余":metric}</small><b>{dailyRemaining!==null?elapsed(dailyRemaining):reading}</b>
          {limit>0&&<progress aria-label="今日活跃用时" value={totalUsed} max={limit}/>}
          {!!s.estimated_today&&<small className="lsq-estimate">今日含估算 {elapsed(s.estimated_today)}</small>}</div>}
      </div>
      {info && <p className={applied?"":"lsq-warning"}>{info}</p>}
      <details className="compact-disclosure compact-samples" open={samples} onToggle={e=>setSamples(e.currentTarget.open)}>
        <summary>会话与采样<ChevronDown size={16}/></summary>
        {activity==="暂停计时"&&<small>本次流量未达计时阈值。</small>}
        {!native && plan.local_session_mode==="enforce" && !item.session && p.enabled && (p.video_app||p.clock==="elapsed") &&
          <small>{p.video_app?"使用单应用连续观看估算":"使用固定倒计时"}，不启用会话扣时。</small>}
        {!enforce&&p.video_app&&<p className="lsq-video-mode">连续观看估算 · {p.video_app} · 间隔不超过 {p.video_gap_seconds} 秒</p>}
        <TrafficDetails item={item} plan={plan} now={now}/>
        <SessionReport item={item} plan={plan} now={now}/>
        {native&&<TrialReport native={native} now={now}/>}
        {!observe&&<p>{p.session_seconds ? (p.clock==="elapsed"?"固定倒计时":enforce?"按会话估算":"按活跃时间")+" · 休息 "+p.rest_seconds/60+" 分钟":p.daily_seconds?"仅限每日总额":"仅按时段控制"}
          {!enforce && (!item.activity || plan.sample_seconds!==1 || preview || plan.meter==="off") && " · 阈值 "+p.threshold_bps.toLocaleString("zh-CN")+" 字节/秒"}
          {p.daily_seconds>0 && " · 每日 "+elapsed(p.daily_seconds)}
          {running && remaining!==null && remaining>0 && " · 预计 "+at(s.deadline)+" 开始休息"}
          {reason==="rest" && s.rest_until>now && " · "+at(s.rest_until)+" 休息结束"}</p>}
      </details>
    </section>}
    {dialog==="scope"&&<Modal title={title+" · 应用范围"} busy={false} close={()=>setDialog(null)} compact>
      <div className="lsq-body"><ScopeList apps={p.apps} native={native} counts={applied?app_flows:undefined} connections={item.app_connections}/></div>
    </Modal>}
    {dialog==="actions"&&<Modal title={title+" · 更多操作"} busy={false} close={()=>setDialog(null)} compact>
      <div className="lsq-body compact-menu">
        <button type="button" onClick={openDetails}><Activity size={18}/>查看状态与时间线</button>
        <button type="button" onClick={()=>{setCopied("");setDialog("scope")}}><Search size={18}/>查看 {label}</button>
        {direct?<button type="button" disabled={busy||conflict} onClick={()=>{setDialog(null);edit()}}><Pencil size={18}/>{observe?"调整应用":native?"编辑时间":"编辑配额"}</button>:
          <a className="compact-menu-link" href={href}><Pencil size={18}/>管理此{observe?"观察":"配额"}<ChevronRight size={16}/></a>}
        {plan.time_plans&&!observe&&<a className="compact-menu-link" href={rewardLink(item)}><Gift size={18}/>时段与奖励<ChevronRight size={16}/></a>}
        <button type="button" disabled={!p.clients.length} onClick={()=>void copyAddresses()}><Copy size={18}/>复制 IP 地址</button>
        {copied&&<p role="status">{copied}</p>}{p.clients.length>0&&<small>{p.clients.join(" · ")}</small>}
        {direct&&confirm&&toggleEnabled&&<>
          <hr/>
          {!observe&&(canResume(item,now)?<button data-action="resume" disabled={busy} onClick={()=>{setDialog(null);confirm("resume")}}><Play size={16}/>结束休息</button>:
            p.session_seconds>0&&<button data-action="rest" disabled={busy||!p.enabled||!!reason||conflict} onClick={()=>{setDialog(null);confirm("rest")}}><Coffee size={16}/>提前休息</button>)}
          <button data-action="toggle" disabled={busy||conflict} onClick={()=>{setDialog(null);toggleEnabled()}}>{p.enabled?<Pause size={15}/>:<Play size={15}/>}{observe?(p.enabled?"暂停观察":"继续观察"):(p.enabled?"停用":"启用")}</button>
          {!native&&<button data-action="delete" disabled={busy} className="lsq-warning" onClick={()=>{setDialog(null);confirm("delete")}}><Trash2 size={15}/>删除</button>}
        </>}
      </div>
    </Modal>}
  </article>;
}

export function policyOrdinals(items:Item[]):Map<string,string> {
  const groups=new Map<string,string[]>();
  for(const {policy:p} of items){
    const device=p.clients[0]||"";
    const ids=groups.get(device)||[];ids.push(p.id);groups.set(device,ids);
  }
  const result=new Map<string,string>();
  for(const ids of groups.values())if(ids.length>1)ids.sort().forEach((id,i)=>result.set(id,(i+1)+"/"+ids.length));
  return result;
}

export function Quotas({devices,initialClient,initialPolicy="",notify,lanAccess,nativeClients}:Props): JSX.Element {
  const [data,setData]=useState<{plan:Snapshot;received:number}|null>(null);
  const [categories,setCategories]=useState<Map<string,RuleEntry>>(new Map());
  const [imported,setImported]=useState<LegacyGroup[]>();
  const [catalogError,setCatalogError]=useState("");
  const [error,setError]=useState("");
  const [readError,setReadError]=useState("");
  const [editing,setEditing]=useState<Policy|null>(null);
  const [confirming,setConfirming]=useState<Confirmation|null>(null);
  const [busy,setBusy]=useState(false);
  const [time,setTime]=useState(performance.now());
  const ticket=useRef(0);
  const writing=useRef(false);
  const reading=useRef(false);
  const plan=data?.plan;
  const offline=plan?.mode==="gateway" && plan.meter==="off";
  useEffect(()=>{
    setEditing(null);
    setConfirming(null);
  },[initialClient,initialPolicy]);
  const record=(next:Snapshot):void=>{
    const received=performance.now();
    setData({plan:next,received});
    setTime(received);
    setReadError("");
  };
  const reload=async():Promise<void>=>{
    if(writing.current || reading.current || document.hidden)return;
    reading.current=true;
    const seq=++ticket.current;
    try{
      const next=await request<Snapshot>(endpoint);
      if(seq===ticket.current)record(next);
    }catch(e){if(seq===ticket.current)setReadError("读取配额失败。"+errorText(e));}
    finally{reading.current=false;}
  };
  useEffect(()=>{
    let mounted=true;
    request<Catalog>("/api/catalog").then(catalog=>{
      if(mounted)setImported(catalog.ikuai?.groups);
      if(mounted)setCategories(new Map(catalog.entries.map(app=>[app.name,app])));
    }).catch(e=>{if(mounted)setCatalogError("未能读取应用分类，当前按名称列出可用应用。"+errorText(e));});
    return ()=>{mounted=false; ticket.current++;};
  },[]);
  const paused=!!editing||!!confirming;
  useEffect(()=>{
    if(paused)return;
    const resume=():void=>{if(!document.hidden)void reload();};
    resume();
    document.addEventListener("visibilitychange",resume);
    window.addEventListener("steward-resume",resume);
    return ()=>{
      document.removeEventListener("visibilitychange",resume);
      window.removeEventListener("steward-resume",resume);
    };
  },[paused]);
  useEffect(()=>{
    if(paused)return;
    const tick=setInterval(()=>{if(!document.hidden)setTime(performance.now());},1000);
    const sync=setInterval(reload,plan?.sample_seconds===1?1000:5000);
    return ()=>{clearInterval(tick);clearInterval(sync);};
  },[paused,plan?.sample_seconds]);

  const list=useMemo(()=>{
    const managed=new Set(plan?.clients||[]);
    const lookup=new Map(devices.map(d=>[d.ip,d]));
    return merge(plan?.clients||[],devices.map(d=>d.ip)).map(ip=>{
      const device=lookup.get(ip);
      return {...(device||{ip,name:"",mac:"",online:false,seen:0,source:""}),managed:managed.has(ip)};
    });
  },[devices,plan?.clients]);

  const bound=new Set([...nativeClients,...(plan?.policies.filter(i=>i.native).flatMap(i=>i.policy.clients)||[])]);
  const mutate=async(action:"save"|Confirmation["action"],policies:Policy[],verified?:(ip:string)=>void):Promise<void>=>{
    if(writing.current||!plan)return;
    writing.current=true;
    setBusy(true);
    setError("");
    const seq=++ticket.current;
    let done=0;
    let sent=false;
    try{
      const current=await request<Snapshot>(endpoint);
      if(seq!==ticket.current)return;
      record(current);
      for(const p of policies){
        const previous=plan.policies.find(i=>i.policy.id===p.id);
        const latest=current.policies.find(i=>i.policy.id===p.id);
        const original=editing?.id===p.id ? editing : previous?.policy;
        if(p.id && (!latest||!original||!samePolicy(original,latest.policy)))throw new Error("原配额已变化，请关闭并重新编辑。");
        if(previous?.native?.rule_id!==latest?.native?.rule_id || previous?.native?.session?.mode!==latest?.native?.session?.mode)throw new Error("爱快绑定或计时方式已变化，请刷新核对。");
        if(latest?.native){
          if(action==="delete"||!sameSet(p.clients,latest.policy.clients)||!sameSet(p.apps,latest.policy.apps)||
             ((latest.policy.video_app || latest.native.session?.mode==="enforce") && p.clock!==latest.policy.clock) || p.video_app!==latest.policy.video_app)throw new Error("请在「选择规则」中调整协议。此处仅能修改时间与启停设置。");
        }else if(p.clients.some(ip=>bound.has(ip)||current.policies.some(i=>i.native&&i.policy.clients.includes(ip)))){
          throw new Error("设备已绑定爱快规则，请编辑原配额。");
        }
        const until=confirming?.item.state.rest_until;
        if(action==="resume" && (policies.length!==1 || confirming?.action!=="resume" || confirming.item.policy.id!==p.id ||
          !latest || !samePolicy(p,latest.policy) || !canResume(latest,current.server_time) || latest.state.rest_until!==until)){
          throw new Error("这次休息已结束或已变更，请重新核对。");
        }
        sent=false;
        const body=action==="save"?{...p,...(latest?.time_plan?{if_match:latest.time_plan.version}:{})}:action==="resume"?{id:p.id,rest_until:until}:{id:p.id};
        const result=await post<Snapshot>(endpoint+"/"+action,body);
        sent=true;
        const id=p.id||result.policies.find(i=>samePolicy(p,i.policy))?.policy.id;
        const fresh=await request<Snapshot>(endpoint);
        if(seq!==ticket.current)return;
        record(fresh);
        const found=fresh.policies.find(i=>i.policy.id===id);
        if(!id || (action==="delete"?!!found:action==="rest"?found?.reason!=="rest":!found||!samePolicy(found.policy,p))){
          throw new Error("回读结果不一致，请刷新后核对。");
        }
        if(action==="resume" && (!latest || !found || !verifyResume(latest,current.server_time,found,fresh.server_time))){
          throw new Error("未能确认结束本次休息或保留今日用时，请刷新核对。");
        }
        done++;
        if(policies.length>1 && done<policies.length)verified?.(p.clients[0]);
      }
      setEditing(null);
      setConfirming(null);
      const text=plan.observe_only?(action==="delete"?"观察项已删除":"观察设置已保存"):action==="resume"?"本次休息已结束，今日用时保留":action==="delete"?"配额已删除":action==="rest"?"已登记提前休息":done>1?"已分别保存 "+done+" 条配额":"配额已保存";
      notify((plan.mode==="preview"?"预览 · ":"")+text+"，已读回核对");
    }catch(e){
      if(seq!==ticket.current)return;
      const note=policies.length>1?"已核对 "+done+" / "+policies.length+" 条，后续提交已停止。"+(done?"已完成的地址已取消勾选。":""):"";
      const message=note+(sent?"请求已提交，请核查结果。":"")+errorText(e);
      if(editing)throw new Error(message);
      setConfirming(null);
      setError(message);
    }finally{
      writing.current=false;
      setBusy(false);
    }
  };

  if(!plan||!data)return <section className="lsq"><p role="status">{readError||"正在读取配额…"}</p>
    {readError&&<button onClick={reload}>重新读取</button>}</section>;
  const inspection=plan.inspection;
  const now=plan.server_time+Math.max(0,Math.floor((time-data.received)/1000));
  const preview=plan.mode==="preview";
  const healthy=!preview && !offline && freshSample(plan,now);
  const meter=preview?"预览模式":offline?"计量关闭":(plan.meter==="ebpf"?"eBPF":"数据包采样")+(healthy?" · 正常":" · 采样异常");
  const target=list.find(device=>device.ip===initialClient);
  const unavailable=!!initialClient && !target?.managed;
  const available=plan.clients.filter(ip=>!bound.has(ip));
  const preferred=initialClient ? (available.includes(initialClient)?initialClient:"") : available.length===1 ? available[0] : "";
  const visible=plan.policies
    .filter(({policy})=>(!initialClient || policy.clients.includes(initialClient))&&(!initialPolicy||policy.id===initialPolicy))
    .sort((a,b)=>Number(b.policy.enabled)-Number(a.policy.enabled)||(a.policy.clients[0]||"").localeCompare(b.policy.clients[0]||"")||a.policy.id.localeCompare(b.policy.id));
  const ordinals=policyOrdinals(plan.policies);
  const disabled=busy||offline;
  const observe=plan.observe_only===true;
  const heading=observe?"网络观察":"使用配额";
  const nativeOnly=visible.length>0?visible.every(item=>item.native):!!initialClient&&bound.has(initialClient);
  const deferred=visible.some(item=>sessionEnforced(item)||batchRule(item.policy.clock,item.native));
  const inspector=!nativeOnly&&inspection?.enabled&&<div className="lsq-meter lsq-inspection" aria-label="网关连接识别">
      <span className={inspection.ready?"lsq-good":"lsq-warning"}><Radio size={16} aria-hidden/>网关 nDPI {inspection.ready?"已就绪":"未就绪"}</span>
      <span>启动后识别 {fmt(inspection.identified)} 条（含重连）</span>
      <span>当前跟踪 {fmt(inspection.tracked)} 条</span>
      <span>限制中 {fmt(inspection.denied)} 条</span>
    </div>;
  return <section className="lsq" aria-label={heading}>
    <div className="lsq-heading lsq-top">
      <h1>{heading}</h1>
      <div className="lsq-buttons"><button aria-label={observe?"刷新观察":"刷新配额"} disabled={busy} onClick={reload}><RefreshCw size={16}/></button>
        <button className="lsq-primary" disabled={disabled||unavailable||!!initialPolicy||bound.has(initialClient)||!available.length||!plan.apps.length} onClick={()=>setEditing(blank(preferred))}><Plus size={17}/>{observe?"新增观察":"新增配额"}</button></div>
    </div>

    {(initialClient||initialPolicy)&&<div className="lsq-filter">
      <div><Monitor size={17} aria-hidden/><span>当前筛选 <b>{target?.name || (unavailable?"未受管设备":initialClient||"指定配额")}</b>{initialPolicy?" · 指定配额":""}</span></div>
      <a href="#quotas"><ArrowLeft size={15} aria-hidden/>{observe?"返回全部观察":"返回全部配额"}</a>
    </div>}
    <div className="lsq-meter compact-meter">
      {nativeOnly?<span><Activity size={16}/>爱快识别 · NAS计时</span>:<span className={healthy?"lsq-good":preview?"":"lsq-warning"}><Activity size={16}/>{meter}</span>}
      <span>{visible.filter(i=>i.policy.enabled).length} / {visible.length} 条已启用</span>
    </div>
    <details className="compact-disclosure compact-meter-detail"><summary>{observe?"仅观察 · 不限时、不阻断":"计时与采样说明"}<ChevronDown size={15}/></summary>
      <p>{observe?"按匹配流量逐秒累计，":deferred?"待确认的活跃用时不预扣。":plan.sample_seconds===1?"多个应用同时达标只计一次。":"每 5 秒按匹配流量累计。"}北京时间零点清零。网络活跃不等于实际观看。</p>
      {!nativeOnly&&!preview&&<div className="lsq-meter">
        <span>最新采样 {at(plan.last_sample)}</span>
        <span>独立网关 · {available.length} 个受管地址 · {plan.apps.length} 个可选应用</span>
        {plan.local_session_mode&&plan.local_session_mode!=="off"&&<span>本地会话{plan.local_session_mode==="compare"?"对照":"估算扣时"} · 已启用 {visible.filter(item=>item.policy.enabled&&localReading(item)).length} 条</span>}
        {plan.local_connection_only&&<span>{observe?"只统计可识别的应用连接。未识别的连接正常放行。":connectionScope}</span>}
      </div>}
      {inspection?.ready&&inspector}
    </details>
    {!inspection?.ready&&inspector}
    {preview&&<p>仅在内存中预览，不进行真实计时和拦截。重启后清除。</p>}
    {!nativeOnly&&offline&&<p className="lsq-warning">请在网关启用流量采集后管理配额。</p>}
    {!nativeOnly&&(!plan.clients.length||!plan.apps.length)&&<p className="lsq-warning">请在网关配置受管设备和可识别应用。</p>}
    {catalogError&&<p className="lsq-warning">{catalogError}</p>}
    {plan.error&&<p className="lsq-warning">{plan.error}</p>}
    {readError&&<p role="alert">{readError}</p>}
    {error&&<p role="alert">{error}</p>}
    {initialPolicy&&!visible.length&&<p role="alert">该配额已不存在或与设备不匹配。<a href="#quotas">返回全部配额</a></p>}
    {!initialPolicy&&visible.length===0 && <div className="lsq-empty"><Timer size={34}/>
      <h3>{unavailable?"该地址不在网关受管名单中":observe?"还没有观察应用":initialClient?"这台设备还没有配额":"还没有使用配额"}</h3>
      <p>{unavailable?"请核对设备地址，或返回全部配额选择其他设备。":observe?"选择要观察的应用。":"选择设备、应用和时长。"}</p></div>}
    <div className="compact-policy-grid">{visible.map(item=><Summary key={item.policy.id} item={item} plan={plan} now={now} devices={list} ordinal={ordinals.get(item.policy.id)} busy={item.native?busy:disabled}
      edit={()=>setEditing(item.policy)} toggleEnabled={()=>void mutate("save",[{...item.policy,enabled:!item.policy.enabled}])}
      confirm={action=>setConfirming({action,item})}/>)}</div>
    {editing&&<Editor lanAccess={lanAccess} imported={imported} initial={editing} plan={plan} devices={list.filter(d=>!bound.has(d.ip))} categories={categories} busy={busy}
      save={(policies,verified)=>mutate("save",policies,verified)} close={()=>setEditing(null)}/>}
    {confirming&&<Modal title={observe?"确认删除观察项？":confirming.action==="resume"?"确认结束本次休息？":confirming.action==="rest"?"确认提前休息？":"确认删除配额？"} busy={busy} close={()=>setConfirming(null)}>
      <div className="lsq-body"><h3>{confirming.item.policy.clients.map(ip=>[list.find(d=>d.ip===ip)?.name,ip].filter(Boolean).join(" · ")).join("、")}</h3>
        {observe?<p>该观察项和已记录的活跃时长将被删除。</p>:confirming.action==="resume"?<>
          <p>只结束原定于 {at(confirming.item.state.rest_until)} 到期的这次休息。保留今日已用时长 {elapsed(confirming.item.state.used)}。</p>
          <p>下次所选应用的流量达标时开始新一段计时。{confirming.item.native?"每日上限与其他爱快策略仍然生效。":"每日上限、手动拦截和分类暂停仍然生效。"}</p>
        </>:<p>{confirming.action==="rest"?"所选应用将休息 "+confirming.item.policy.rest_seconds/60+" 分钟，保留今日已用时长。":"这条配额及其用时记录将被移除，其他策略保留。"}</p>}
        {confirming.item.native?<NativeScope native={confirming.item.native}/>:<ScopeLink apps={confirming.item.policy.apps}/>}
        {preview&&<p>仅在当前预览中生效。</p>}
      </div>
      <div className="lsq-bottom lsq-heading"><button disabled={busy} onClick={()=>setConfirming(null)}>取消</button>
        <button className="lsq-primary" disabled={busy} onClick={()=>void mutate(confirming.action,[confirming.item.policy])}>
          <Check size={16}/>{confirming.action==="resume"?"确认结束休息":confirming.action==="rest"?"确认休息":"确认删除"}</button>
      </div>
    </Modal>}
  </section>;
}
