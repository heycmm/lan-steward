"use strict";
/** @typedef {{category:string, queries:number, high:boolean, refused:number, until:number, apps:string[]}} Row */
/** @typedef {{demo:boolean, preview:boolean, model:boolean, client:string, clients:string[], rows:Row[], budget:number, total:number, mapped:number, updated:string, warning:string, blocked:string[], upstream:string, dns:string, source:string, revision:number, version:string, gateway_revision?:string}} Snapshot */
/** @typedef {{name:string,category:string,subcategory:string,id?:number}} Entry */
/** @typedef {{entries:Entry[],domains:Record<string,string[]>,version:string}} Catalog */
/** @param {string} id */
const byId = id => document.getElementById(id);
/** @param {string} tag @param {string} text */
function label(tag, text) {
  const element = document.createElement(tag);
  element.textContent = text;
  return element;
}
/** @param {string} path @param {RequestInit} options */
async function request(path, options) {
  const response = await fetch("/api/" + path, options);
  if (!response.ok) throw new Error((await response.text()).trim() || "服务返回 " + response.status);
  return response.json();
}
/** @param {string} method @param {Record<string,string>} fields */
function submit(method, fields) {
  return request(method, {method:"POST", headers:{"Content-Type":"application/json","X-LAN-Steward":"1"},
    body:JSON.stringify({client:state.client,...fields})});
}
/** @param {string} message */
function notice(message) {
  byId("error").hidden = !message;
  byId("error").textContent = message;
}
/** @param {()=>Promise<void>} action */
async function execute(action) {
  notice("");
  try {await action();} catch(error) {
    notice(error instanceof Error ? error.message : "操作失败");
  }
}
/** @type {Snapshot} */
let state;
/** @type {Catalog} */
let catalog;
let selected = "";
let revision = 0;
let page = 0;
const size = 10;
/** @param {Row} row */
const paused = row => row.until > Date.now()/1000;
const current = () => state.rows.find(row => row.category === selected);
const number = new Intl.NumberFormat("zh-CN");
const pauseNote = byId("policy-note").textContent;
const simulated = () => state.demo || state.preview;
function route() {
  const fallback=simulated() ? "模拟" : "未配置";
  return [
    label("span",(simulated() ? "模拟设备 " : "设备 ") + state.client),
    label("span","DNS 上游 " + (state.dns || fallback)),
    label("span","下一跳 " + (state.upstream || fallback))
  ];
}
const provenance = () => [state.source, state.revision ? "版本 "+state.revision : "未切换签名版本",
  state.updated && !state.updated.startsWith("0001") ? new Date(state.updated).toLocaleString("zh-CN") : ""
].filter(Boolean).join(" · ");

/** @param {string[]} domains */
function domainList(domains) {
  const list=label("div","");
  list.className="domains";
  const more=label("button","");
  let offset=0;
  function append() {
    const batch=domains.slice(offset,offset+24);
    offset+=batch.length;
    more.remove();
    list.append(...batch.map(host=>label("span",host)));
    if (offset<domains.length) {
      more.textContent="继续显示 · 还剩 "+number.format(domains.length-offset)+" 条";
      list.append(more);
    }
  }
  more.onclick=append;
  append();
  return list;
}

/** @param {number} amount @param {number} peak */
function rail(amount, peak) {
  const track = label("span", "");
  track.className = "track";
  const svg = document.createElementNS("http://www.w3.org/2000/svg","svg");
  svg.setAttribute("aria-hidden","true");
  if (amount) {
    const length = (amount/peak*98) + "%";
    const line = document.createElementNS(svg.namespaceURI,"line");
    for (const [name,value] of Object.entries({x1:"1%",x2:length,y1:"6",y2:"6",stroke:"currentColor","stroke-width":"5","stroke-linecap":"round"})) line.setAttribute(name,value);
    const dot = document.createElementNS(svg.namespaceURI,"circle");
    for (const [name,value] of Object.entries({cx:length,cy:"6",r:"4.5",fill:"white",stroke:"currentColor","stroke-width":"2.5"})) dot.setAttribute(name,value);
    svg.append(line,dot);
  }
  track.append(svg);
  return track;
}

/** @param {string} name @param {string} analysis */
function focusCategory(name, analysis) {
  selected = name;
  const row = current();
  for (const button of byId("rows").children) button.setAttribute("aria-pressed", String(button.dataset.category === selected));
  byId("focus").textContent = name;
  byId("source").textContent = analysis ? "AI 建议" : row.high ? "本地聚类" : "本地统计";
  const over = row.queries - state.budget;
  const comparison = state.budget ? (over > 0 ? "，比参考值多 " + over + " 次" : "，参考值为 " + state.budget + " 次") : "";
  byId("reason").textContent = analysis || "今天收到 " + row.queries + " 次该分类的 DNS 查询" + comparison + "。" + (row.high ? "在本机各分类中属于高频组，建议核对后台请求。" : "");
  byId("apps").replaceChildren(...row.apps.map(app => label("span", state.blocked.includes(app) ? app+" · 已拦截" : app)));
  byId("review").textContent = paused(row) ? "审阅并恢复 DNS" : "审阅暂停方案";
  byId("ai").hidden = !state.model;
  byId("explain").textContent = state.model ? "分析只发送分类和查询次数、参考值。AI 无权执行策略。" : "仅在本地分析查询频率。暂停前会列出涉及的域名。";
}

function renderMode() {
  byId("mode").textContent = state.demo ? "本地演示" : state.preview ? "本地审阅" : "旁路模式";
  byId("mode").classList.toggle("live", !state.demo && !state.preview);
}

function render() {
  renderMode();
  const context = state.demo || state.preview ? "模拟设备与请求计数，不接管网络。" : "只管理所选设备的普通 DNS 查询。";
  const build = state.gateway_revision && /^[0-9a-f]{40}$/.test(state.gateway_revision) ? state.gateway_revision.slice(0, 12) : "未标记";
  byId("context").textContent = context + " 网关版本 " + build;
  for (const id of ["device","target"]) {
    byId(id).replaceChildren(...state.clients.map((ip,i) => new Option(simulated() ? (["家庭平板","办公电脑"][i] || "模拟设备")+" · "+ip : ip,ip)));
    byId(id).value = state.client;
  }
  byId("overview-route").replaceChildren(...route());
  byId("manage-blocks").textContent = "管理应用拦截 · "+state.blocked.length;
  byId("count").textContent = number.format(state.rows.reduce((sum,row) => sum+row.queries,0));
  byId("denied").textContent = number.format(state.rows.reduce((sum,row) => sum+row.refused,0));
  const peak = Math.max(...state.rows.map(row => row.queries),1);
  const buttons = state.rows.map(row => {
    const button = label("button","");
    button.disabled = !row.category;
    button.dataset.category = row.category;
    button.className = paused(row) ? "flow paused" : "flow";
    const count = label("span",number.format(row.queries));
    count.className = "num";
    const blocked=(row.apps || []).filter(name=>state.blocked.includes(name)).length;
    const status = label("span",paused(row) ? "已暂停" : blocked ? blocked+" 项拦截" : "放行");
    status.className = "state";
    if (blocked) status.classList.add("warning");
    button.append(label("span",row.category || "未分类"),rail(row.queries,peak), count,status);
    button.onclick = () => {
      focusCategory(row.category,"");
      if (matchMedia("(max-width: 640px)").matches) byId("focus").scrollIntoView({block:"center"});
    };
    return button;
  });
  byId("rows").replaceChildren(...buttons);
  focusCategory(selected && current() ? selected : state.rows.find(row => row.category).category, "");
  notice(state.warning);
}
/** @param {string} client */
async function load(client) {
  const token = ++revision;
  byId("device").disabled = true;
  byId("review").disabled = true;
  byId("answer").textContent = "";
  try {
    const next = await request("state?client="+encodeURIComponent(client),{});
    if (token !== revision) return;
    if (state?.client !== next.client) selected = "";
    state = {...next,blocked:next.blocked || []};
    render();
    byId("review").disabled = false;
  } finally {
    if (token === revision) {
      if (state) byId("device").value=state.client;
      byId("device").disabled = false;
    }
  }
}
byId("device").onchange = () => execute(() => load(byId("device").value));
byId("reload").onclick = () => execute(() => load(byId("device").value));
byId("review").onclick = () => execute(async () => {
  const row = current();
  const client = state.client;
  const action = paused(row) ? "resume" : "pause";
  const data = await request("catalog",{});
  if (client !== state.client || row!==current()) return;
  if (row.apps.some(app=>!Object.hasOwn(data.domains,app))) {
    await load(client);
    throw new Error("映射已改变，请重新审阅暂停范围");
  }
  const domains = data.entries.filter(app=>app.category===row.category && Object.hasOwn(data.domains,app.name)).flatMap(app=>data.domains[app.name]);
  byId("policy-note").hidden=false;
  byId("policy-note").textContent=pauseNote+" 单独设置的应用拦截不受影响。";
  byId("question").textContent = action==="pause" ? "暂停这个分类 30 分钟？" : "现在恢复这个分类？";
  byId("impact").textContent = (state.demo || state.preview ? "模拟 · " : "") + client + " · " + row.category + " · " + domains.length + " 条域名规则（*. 包含根域）";
  byId("affected").replaceChildren(domainList(domains));
  byId("apply").textContent = action==="pause" ? "确认暂停" : "确认恢复";
  byId("apply").onclick = () => execute(async () => {
    byId("confirm").close();
    if (client!==state.client || current()!==row || (action==="resume"&&!paused(row))) throw new Error("状态已变化，请重新审阅");
    await submit("policy",{action,category:row.category,version:data.version});
    await load(client);
  });
  byId("confirm").showModal();
});
byId("cancel").onclick = () => byId("confirm").close();
byId("probe").onsubmit = event => {
  event.preventDefault();
  const token = revision;
  byId("answer").textContent="";
  execute(async () => {
    const result = await submit("check",{host:byId("domain").value});
    if (token!==revision) return;
    const reason = result.blocked ? "拒绝 · 应用前置拦截" : result.refused ? "拒绝 · 分类已暂停" : "放行";
    byId("answer").textContent = (result.app.name ? result.app.name + " · " + result.app.category : "未命中映射") + " · " + reason;
    byId("answer").classList.toggle("warning",result.refused);
  });
};
byId("ai").onclick = () => execute(async () => {
  const token=revision;
  byId("ai").disabled=true;
  byId("ai").textContent="分析中…";
  try {
    const result=await submit("advise",{});
    const actions={observe:"继续观察",review:"人工复核",limit:"考虑限制"};
    if (token===revision) focusCategory(result.category,actions[result.advice.action]+"。"+result.advice.reason);
  } finally {
    byId("ai").disabled=false;
    byId("ai").textContent="请 AI 分析分类统计";
  }
});

/** @param {string} name */
function mapped(name) {
  return Object.hasOwn(catalog.domains,name) ? catalog.domains[name] : [];
}

/** @param {Entry} app */
function inspectBlock(app) {
  const client=state.client;
  const token=revision;
  const domains=mapped(app.name);
  const remove=state.blocked.includes(app.name);
  const row=state.rows.find(item=>item.category===app.category);
  const verb=remove ? "解除拦截" : "拦截";
  byId("question").textContent=remove ? "解除这个应用的前置拦截？" : "为这台设备拦截应用？";
  byId("impact").textContent=[(simulated()?"模拟 · ":"")+client,app.name,app.category,number.format(domains.length)+" 条域名规则"].filter(Boolean).join(" · ");
  byId("affected").replaceChildren(domains.length ? domainList(domains) : label("p","当前没有匹配规则，解除后将移除此应用的拦截记录。"));
  const scope=remove ? "解除后，新查询按其他策略处理。" : "限制此设备匹配的普通 DNS 查询，在启用连接识别时还会阻断已识别连接。拦截范围会随同名应用的规则更新。";
  const temporary=row && paused(row) ? " 此分类仍处于临时暂停中。" : " 不改变分类暂停策略。";
  const save=simulated() ? " 仅模拟，重启后清除。" : " 保存到本机，服务重启后保留。";
  byId("policy-note").hidden=false;
  byId("policy-note").textContent=scope+temporary+save+" *. 包含根域和子域，~ 只匹配紧邻指定父域的一层主机标签，其余仅限完整域名。"+provenance();
  byId("apply").textContent="确认"+verb;
  byId("apply").onclick=()=>execute(async()=>{
    byId("confirm").close();
    if (token!==revision || client!==state.client || state.version!==catalog.version) throw new Error("设备或规则已变化，请刷新目录后重新审阅");
    byId("block-receipt").textContent="";
    const panel=byId("library").querySelector(".list");
    panel.inert=true;
    let receiptError="";
    try {
      const expected=new Set(state.blocked);
      if (remove) expected.delete(app.name);
      else expected.add(app.name);
      const result=await submit("blocks/batch",{version:catalog.version,expected:state.blocked,
        block:remove?[]:[app.name],unblock:remove?[app.name]:[]});
      if (!Array.isArray(result.blocked) || result.blocked.length!==expected.size ||
          !result.blocked.every(name=>expected.has(name))) receiptError="网关回执与预期不一致。";
    } catch(error) {
      // The write may still have committed after a lost response; reconcile by reading.
      receiptError=error instanceof Error ? error.message : "操作结果尚未确认";
    } finally {
      panel.inert=false;
    }
    if (token!==revision || byId("library").hidden) return;
    await loadDirectory(client);
    if (client!==state.client || byId("library").hidden) return;
    if (state.blocked.includes(app.name)===remove) throw new Error((receiptError?receiptError+" ":"")+"未读到预期的拦截状态，请刷新目录核对");
    byId("block-receipt").textContent=(simulated()?"模拟 · ":"")+client+" · "+app.name+(remove?" 已解除拦截":" 已拦截")+
      (receiptError?" · 当时未收到确认，回读已一致":"");
  });
  byId("confirm").showModal();
}

/** @param {string[]} domains */
function domainCell(domains) {
  if (!domains.length) return label("td","仅目录");
  if (domains.length===1) return label("td",domains[0]);
  const cell=label("td","");
  const details=label("details","");
  details.append(label("summary",number.format(domains.length)+" 条域名规则"));
  details.ontoggle=()=>{
    if (details.open && details.childElementCount===1) details.append(domainList(domains));
  };
  cell.append(details);
  return cell;
}

function results() {
  if (!catalog) return;
  const text=byId("search").value.trim().toLowerCase();
  const category=byId("category").value;
  const blocked=new Set(state.blocked);
  const onlyBlocked=byId("blocked-only").checked;
  const onlyExecutable=byId("only").checked;
  const found=catalog.entries.filter(app => {
    const domains=mapped(app.name);
    return (!category||category===app.category) && (!onlyExecutable||domains.length) &&
      (!onlyBlocked||blocked.has(app.name)) &&
      (!text||[app.name,app.category,app.subcategory,app.id].join(" ").toLowerCase().includes(text)||domains.some(host=>host.includes(text)));
  });
  const pages=Math.ceil(found.length/size);
  page=Math.max(0,Math.min(page,pages-1));
  const rows=found.slice(page*size,page*size+size).map(app=>{
    const tr=label("tr","");
    const name=label("td",app.name);
    if (app.id!=null) name.append(label("small","AppID "+app.id));
    const group=label("td",app.category);
    if (app.subcategory) group.append(label("small",app.subcategory));
    const domains=mapped(app.name);
    const actions=label("td","");
    const active=blocked.has(app.name);
    if (active || domains.length) {
      const button=label("button",active?"解除拦截":"按设备拦截");
      button.setAttribute("aria-label",button.textContent+" "+app.name);
      button.onclick=()=>inspectBlock(app);
      if (active) {
        const status=label("small","已拦截");
        status.className="warning";
        actions.append(status);
      }
      actions.append(button);
    } else {
      actions.append(label("small","暂无可执行规则"));
    }
    tr.append(name,group,domainCell(domains),actions);
    return tr;
  });
  byId("entries").replaceChildren(...rows);
  byId("pages").textContent = found.length ? number.format(found.length)+" 项 · 第 "+(page+1)+" / "+pages+" 页" : "未找到应用";
  byId("prev").disabled=page===0;
  byId("next").disabled=page+1>=pages;
}
for (const id of ["search","only","category","blocked-only"]) byId(id).oninput=()=>{page=0;results();};
byId("prev").onclick=()=>{page--;results();};
byId("next").onclick=()=>{page++;results();};
function showView(name) {
  if (name!=="quotas") {
    clearTimeout(quotaTimer);
    clearInterval(quotaClock);
    quotaTicket++;
    if (byId("quota-editor").open) byId("quota-editor").close();
    if (location.hash==="#quotas") history.replaceState(null,"",location.pathname+location.search);
  }
  if (name!=="updates") {
    clearTimeout(updateTimer);
    updateTicket++;
    if (location.hash==="#updates") history.replaceState(null,"",location.pathname+location.search);
    if (state) renderMode();
  }
  for (const [button,section] of [["overview","home"],["quotas","quotas-panel"],["directory","library"],["approvals","inbox"],["updates","updates-panel"]]) {
    byId(section).hidden=button!==name;
    byId(button).setAttribute("aria-pressed",String(button===name));
  }
}

/** @param {string} client */
async function loadDirectory(client) {
  const token=++revision;
  const panel=byId("library").querySelector(".list");
  panel.inert=true;
  byId("target").disabled=true;
  byId("reload-catalog").disabled=true;
  byId("block-receipt").textContent="";
  byId("coverage").textContent="正在读取规则和设备状态…";
  try {
    const [data,next]=await Promise.all([request("catalog",{}),request("state?client="+encodeURIComponent(client),{})]);
    if (token!==revision || byId("library").hidden) return;
    if (next.version!==data.version) throw new Error("目录正在切换版本，请刷新后重试");
    if (state?.client!==next.client) selected="";
    state={...next,blocked:next.blocked || []};
    const keys=new Set(data.entries.map(app=>app.name));
    const missing=state.blocked.filter(name=>!keys.has(name)).map(name=>({name,category:"",subcategory:"未收录"}));
    catalog={...data,entries:[...missing,...data.entries]};
    render();
    const category=byId("category").value;
    const types=[...new Set(data.entries.map(app=>app.category))];
    byId("category").replaceChildren(new Option("全部分类",""),...types.map(name=>new Option(name,name)));
    if (types.includes(category)) byId("category").value=category;
    byId("coverage").textContent=number.format(data.entries.length)+" 个目录条目，"+number.format(Object.keys(data.domains).length)+" 个应用有域名规则。";
    byId("path").replaceChildren(...route());
    byId("durability").textContent=simulated() ? "模拟 · 重启清除" : "前置拦截 · 重启保留";
    byId("durability").classList.toggle("live",!simulated());
    byId("blocked-count").textContent="已拦截 "+state.blocked.length;
    byId("origin").textContent=provenance()+"　*. 包含根域和子域。应用拦截随同名规则更新，与分类临时暂停独立。";
    results();
    panel.inert=false;
  } finally {
    if (token===revision) {
      if (state) byId("target").value=state.client;
      byId("target").disabled=false;
      byId("reload-catalog").disabled=false;
      if (panel.inert) byId("coverage").textContent="未能核对设备状态，请刷新目录。";
    }
  }
}
function openDirectory() {
  showView("directory");
  page=0;
  return loadDirectory(state?.client || "");
}
byId("directory").onclick=()=>execute(openDirectory);
byId("manage-blocks").onclick=()=>execute(async()=>{
  byId("search").value="";
  byId("category").value="";
  byId("only").checked=false;
  byId("blocked-only").checked=state.blocked.length>0;
  await openDirectory();
});
byId("target").onchange=()=>execute(async()=>{
  page=0;
  await loadDirectory(byId("target").value);
});
byId("reload-catalog").onclick=()=>execute(()=>loadDirectory(state?.client || ""));
byId("overview").onclick=()=>{showView("overview");execute(()=>load(byId("device").value));};
setInterval(()=>{
  if(state && state.rows.some(row=>row.until&&!paused(row)) && !byId("home").hidden && !byId("confirm").open && !byId("device").disabled) execute(()=>load(state.client));
},5000);


/** @typedef {Entry & {key:string,domain:string,count:number,approved:string}} Mapping */
/** @typedef {{source:string,pending:Mapping[],approved:Mapping[],received:number,covered:number,generic:number,excluded:number,expires:string,paused:Record<string,number>}} ReviewSet */
/** @type {ReviewSet} */
let reviewSet;
let reviewTab="pending";
const sourceLabels={
  demo:["读取示例","演示只使用虚构域名，操作不会写入正式规则。"],
  file:["读取本地候选","只读取本机最近 24 小时内生成的候选文件。"],
  gateway:["从爱快读取","点击后读取最近 500 条访问记录，仅在内存中提取候选。"]
};

/** @param {string} action @param {Record<string,string>} fields */
function reviewRequest(action,fields) {
  return request("reviews/"+action,{method:"POST",headers:{"Content-Type":"application/json","X-LAN-Steward":"1"},body:JSON.stringify(fields)});
}

/** @param {Mapping} item */
function inspectMapping(item) {
  const adding=reviewTab==="pending";
  const temporary=reviewSet.source==="demo";
  const dialog=byId("confirm");
  byId("policy-note").hidden=true;
  byId("question").textContent=adding ? "批准这条域名映射？" : "撤销这条域名映射？";
  byId("impact").textContent=(adding?"仅匹配这个完整域名，子域名不在范围内。":"撤销后，这个域名不再按此应用分类。")+
    (temporary?"变更仅用于本次演示。":state.preview?"变更会保存在本机。当前未启用网络转发。":"保存后对所有受管设备的后续 DNS 查询生效。");
  byId("affected").replaceChildren(...[item.domain,item.name,item.category].map(value=>label("span",value)));
  byId("apply").textContent=adding?"确认批准":"确认撤销";
  byId("apply").onclick=()=>execute(async()=>{
    dialog.close();
    byId("receipt").textContent="";
    const next=await reviewRequest(adding?"approve":"revoke",{key:item.key});
    showReviews(next);
    byId("receipt").textContent=(adding?"已批准 ":"已撤销 ")+item.domain+(temporary?" · 模拟生效":" · 已保存到本机");
  });
  dialog.showModal();
}

function matches() {
  const list=byId("matches");
  const text=byId("find-rule").value.trim().toLowerCase();
  const pending=reviewTab==="pending";
  const visible=reviewSet[reviewTab].filter(item=>
    [item.domain,item.name,item.category,item.subcategory].join(" ").toLowerCase().includes(text));
  const rows=visible.map(item=>{
    const row=label("div","");
    row.className="mapping";
    const app=label("div",item.name);
    app.append(label("small",[item.category,item.subcategory].filter(Boolean).join(" / ")));
    if(item.id!=null) app.append(label("small","AppID "+item.id));
    const name=label("div",item.domain);
    name.className="host";
    const metadata=pending ? "出现 "+item.count+" 次" : new Date(item.approved).toLocaleDateString("zh-CN")+" 批准";
    const count=reviewSet.paused[item.category] || 0;
    const locked=pending && count>0;
    name.append(label("small",locked ? count+" 台设备正在暂停此分类，恢复后可批准" : metadata));
    const button=label("button",pending ? "审阅" : "撤销");
    button.setAttribute("aria-label",button.textContent+" "+item.domain);
    button.disabled=locked;
    button.onclick=()=>inspectMapping(item);
    row.append(app,name,button);
    return row;
  });
  const empty=text ? "未找到匹配的应用或域名" : pending ?
    (reviewSet.expires.startsWith("0001")?"点击上方按钮读取候选，核对后再批准。":"本批次没有待审阅的规则。") : "尚未批准任何映射。内置规则和配置文件不受这里的操作影响。";
  list.replaceChildren(...(rows.length?rows:[label("p",empty)]));
}

/** @param {ReviewSet} data */
function showReviews(data) {
  reviewSet=data;
  const [button,description]=sourceLabels[data.source];
  byId("collect").textContent=button;
  byId("review-source").textContent=description;
  byId("pending").textContent="待审阅 · "+data.pending.length;
  byId("approved").textContent="已批准 · "+data.approved.length;
  for(const id of ["pending","approved"]) byId(id).setAttribute("aria-pressed",String(reviewTab===id));
  const detail=byId("batch-detail");
  detail.hidden=reviewTab!=="pending"||data.expires.startsWith("0001");
  detail.textContent=["读取 "+data.received+" 条", "通用分类 "+data.generic+" 条","已有映射 "+data.covered+" 条",
    "其他排除 "+data.excluded+" 条",new Date(data.expires).toLocaleTimeString("zh-CN",{hour12:false})+" 到期"].join(" · ");
  matches();
}
async function openReviews() {
  showView("approvals");
  if (!state) await load("");
  if (!state || byId("inbox").hidden) return;
  const response=await request("reviews",{});
  if (byId("inbox").hidden) return;
  byId("receipt").textContent="";
  showReviews(response);
}
byId("approvals").onclick=()=>execute(openReviews);
byId("collect").onclick=()=>execute(async()=>{
  const button=byId("collect");
  const original=button.textContent;
  button.disabled=true;
  button.textContent="读取中…";
  byId("receipt").textContent="";
  try {
    const next=await reviewRequest("load",{});
    reviewTab="pending";
    byId("find-rule").value="";
    showReviews(next);
  } finally {
    button.disabled=false;
    button.textContent=original;
  }
});
for (const id of ["pending","approved"]) byId(id).onclick=()=>{
  reviewTab=id;
  byId("find-rule").value="";
  showReviews(reviewSet);
};
byId("find-rule").oninput=matches;
setInterval(()=>{
  if (!byId("inbox").hidden && reviewSet && !reviewSet.expires.startsWith("0001") &&
      new Date(reviewSet.expires).getTime()<=Date.now() && !byId("confirm").open) {
    showReviews({...reviewSet,pending:[],expires:"0001"});
    byId("receipt").textContent="候选已到期，请重新读取。";
  }
},5000);

/** @typedef {"subscribe"|"collect"|"publish"} JobID */
/** @typedef {{id:JobID,enabled:boolean,time:string}} Schedule */
/** @typedef {Schedule & {ready:boolean,reason:string,running:boolean,lastAt:string,status:"idle"|"running"|"success"|"failed",message:string,nextAt:string}} Job */
/** @typedef {{managed:boolean,revision:number,source:string,updated:string,jobs:Job[]}} UpdatePlan */
const updateTasks={
  subscribe:["订阅公共规则","从 GitHub 获取规则包，验证签名后更新本实例的应用规则。"],
  collect:["采集爱快规则","从爱快读取私有分类和候选域名，仅保存在本机，不公开。"],
  publish:["发布公共规则","将已审核的公共规则签名并发布到 heycmm/lan-steward-rules。需配置 GitHub 令牌和签名密钥。"]
};
const jobStatus={idle:"尚未运行",running:"运行中",success:"运行成功",failed:"运行失败"};
const beijing=new Intl.DateTimeFormat("zh-CN",{
  timeZone:"Asia/Shanghai",year:"numeric",month:"2-digit",day:"2-digit",hour:"2-digit",minute:"2-digit",hourCycle:"h23"
});
/** @param {string} value */
const localTime=value=>value && !value.startsWith("0001") ? beijing.format(new Date(value)) : "";
/** @type {UpdatePlan} */
let updatePlan;
let updateTicket=0;
let updateTimer=0;
/** @param {JobID} id @param {string} part */
const jobPart=(id,part)=>byId(id+"-"+part);
/** @param {JobID} id */
const getJob=id=>updatePlan.jobs.find(item=>item.id===id);
/** @param {JobID} id */
function scheduleInput(id) {
  return {id,enabled:jobPart(id,"enabled").checked,time:jobPart(id,"time").value.slice(0,5)};
}
/** @param {Schedule} a @param {Schedule} b */
const sameSchedule=(a,b)=>a.enabled===b.enabled && a.time===b.time;
/** @param {JobID} id */
function updateControls(id) {
  const job=getJob(id);
  const input=scheduleInput(id);
  const changed=!sameSchedule(input,job);
  const canEdit=updatePlan.managed && (job.ready || job.enabled);
  const running=job.running || job.status==="running";
  jobPart(id,"enabled").disabled=!canEdit;
  jobPart(id,"time").disabled=!updatePlan.managed || !job.ready;
  jobPart(id,"save").disabled=!canEdit || !changed || !jobPart(id,"time").validity.valid || (input.enabled && !job.ready);
  jobPart(id,"run").disabled=!updatePlan.managed || !job.ready || running;
  jobPart(id,"run").textContent=running ? "运行中…" : "立即运行";
  byId("job-"+id).dataset.edited=String(changed);
}

/** @param {JobID} id */
function addJob(id) {
  const [title,description]=updateTasks[id];
  const row=byId("job-template").content.firstElementChild.cloneNode(true);
  row.id="job-"+id;
  row.dataset.job=id;
  row.setAttribute("aria-label",title);
  row.querySelector("h2").textContent=title;
  for (const part of row.querySelectorAll("[data-part]")) part.id=id+"-"+part.dataset.part;
  byId("jobs").append(row);
  jobPart(id,"description").textContent=description;
  const form=row.querySelector("form");
  form.setAttribute("aria-label",title+"设置");
  jobPart(id,"enabled").setAttribute("aria-label",title+"每日定时");
  jobPart(id,"time").setAttribute("aria-label",title+"北京时间");
  form.oninput=()=>{
    updateControls(id);
    jobPart(id,"receipt").classList.remove("warning");
    jobPart(id,"receipt").textContent=row.dataset.edited==="true" ? "设置尚未保存" : "";
  };
  form.onsubmit=event=>{
    event.preventDefault();
    if (jobPart(id,"save").disabled) return;
    const input=scheduleInput(id);
    const save=()=>changeUpdate("settings",input);
    if (id==="publish" && input.enabled) confirmPublish("每天北京时间 "+input.time+" 自动发布","确认启用",save);
    else save();
  };
  jobPart(id,"run").onclick=()=>{
    if (jobPart(id,"run").disabled) return;
    const run=()=>changeUpdate("run",{id});
    if (id==="publish") confirmPublish("立即发布一次","确认发布",run);
    else run();
  };
}

/** @param {string} when @param {string} button @param {()=>Promise<void>} send */
function confirmPublish(when,button,send) {
  const dialog=byId("confirm");
  byId("question").textContent=when+"？";
  byId("impact").textContent="将代表整个 Docker 实例，向下列公开仓库发布已审核的公共规则。";
  byId("affected").replaceChildren(label("span","heycmm/lan-steward-rules"));
  byId("policy-note").hidden=false;
  byId("policy-note").textContent="任何人都可以查看发布的内容。家庭访问记录、设备信息、私有分类和候选域名不会随包发布。";
  byId("apply").textContent=button;
  byId("apply").onclick=()=>{
    dialog.close();
    if (!byId("updates-panel").hidden) send();
  };
  dialog.showModal();
  byId("cancel").focus();
}

/** @param {UpdatePlan} data */
function renderUpdates(data) {
  if (!Array.isArray(data.jobs) || Object.keys(updateTasks).some(id=>!data.jobs.some(job=>job.id===id))) {
    throw new Error("任务状态不完整，请刷新状态。");
  }
  updatePlan=data;
  byId("mode").textContent=data.managed ? "Docker 实例" : "只读预览";
  byId("mode").classList.toggle("live",data.managed);
  byId("updates-readonly").hidden=data.managed;
  const updated=localTime(data.updated);
  byId("updates-source").textContent=[data.source,data.revision ? "版本 "+data.revision : "尚无签名版本",updated && "更新于 "+updated].filter(Boolean).join(" · ");
  for (const job of data.jobs) {
    const id=job.id;
    if (!Object.hasOwn(updateTasks,id)) continue;
    if (!byId("job-"+id)) addJob(id);
    const row=byId("job-"+id);
    const status=job.running ? "running" : job.status;
    row.dataset.status=status;
    jobPart(id,"status").textContent=jobStatus[status];
    jobPart(id,"reason").textContent=job.reason || (!job.ready ? "请在 Docker 主机检查此任务的配置。" : "");
    jobPart(id,"last").textContent="上次运行　"+(localTime(job.lastAt)||"暂无");
    jobPart(id,"next").textContent="下次运行　"+(job.enabled ? localTime(job.nextAt)||"待安排" : "定时关闭");
    jobPart(id,"message").textContent=job.message;
    // A refresh must not overwrite another job's unsaved edits.
    if (row.dataset.edited!=="true" || !data.managed || (!job.ready && !job.enabled)) {
      if (jobPart(id,"enabled").checked!==job.enabled || jobPart(id,"time").value!==job.time) {
        jobPart(id,"receipt").textContent="";
      }
      jobPart(id,"enabled").checked=job.enabled;
      jobPart(id,"time").value=job.time;
    }
    if (!job.ready) jobPart(id,"time").value=job.time;
    updateControls(id);
  }
}

/** @param {string} text */
function updateError(text) {
  byId("updates-error").textContent=text;
  byId("updates-error").hidden=!text;
}

/** @param {number} token */
function followUpdates(token) {
  if (token!==updateTicket) return;
  byId("refresh-updates").disabled=false;
  byId("jobs").inert=false;
  if (updatePlan?.jobs.some(job=>job.running || job.status==="running")) {
    updateTimer=setTimeout(readUpdates,1800);
  }
}

async function readUpdates() {
  clearTimeout(updateTimer);
  const token=++updateTicket;
  byId("refresh-updates").disabled=true;
  try {
    const data=await request("updates",{cache:"no-store"});
    if (token!==updateTicket) return;
    renderUpdates(data);
    updateError("");
  } catch {
    if (token===updateTicket) updateError("读取更新状态失败，请检查服务连接并刷新。");
  } finally {
    followUpdates(token);
  }
}

/** @param {"settings"|"run"} method @param {Schedule|{id:JobID}} body */
async function changeUpdate(method,body) {
  const {id}=body;
  const receipt=jobPart(id,"receipt");
  const settings="enabled" in body;
  clearTimeout(updateTimer);
  const token=++updateTicket;
  byId("jobs").inert=true;
  byId("refresh-updates").disabled=true;
  updateError("");
  receipt.classList.remove("warning");
  receipt.textContent=settings?"正在保存…":"正在提交任务…";
  let sent=false;
  try {
    const data=await request("updates/"+method,{method:"POST",headers:{"Content-Type":"application/json","X-LAN-Steward":"1"},body:JSON.stringify(body)});
    if (token!==updateTicket) return;
    sent=true;
    renderUpdates(data);
    const saved=await request("updates",{cache:"no-store"});
    if (token!==updateTicket) return;
    renderUpdates(saved);
    if (settings) {
      if (!sameSchedule(getJob(id),body)) {
        receipt.classList.add("warning");
        receipt.textContent="保存后读到的设置不一致，请刷新核对。";
        return;
      }
      receipt.textContent=body.enabled ? "已保存 · 每天 "+body.time+" 运行" : "已保存 · 定时已关闭";
    } else {
      receipt.textContent=byId("job-"+id).dataset.edited==="true" ? "设置尚未保存" : "";
    }
  } catch {
    if (token!==updateTicket) return;
    receipt.classList.add("warning");
    receipt.textContent=sent ? "请求已提交，未能核对结果。请刷新状态。" : "未能确认请求结果，请刷新状态并检查任务配置。";
  } finally {
    followUpdates(token);
  }
}

function openUpdates() {
  revision++;
  showView("updates");
  byId("mode").textContent="读取中";
  byId("mode").classList.remove("live");
  return readUpdates();
}
byId("refresh-updates").onclick=readUpdates;
byId("updates").onclick=()=>{
  if (location.hash!=="#updates") location.hash="updates";
  else execute(openUpdates);
};
/** @typedef {{id:string,clients:string[],apps:string[],daily_seconds:number,session_seconds:number,rest_seconds:number,clock:"elapsed"|"traffic",threshold_bps:number,enabled:boolean,video_app?:string,video_gap_seconds?:number}} QuotaPolicy */
/** @typedef {{rule_id:number,ready:boolean,confirmed:boolean,trial?:{charged_seconds:number,estimated_seconds:number,missing_seconds:number},protocols:string[],groups:string[],group_details?:{name:string,members:string[]}[]}} NativeScope */
/** @typedef {{time_plan?:{daily_seconds:number,session_seconds:number,bonus_seconds:number,daily_bonus_seconds?:number,session_bonus_seconds?:number,daily_remaining_seconds?:number,penalty_seconds?:number,tomorrow_daily_seconds?:number},policy:QuotaPolicy,state:{used:number,session_used:number,deadline:number,rest_until:number,gaps:number,last_sample:number,gap?:boolean,pending?:boolean,frozen?:boolean},reason:""|"rest"|"daily",confirmed:boolean,flows:number,app_connections?:Record<string,number>,native?:NativeScope,conflict:boolean}} Quota */
/** @typedef {{mode:"gateway"|"preview",meter:"ebpf"|"packet"|"off",observe_only?:boolean,standby?:boolean,inspection?:{enabled:boolean,ready:boolean,identified:number,tracked:number},server_time:number,healthy:boolean,last_sample:number,error:string,clients:string[],apps:string[],policies:Quota[]}} QuotaPlan */
/** @type {QuotaPlan} */
let quotaPlan;
let quotaTicket=0;
let quotaTimer=0;
let quotaClock=0;
const quotaForm=byId("quota-form");
const quotaDialog=byId("quota-editor");
let quotaReadAt=0;
const quotaNow=()=>quotaPlan.server_time+Math.floor((performance.now()-quotaReadAt)/1000);
const quotaSample=new Intl.DateTimeFormat("zh-CN",{timeZone:"Asia/Shanghai",month:"2-digit",day:"2-digit",hour:"2-digit",minute:"2-digit",second:"2-digit",hourCycle:"h23"});
/** @param {number} value */
const sampleAt=value=>value>0 ? quotaSample.format(new Date(value*1000))+" 北京时间" : "尚无采样";
/** @param {number} value */
function duration(value) {
  const t=Math.max(0,Math.floor(value));
  return [Math.floor(t/3600),Math.floor(t/60)%60,t%60].map(part=>String(part).padStart(2,"0")).join(":");
}
function meterNote() {
  if (quotaPlan.standby) return "网关待命。配置受管设备并开启流量采集后，即可新增观察。";
  if (quotaPlan.observe_only) return "仅观察已识别连接的活跃流量，不限时、不阻断。";
  if (quotaPlan.mode==="preview") return "预览模式 · 只在内存中模拟设置与休息，不计真实流量，不执行网络限制。重启后清除。";
  if (quotaPlan.meter==="off" && quotaPlan.policies.some(item=>item.native)) return quotaPlan.healthy?"爱快采样正常。":"爱快采样待核对。";
  if (quotaPlan.meter==="off") return "网关尚未开启流量采样，请在 gateway 模式开启采样后核对执行状态。";
  return "流量达到阈值时累计每日用时。固定倒计时开始后，即使停止使用也会继续。";
}

/** @param {Quota} item */
function restrictionSummary(item) {
  if (quotaPlan.mode==="preview") return "模拟限制，不影响实际网络";
  if (item.conflict) return "地址归属冲突，已暂停执行";
  if (!item.confirmed) return "已达限制条件，尚未确认执行";
  if (item.native) return "爱快已确认规则 #"+item.native.rule_id+" 已开启";
  const connections=Object.values(item.app_connections||{}).reduce((sum,count)=>sum+count,0);
  const targets=[];
  if (connections) targets.push(connections+" 条已识别连接");
  if (item.flows) targets.push(item.flows+" 个目标地址");
  return targets.length ? "已确认 DNS 拦截及 "+targets.join("、") : "仅限制 DNS 查询，暂无可单独限制的连接或目标地址";
}

/** @param {Quota} item */
function activeLimits(item) {
  const time=item.time_plan;
  return time ? {...item.policy,daily_seconds:time.daily_seconds,session_seconds:time.session_seconds} : item.policy;
}

/** @param {HTMLElement} card @param {Quota} item */
function tickQuota(card,item) {
  const {state:s,reason,confirmed}=item,p=activeLimits(item);
  const field=name=>card.querySelector('[data-field="'+name+'"]');
  const now=quotaNow();
  const counting=p.enabled && p.clock==="elapsed" && s.deadline>0 && !reason;
  const left=Math.max(0,s.deadline-now);
  const used=counting ? Math.max(0,p.session_seconds-left) : s.session_used;
  field("session-label").textContent=counting ? "本段倒计时" : "本段用时";
  field("session").textContent=counting ? duration(left) : duration(used)+" / "+duration(p.session_seconds);
  card.querySelectorAll("progress")[1].value=used;
  const preview=quotaPlan.mode==="preview";
  let status="已启用";
  let detail=p.session_seconds ? "每段 "+p.session_seconds/60+" 分钟，休息 "+p.rest_seconds/60+" 分钟" : item.policy.daily_seconds ? "仅限制每日总额" : "仅按时段控制";
  if (!p.enabled) status=s.frozen?"倒计时已冻结":"已停用";
  else if (reason==="schedule") status="当前时段禁用";
  else if (reason==="daily") status="已达每日上限";
  else if (reason==="rest") status=s.rest_until>now ? "休息中 · "+duration(s.rest_until-now) : s.rest_until ? "等待更新" : "等待开始休息";
  else if (preview) status="模拟启用";
  else if (item.native && (!item.native.ready || !item.native.confirmed)) status="爱快待核对";
  else if (quotaPlan.meter==="off" && !item.native) status="采样已关闭";
  else if (!quotaPlan.healthy) status="采样异常";
  else if (quotaPlan.observe_only) status="观察中";
  else if (counting) status=left ? "倒计时中" : "等待更新";
  else if (p.clock==="elapsed" && p.session_seconds) status="等待首次命中";
  if (p.enabled && reason) detail=restrictionSummary(item);
  field("execution").textContent=quotaPlan.observe_only?"仅统计网络活跃时间":detail;
  if (item.time_plan?.daily_bonus_seconds) field("execution").textContent+=" · 全天加时 +"+item.time_plan.daily_bonus_seconds/60+" 分钟";
  if (item.time_plan?.session_bonus_seconds) field("execution").textContent+=" · 本段加时 +"+item.time_plan.session_bonus_seconds/60+" 分钟";
  if (item.time_plan?.penalty_seconds) field("execution").textContent+=" · 今日扣时 "+item.time_plan.penalty_seconds/60+" 分钟";
  const tomorrow=item.time_plan?.tomorrow_daily_seconds;
  if (tomorrow!==undefined && tomorrow<item.policy.daily_seconds) field("execution").textContent+=" · 明日总额 "+duration(tomorrow);
  field("execution").classList.toggle("warning",!!reason && !preview && !confirmed);
  field("status").textContent=status;
  field("status").classList.toggle("live",p.enabled && !reason && !preview && quotaPlan.healthy && (quotaPlan.meter!=="off"||!!(item.native?.ready&&item.native.confirmed)));
  field("status").classList.toggle("warning",!!reason);
}

/** @param {Quota} item @returns {string[]} */
function quotaScope(item) {
  const {native}=item;
  if (!native) return item.policy.apps;
  if (!native.confirmed) return ["爱快规则范围尚未核实"];
  const members=new Map(native.group_details?.map(group=>[group.name,group.members]));
  const groups=(native.groups||[...members.keys()]).map(name=>"协议组「"+name+"」："+(members.get(name)?.join("、")||"成员未返回"));
  const scope=[...(native.protocols||[]),...groups];
  return scope.length ? scope : ["爱快未返回协议范围"];
}
const nativeScopeNote="如需调整设备或协议，请登录管理后台编辑爱快规则。";

/** @param {Quota} item */
function quotaCard(item) {
  const {state:s}=item,p=activeLimits(item);
  const card=byId("quota-card").content.firstElementChild.cloneNode(true);
  card.dataset.policy=p.id;
  const field=name=>card.querySelector('[data-field="'+name+'"]');
  const action=name=>card.querySelector('[data-action="'+name+'"]');
  card.querySelector("h2").textContent=p.clients.join(" · ");
  field("apps").textContent=quotaScope(item).join("、");
  if (item.native) {
    field("scope-note").textContent="爱快规则 #"+item.native.rule_id+" · "+nativeScopeNote;
    const trial=item.native.trial;
    if (trial) {
      field("scope-note").textContent+=" 同期扣时 "+duration(trial.charged_seconds)+" · 新算法试算 "+duration(trial.estimated_seconds)+"（不影响阻断）";
      if (trial.missing_seconds) field("scope-note").textContent+=" · "+trial.missing_seconds+" 秒缺少可比数据";
    }
    action("delete").hidden=true;
    action("edit").textContent="编辑时长";
  }
  const remaining=item.time_plan?.daily_remaining_seconds??Math.max(0,p.daily_seconds-s.used);
  field("daily").textContent=duration(s.used)+(item.policy.daily_seconds ? " / "+duration(p.daily_seconds)+(p.enabled&&!item.conflict?" · 全天剩余 "+duration(remaining):"") : " · 未设每日上限");
  const [day,session]=card.querySelectorAll("progress");
  day.hidden=!item.policy.daily_seconds;
  day.max=p.daily_seconds||1;
  day.value=p.daily_seconds?Math.min(s.used,p.daily_seconds):1;
  session.closest("section").hidden=!p.session_seconds;
  session.max=p.session_seconds||1;
  const clock=p.session_seconds ? (p.clock==="elapsed" ? "首次达标后固定倒计时" : "按活跃时间累计") : "";
  field("details").textContent=[clock,p.video_app?p.video_app+" 连续观看估算 "+p.video_gap_seconds+" 秒窗口":"",p.threshold_bps ? "阈值 "+number.format(p.threshold_bps)+" 字节/秒" : "有匹配载荷即计时","最近采样 "+sampleAt(s.last_sample)].filter(Boolean).join(" · ");
  field("gaps").textContent=s.gaps ? (s.gap?"采样中断 · ":"")+"累计缺口 "+number.format(s.gaps)+" 次，缺失时段不补计活跃时间。" : "";
  field("gaps").className="warning";
  const onBreak=item.confirmed && s.rest_until>quotaNow();
  action("rest").hidden=!!quotaPlan.observe_only;
  action("rest").textContent=onBreak?"结束休息":"提前休息";
  action("rest").disabled=!p.enabled || !p.rest_seconds || !!item.reason&&!onBreak;
  action("rest").onclick=()=>confirmQuota(onBreak?"resume":"rest",item);
  action("delete").onclick=()=>confirmQuota("delete",item);
  action("edit").onclick=()=>editQuota(item);
  action("toggle").textContent=p.enabled?"停用":"启用";
  action("toggle").onclick=()=>mutateQuota("save",{...p,enabled:!p.enabled});
  tickQuota(card,item);
  return card;
}

/** @param {QuotaPlan} data */
function showQuotas(data) {
  quotaReadAt=performance.now();
  const policies=data.policies||[];
  const bound=new Set(policies.flatMap(item=>item.native?item.policy.clients:[]));
  const clients=(data.clients||[]).filter(client=>!bound.has(client));
  quotaPlan={...data,policies,clients};
  const preview=data.mode==="preview";
  const observe=!!data.observe_only;
  byId("mode").textContent=data.standby?"网关待命":observe?"仅观察":preview?"配额预览":"旁路模式";
  byId("mode").classList.toggle("live",!preview);
  byId("quota-title").textContent=byId("quotas").textContent=observe?"网络观察":"使用配额";
  byId("quota-description").textContent=observe?"按设备和应用记录今日网络活跃时间。":"同一条配额中的应用共享每日总额和分段休息。";
  byId("new-quota").textContent=observe?"新增观察":"新增配额";
  byId("new-quota").hidden=!!data.standby || (bound.size>0 && !clients.length);
  const meter={ebpf:"eBPF",packet:"数据包采样",off:"采样已关闭"}[data.meter];
  const ready=!preview && data.meter!=="off" && data.healthy;
  byId("quota-meter").textContent=preview?"内存预览":data.meter==="off"?meter:meter+(ready?" · 采样正常":" · 采样异常");
  byId("quota-meter").classList.toggle("live",ready);
  byId("quota-sampled").textContent=preview ? "未连接流量计时" : "最新采样 "+sampleAt(data.last_sample);
  byId("quota-mode").textContent=meterNote();
  if (data.inspection?.enabled) {
    const info=data.inspection;
    byId("quota-mode").textContent+=info.ready
      ? " 已识别 "+number.format(info.identified)+" 条连接，当前跟踪 "+number.format(info.tracked)+" 条。"
      : " 连接识别未就绪。";
  }
  byId("quota-warning").textContent=data.error || "";
  const list=byId("quota-list");
  const focus=document.activeElement;
  const position=[...list.querySelectorAll("article")].findIndex(card=>card.contains(focus));
  const cards=quotaPlan.policies.map(quotaCard);
  const empty=observe?"还没有观察项。选择设备和应用开始观察。":"还没有使用配额。选择设备和应用，设置每日总额或分段休息。";
  list.replaceChildren(...(cards.length?cards:data.standby?[]:[label("p",empty)]));
  if (position>=0 && focus.dataset.action) cards[position]?.querySelector('[data-action="'+focus.dataset.action+'"]')?.focus({preventScroll:true});
  byId("new-quota").disabled=!clients.length || !data.apps?.length;
  if (!byId("new-quota").hidden && byId("new-quota").disabled) byId("quota-warning").textContent+=" 请先配置受管设备和可识别应用。";
}

/** @param {string} id */
const checkedValues=id=>[...byId(id).querySelectorAll("input:checked")].map(input=>input.value);
/** @param {string} id @param {string[]} values @param {string[]} selected */
function quotaChoices(id,values,selected) {
  byId(id).replaceChildren(...values.map(value=>{
    const choice=label("label","");
    const input=document.createElement("input");
    input.type="checkbox";
    input.value=value;
    input.checked=selected.includes(value);
    choice.append(input,label("span",value));
    return choice;
  }));
}
const quotaApps=byId("quota-apps");
const quotaUndo=byId("quota-undo");
function searchQuotaApps() {
  const search=byId("quota-search").value;
  const terms=search.normalize("NFKC").toLowerCase().split(/[\s,、;]+/).filter(Boolean);
  const only=byId("quota-only").checked;
  let shown=0, checked=0, total=0;
  for (const choice of quotaApps.children) {
    const input=choice.firstElementChild;
    const name=input.value.normalize("NFKC").toLowerCase();
    choice.hidden=(only && !input.checked) || (search.length>0 && !terms.some(term=>name.includes(term)));
    if (input.checked) total++;
    if (choice.hidden) continue;
    shown++;
    if (input.checked) checked++;
  }
  byId("quota-all").disabled=shown===checked;
  byId("quota-none").disabled=!checked;
  byId("quota-empty").hidden=shown>0;
  byId("quota-empty").textContent=only?"没有匹配的已选应用，可关闭「只看已选」。":"没有匹配的应用。";
  byId("quota-selected").textContent="当前结果 "+shown+" 项，已选 "+checked+" 项 · 共选 "+total+" 项";
}
function resetQuotaSearch() {
  quotaApps.scrollTop=0;
  searchQuotaApps();
}
/** @param {HTMLInputElement[]} changed */
function recordQuotaChange(changed) {
  if (!changed.length) return;
  quotaUndo.disabled=false;
  quotaUndo.onclick=()=>{
    for (const input of changed) input.checked=!input.checked;
    quotaUndo.disabled=true;
    quotaUndo.onclick=null;
    searchQuotaApps();
  };
  searchQuotaApps();
}
/** @param {string} selector */
function flipQuotaResults(selector) {
  const changed=[...quotaApps.querySelectorAll("label:not([hidden]) input"+selector)];
  for (const input of changed) input.checked=!input.checked;
  recordQuotaChange(changed);
}
function quotaLimits() {
  const session=byId("quota-session").valueAsNumber>0;
  const rest=byId("quota-rest");
  if (rest.disabled!==!session) {
    if (!session) rest.dataset.previous=rest.value;
    rest.value=session ? rest.dataset.previous || "15" : "0";
  }
  rest.min=session?"1":"0";
  rest.disabled=!session;
  byId("quota-clock").disabled=!session;
  const hint=byId("quota-clock").value==="elapsed" ? "首次流量达标后开始分段倒计时。停止使用或离线时，倒计时仍继续。" : "每段仅累计匹配流量达标的时间。";
  byId("quota-clock-hint").textContent=(session?hint:"")+" 每日用时只累计活跃时间。阈值填 0 时，有匹配载荷即计时。";
}
byId("quota-session").oninput=quotaLimits;
byId("quota-clock").onchange=quotaLimits;
byId("quota-search").oninput=resetQuotaSearch;
byId("quota-search").onkeydown=event=>{if (event.key==="Enter") event.preventDefault();};
byId("quota-only").onchange=resetQuotaSearch;
byId("quota-all").onclick=()=>flipQuotaResults(":not(:checked)");
byId("quota-none").onclick=()=>flipQuotaResults(":checked");
quotaApps.onchange=event=>recordQuotaChange([event.target]);
byId("cancel-quota").onclick=()=>quotaDialog.close();

/** @param {Quota|null} item */
function editQuota(item) {
  const policy=item?.policy;
  const observe=!!quotaPlan.observe_only;
  const preferred=quotaPlan.clients.includes(state?.client) ? state.client : quotaPlan.clients[0];
  quotaForm.reset();
  quotaUndo.disabled=true;
  quotaUndo.onclick=null;
  quotaForm.dataset.policy=policy?.id || "";
  byId("quota-heading").textContent=(policy?"编辑":"新增")+(observe?"观察":"配额");
  byId("quota-app-label").textContent=observe?"观察应用":"受限应用";
  byId("quota-enable-label").textContent=observe?"启用这条观察":"启用这条配额";
  byId("save-quota").textContent=observe?"保存观察":"保存配额";
  byId("quota-form-error").textContent="";
  byId("quota-editor-note").textContent=meterNote();
  const native=!!item?.native;
  byId("quota-clients").closest("fieldset").hidden=native;
  quotaApps.closest("fieldset").hidden=native;
  byId("quota-native").hidden=!native;
  byId("quota-native").textContent=native ? policy.clients.join(" · ")+" · "+quotaScope(item).join("、")+"。"+nativeScopeNote : "";
  if (!native) {
    quotaChoices("quota-clients",quotaPlan.clients,policy?.clients || [preferred]);
    quotaChoices("quota-apps",quotaPlan.apps,policy?.apps || []);
    resetQuotaSearch();
  }
  byId("quota-rest").disabled=false;
  byId("quota-rest").dataset.previous="";
  if (policy) {
    byId("quota-daily").value=policy.daily_seconds/60;
    byId("quota-session").value=policy.session_seconds/60;
    byId("quota-rest").value=policy.rest_seconds/60;
    byId("quota-clock").value=policy.clock;
    byId("quota-threshold").value=policy.threshold_bps;
    byId("quota-enabled").checked=policy.enabled;
  }
  byId("quota-limits").hidden=observe;
  byId("quota-limits-note").hidden=observe;
  byId("quota-clock").closest("label").hidden=observe;
  byId("quota-clock-hint").hidden=observe;
  byId("quota-daily").disabled=observe;
  byId("quota-session").disabled=observe;
  if (observe) {
    byId("quota-daily").value="0";
    byId("quota-session").value="0";
    byId("quota-clock").value="traffic";
  }
  quotaLimits();
  quotaDialog.showModal();
  quotaDialog.scrollTop=0;
}
byId("new-quota").onclick=()=>editQuota(null);
quotaForm.onsubmit=event=>{
  event.preventDefault();
  const id=quotaForm.dataset.policy;
  const item=quotaPlan.policies.find(entry=>entry.policy.id===id);
  const saved=item?.policy;
  const input={
    id, clients:item?.native?saved.clients:checkedValues("quota-clients"), apps:item?.native?saved.apps:checkedValues("quota-apps"),
    daily_seconds:byId("quota-daily").valueAsNumber*60, session_seconds:byId("quota-session").valueAsNumber*60,
    rest_seconds:byId("quota-rest").valueAsNumber*60, clock:byId("quota-clock").value,
    threshold_bps:byId("quota-threshold").valueAsNumber, enabled:byId("quota-enabled").checked
  };
  const error=byId("quota-form-error");
  if (saved?.video_app) {
    if(input.clock!=="traffic" || !input.apps.includes(saved.video_app)){
      error.textContent="请在家长端关闭连续观看估算后，再调整该应用或切换计时方式。";
      return;
    }
    Object.assign(input,{video_app:saved.video_app,video_gap_seconds:saved.video_gap_seconds});
  }
  if (!input.clients.length || !input.apps.length) {
    error.textContent="请至少选择一个设备地址和一个应用。";
  } else if (!quotaPlan.observe_only && !input.daily_seconds && !input.session_seconds) {
    error.textContent="每日总额和每段时长至少保留一项。";
  } else if (input.daily_seconds && input.session_seconds>input.daily_seconds) {
    error.textContent="每段时长不可超过每日总额。";
  } else if (quotaPlan.policies.some(({policy:p})=>p.id!==input.id && p.clients.some(ip=>input.clients.includes(ip)) && p.apps.some(name=>input.apps.includes(name)))) {
    error.textContent="已有配额包含相同的设备和应用。请编辑原配额或调整选择。";
  } else {
    mutateQuota("save",input);
  }
};
/** @param {"rest"|"resume"|"delete"} action @param {Quota} item */
function confirmQuota(action,item) {
  const {policy}=item;
  const rest=action==="rest";
  const resume=action==="resume";
  const until=quotaPlan.policies.find(item=>item.policy.id===policy.id)?.state.rest_until;
  const verb=resume?"结束休息":rest?"提前休息":quotaPlan.observe_only?"删除观察项":"删除配额";
  byId("question").textContent=resume?"现在结束本次休息？":rest?"现在开始休息？":quotaPlan.observe_only?"删除这条观察项？":"删除这条配额？";
  byId("impact").textContent=policy.clients.join(" · ");
  byId("affected").replaceChildren(...quotaScope(item).map(name=>label("span",name)));
  byId("policy-note").hidden=false;
  byId("policy-note").textContent=(resume?"保留今日已用时长和其他限制，下一段从匹配流量达标时开始。":rest?"所选应用将提前休息 "+policy.rest_seconds/60+" 分钟，最晚到北京时间零点。保留今日已用时长。":"将移除此配额和对应计时记录，其他拦截策略保留。")+(quotaPlan.mode==="preview"?" 此次操作仅在内存中演示。":"");
  if (quotaPlan.observe_only) byId("policy-note").textContent="将删除该观察项和对应的活跃时间记录。";
  byId("apply").textContent="确认"+verb;
  byId("apply").onclick=()=>{
    byId("confirm").close();
    if (!byId("quotas-panel").hidden) mutateQuota(action,resume?{id:policy.id,rest_until:until}:{id:policy.id});
  };
  byId("confirm").showModal();
  byId("cancel").focus();
}
/** @param {QuotaPolicy} a @param {QuotaPolicy} b */
function sameQuota(a,b) {
  return a.daily_seconds===b.daily_seconds && a.session_seconds===b.session_seconds &&
    a.rest_seconds===b.rest_seconds && a.clock===b.clock && a.video_app===b.video_app && a.video_gap_seconds===b.video_gap_seconds && a.threshold_bps===b.threshold_bps && a.enabled===b.enabled &&
    a.clients.length===b.clients.length && a.clients.every(ip=>b.clients.includes(ip)) &&
    a.apps.length===b.apps.length && a.apps.every(name=>b.apps.includes(name));
}
function pollQuotas() {
  if (quotaPlan?.mode!=="preview" && !byId("quotas-panel").hidden) {
    quotaTimer=setTimeout(()=>{
      if (quotaDialog.open || byId("confirm").open || document.hidden) pollQuotas();
      else readQuotas();
    },1000);
  }
}
async function readQuotas() {
  const ticket=++quotaTicket;
  clearTimeout(quotaTimer);
  byId("refresh-quotas").disabled=true;
  try {
    const data=await request("quotas",{cache:"no-store"});
    if (ticket!==quotaTicket) return;
    showQuotas(data);
    byId("quota-error").textContent="";
  } catch (error) {
    if (ticket===quotaTicket) byId("quota-error").textContent="未能刷新配额。"+error.message;
  } finally {
    if (ticket===quotaTicket) {
      byId("refresh-quotas").disabled=false;
      pollQuotas();
    }
  }
}
/** @param {"save"|"rest"|"resume"|"delete"} action @param {QuotaPolicy|{id:string,rest_until?:number}} body */
async function mutateQuota(action,body) {
  const ticket=++quotaTicket;
  clearTimeout(quotaTimer);
  const panel=byId("quotas-panel");
  const receipt=byId("quota-message");
  const error=byId(quotaDialog.open?"quota-form-error":"quota-error");
  error.textContent="";
  receipt.textContent="";
  panel.inert=true;
  quotaForm.inert=true;
  let sent=false;
  try {
    const result=await request("quotas/"+action,{method:"POST",headers:{"Content-Type":"application/json","X-LAN-Steward":"1"},body:JSON.stringify(body)});
    sent=true;
    if (ticket!==quotaTicket) return;
    const savedID=body.id || result.policies.find(({policy})=>sameQuota(body,policy))?.policy.id;
    const data=await request("quotas",{cache:"no-store"});
    if (ticket!==quotaTicket) return;
    showQuotas(data);
    const found=quotaPlan.policies.find(({policy})=>policy.id===savedID);
    const verified=action==="delete" ? !found : action==="resume" ? found?.state.rest_until===0 && found?.reason!=="rest" : action==="rest" ? found?.reason==="rest" : found && sameQuota(body,found.policy);
    if (!savedID || !verified) throw new Error("回读状态与请求不符，请刷新配额核对。");
    if (quotaDialog.open) quotaDialog.close();
    const text={save:data.observe_only?"观察设置已保存":"配额已保存",resume:"本次休息已结束，今日已用时长保留",delete:data.observe_only?"观察项已删除":"配额已删除",rest:found?.state.rest_until?"已记录提前休息":"已登记休息请求，等待执行"};
    receipt.textContent=(data.mode==="preview"?"模拟 · ":"")+text[action]+"，已核对。";
  } catch (err) {
    if (ticket===quotaTicket) error.textContent=(sent?"已提交，未能确认结果。":"操作失败。")+err.message;
  } finally {
    if (ticket===quotaTicket) {
      panel.inert=false;
      quotaForm.inert=false;
      byId("refresh-quotas").disabled=false;
      pollQuotas();
    }
  }
}
function openQuotas() {
  revision++;
  showView("quotas");
  byId("quotas-panel").inert=false;
  quotaForm.inert=false;
  byId("mode").textContent="读取中";
  byId("mode").classList.remove("live");
  clearInterval(quotaClock);
  quotaClock=setInterval(()=>{
    if (!quotaPlan || document.hidden) return;
    const cards=byId("quota-list").querySelectorAll("article");
    cards.forEach((card,i)=>tickQuota(card,quotaPlan.policies[i]));
  },1000);
  return readQuotas();
}
byId("refresh-quotas").onclick=readQuotas;
byId("quotas").onclick=()=>{
  if (location.hash!=="#quotas") location.hash="quotas";
  else execute(openQuotas);
};
function fromLocation() {
  if (location.hash==="#updates") execute(openUpdates);
  else if (location.hash==="#quotas") execute(openQuotas);
  else if (location.hash==="#reviews") execute(openReviews);
  else {
    showView("overview");
    execute(()=>load(byId("device").value));
  }
}
window.addEventListener("hashchange",fromLocation);
fromLocation();
