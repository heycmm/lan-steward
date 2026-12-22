import { useMemo, useRef, useState, type JSX } from "react";
import { ChevronDown, ChevronRight, CircleAlert, Layers, Search, Undo2, X } from "lucide-react";
import "./rule-picker.css";

export interface RuleEntry {
  name: string;
  category: string;
  subcategory?: string;
  id?: number;
  aliases?: string[];
}

export interface RuleGroup { name: string; members: string[] }
export interface RuleSelection { protocols: string[]; groups: string[] }

interface PickerProps {
  entries: RuleEntry[];
  availableGroups: RuleGroup[];
  selection: RuleSelection;
  onChange: (value: RuleSelection) => void;
  disabled: boolean;
}

type View = "all" | "selected" | "groups";
type Change = { before: RuleSelection; after: RuleSelection; message: string };
const pageSize = 60;
const order = new Intl.Collator("zh-CN", { numeric: true });
const normalize = (text: string): string => text.normalize("NFKC").trim().toLowerCase();
const union = (a: string[], b: string[]): string[] => [...new Set([...a, ...b])];

type IndexedRule = RuleEntry & { terms: string };
const wholeCategory = "整类规则";

function indexEntry(entry: RuleEntry): IndexedRule {
  const terms = [entry.name, entry.category, entry.subcategory, entry.id, ...(entry.aliases ?? [])];
  return { ...entry, terms: normalize(terms.join(" ")) };
}

function catalog(entries: RuleEntry[], groups: RuleGroup[]): Map<string, IndexedRule> {
  const index = new Map(entries.map(entry => [entry.name, indexEntry(entry)]));
  for (const group of groups) {
    for (const name of group.members) {
      if (!index.has(name)) index.set(name, indexEntry({ name, category: "其他" }));
    }
  }
  return new Map([...index].sort(([a], [b]) => order.compare(a, b)));
}

// A protocol can come from both direct selection and several overlapping
// groups. Splitting each affected reference keeps every other member active.
function withoutProtocols(selection: RuleSelection, groups: RuleGroup[], remove: Set<string>): RuleSelection {
  const split = groups.filter(group => group.members.some(name => remove.has(name)));
  const splitNames = new Set(split.map(group => group.name));
  const retained = groups.filter(group => !splitNames.has(group.name));
  const covered = new Set(retained.flatMap(group => group.members));
  const additions = split.flatMap(group => group.members).filter(name => !covered.has(name));
  return {
    groups: selection.groups.filter(name => !splitNames.has(name)),
    protocols: union(selection.protocols, additions).filter(name => !remove.has(name)),
  };
}

function matchesSelection(a: RuleSelection, b: RuleSelection): boolean {
  return a.protocols.length === b.protocols.length && a.groups.length === b.groups.length &&
    a.protocols.every((name, i) => name === b.protocols[i]) && a.groups.every((name, i) => name === b.groups[i]);
}

export function RulePicker({ entries, availableGroups, selection, onChange, disabled }: PickerProps): JSX.Element {
  const [view, setView] = useState<View>("all");
  const [search, setSearch] = useState("");
  const [category, setCategory] = useState("");
  const [expanded, setExpanded] = useState("");
  const [memberOf, setMemberOf] = useState("");
  const [limit, setLimit] = useState(pageSize);
  const [last, setLast] = useState<Change | null>(null);
  const input = useRef<HTMLInputElement>(null);
  const results = useRef<HTMLDivElement>(null);
  const groupMode = view === "groups";
  const groups = useMemo(() => {
    const byName = new Map(availableGroups.map(group => [group.name, group]));
    for (const name of selection.groups) {
      if (!byName.has(name)) byName.set(name, { name, members: [] });
    }
    return [...byName.values()];
  }, [availableGroups, selection.groups]);
  const index = useMemo(() => catalog(entries, availableGroups), [entries, availableGroups]);
  const items = useMemo(() => [
    ...index.values(),
    ...selection.protocols.filter(name => !index.has(name)).map(name => indexEntry({ name, category: "其他" })),
  ], [index, selection.protocols]);
  const categories = useMemo(() => [...new Set(items.map(row => row.category).filter(Boolean))].sort(order.compare), [items]);
  const chosenGroups = new Set(selection.groups);
  const linked = groups.filter(group => chosenGroups.has(group.name));
  const fromGroup = new Set(linked.flatMap(group => group.members));
  const chosen = new Set([...selection.protocols, ...fromGroup]);
  const broad = new Set([...chosen].filter(name => index.get(name)?.category === wholeCategory));
  const broadView = view === "selected" && category === wholeCategory;
  const members = new Set(groups.find(group => group.name === memberOf)?.members);
  const keywords = normalize(search).split(/[\s,、;]+/).filter(Boolean);
  const matches = (text: string): boolean => !search || keywords.some(word => text.includes(word));
  const groupRows = groupMode ? groups.filter(group => matches(normalize(group.name))) : [];
  const subcategoryOnly = !!category && !categories.includes(category);
  const expandedFilter = !!category && expanded === category;
  const appRows = groupMode ? [] : items.filter(row =>
    (view !== "selected" || chosen.has(row.name)) &&
    (!category || (expandedFilter
      ? row.category === category || row.subcategory === category
      : subcategoryOnly ? row.subcategory === category : row.category === category)) &&
    (!memberOf || members.has(row.name)) && matches(row.terms));
  const names = (groupMode ? groupRows : appRows).map(row => row.name);
  const selected = groupMode ? chosenGroups : chosen;
  const missing = groupMode ? groupRows.filter(row => row.members.length && !selected.has(row.name)).map(row => row.name)
    : names.filter(name => !selected.has(name));
  const checked = names.filter(name => selected.has(name));
  const undo = last && matchesSelection(last.after, selection) ? last : null;

  function top(): void {
    setLimit(pageSize);
    results.current?.scrollTo(0, 0);
  }
  function clearFilters(): void {
    setCategory(""); setExpanded(""); setSearch(""); setMemberOf(""); top();
  }
  function switchView(next: View): void {
    if (groupMode || next === "groups" || broadView) clearFilters();
    else top();
    setView(next);
  }
  function reviewCategories(): void {
    clearFilters();
    setView("selected");
    setCategory(wholeCategory);
  }
  function apply(after: RuleSelection, message: string): void {
    if (disabled) return;
    setLast({ before: selection, after, message });
    onChange(after);
  }
  function add(values: string[]): void {
    const next = groupMode ? { ...selection, groups: union(selection.groups, values) }
      : { ...selection, protocols: union(selection.protocols, values) };
    apply(next, "已勾选 " + values.length + (groupMode ? " 个组" : " 项"));
  }
  function expand(name: string, children: string[]): void {
    const next = withoutProtocols(selection, linked, new Set([name]));
    apply({ ...next, protocols: union(next.protocols, children) }, name + " 已拆成 " + children.length + " 项，可逐项取消");
    clearFilters();
    setView("selected");
    setCategory(name);
    setExpanded(name);
  }
  function remove(values: string[]): void {
    const removing = new Set(values);
    const next = groupMode ? { ...selection, groups: selection.groups.filter(name => !removing.has(name)) }
      : withoutProtocols(selection, linked, removing);
    const split = selection.groups.length - next.groups.length;
    const action = "已取消 " + values.length + (groupMode ? " 个组" : " 项");
    apply(next, !groupMode && split ? action + "，" + split + " 个组已拆成单项" : action);
  }
  const selectRow = (name: string): void => selected.has(name) ? remove([name]) : add([name]);
  const filters = !!(search || category || memberOf);

  return <section className="rule-picker" aria-label="规则选择">
    <div className="rp-query">
      <Search size={17} aria-hidden/>
      <input ref={input} type="search" value={search} aria-label="搜索规则" autoComplete="off"
        placeholder={groupMode ? "搜索协议组名称" : "搜名称、分类、ID，空格分隔"}
        onKeyDown={event => { if (event.key === "Enter") event.preventDefault(); }}
        onChange={event => { setSearch(event.target.value); top(); }}/>
      {search && <button type="button" aria-label="清除搜索" onClick={() => { setSearch(""); top(); input.current?.focus(); }}><X size={17}/></button>}
    </div>
    <div className="rp-filter">
      <div className="rp-switch" role="group" aria-label="规则视图">
        <button type="button" aria-pressed={view === "all"} onClick={() => switchView("all")}>全部</button>
        <button type="button" aria-pressed={view === "selected"} onClick={() => switchView("selected")}>已选 {chosen.size}</button>
        {!!groups.length && <button type="button" aria-pressed={groupMode} onClick={() => switchView("groups")}>协议组</button>}
      </div>
      {!groupMode && !!categories.length && <select aria-label="筛选分类" value={category}
        onChange={event => { setCategory(event.target.value); setExpanded(""); top(); }}>
        <option value="">全部分类</option>
        {subcategoryOnly && <option value={category}>{category}</option>}
        {categories.map(name => <option key={name}>{name}</option>)}
      </select>}
    </div>
    {!groupMode && (broad.size > 0 || broadView) && <div className="rp-wide">
      <CircleAlert size={15} aria-hidden/>
      <span>{broadView ? "拆开后只保留当前目录中的单项，可再逐项取消。" : "已选 " + broad.size + " 个整类，取消单项后仍可能匹配。"}</span>
      {broadView ? <button type="button" onClick={() => switchView("all")}>返回全部</button>
        : <button type="button" aria-label="仅看已选整类" onClick={reviewCategories}>查看整类</button>}
    </div>}
    {memberOf && <button type="button" className="rp-scope" onClick={clearFilters}>
      <Layers size={15} aria-hidden/>{memberOf}<X size={15} aria-hidden/>
    </button>}
    <div className="rp-bulk">
      <span aria-live="polite">{keywords.length > 1 ? "匹配任一" : "匹配"} {names.length} 项</span>
      <button type="button" aria-label="全选筛选结果" disabled={disabled || !missing.length} onClick={() => add(missing)}>全选 {missing.length}</button>
      <button type="button" aria-label="取消筛选结果" disabled={disabled || !checked.length} onClick={() => remove(checked)}>取消 {checked.length}</button>
    </div>
    <div ref={results} className="rp-list" role="group" aria-label={groupMode ? "协议组列表" : "应用列表"}>
      {groupRows.slice(0, limit).map(group => <div className="rp-group" key={group.name}>
        <label className="rp-option">
          <input type="checkbox" checked={chosenGroups.has(group.name)} aria-label={group.name}
            disabled={disabled || (!group.members.length && !chosenGroups.has(group.name))} onChange={() => selectRow(group.name)}/>
          <span><b>{group.name}</b><small>{group.members.length ? group.members.length + " 项 · 已选 " +
            group.members.filter(name => chosen.has(name)).length : "未获取成员"}</small></span>
        </label>
        {!!group.members.length && <button type="button" aria-label={"查看组内应用 " + group.name} onClick={() => {
          switchView("all"); setMemberOf(group.name);
        }}>查看<ChevronRight size={14} aria-hidden/></button>}
      </div>)}
      {appRows.slice(0, limit).map(item => {
        const children = broadView && broad.has(item.name)
          ? items.filter(e => e.category === item.name || e.subcategory === item.name).map(e => e.name) : [];
        return <div key={item.name} className="rp-group"><label className="rp-option">
          <input type="checkbox" aria-label={item.name} checked={chosen.has(item.name)}
            disabled={disabled} onChange={() => selectRow(item.name)}/>
          <span>
            <b>{item.name}</b>
            <small>{[item.category, item.subcategory, item.id].filter(Boolean).join(" · ")}</small>
          </span>
          {fromGroup.has(item.name) && <small className="rp-origin"><Layers size={13} aria-hidden/>组内</small>}
          {!chosen.has(item.name) && (broad.has(item.category) || broad.has(item.subcategory ?? "")) &&
            <small className="rp-covered">分类仍覆盖</small>}
        </label>
        {!!children.length && <button type="button" disabled={disabled}
          onClick={() => expand(item.name, children)}>拆成 {children.length} 项</button>}
        </div>;
      })}
      {!names.length && <div className="rp-empty">
        <span>{filters ? "没有匹配的规则" : view === "selected" ? "尚未勾选规则" : "暂无可选规则"}</span>
        {filters ? <button type="button" onClick={clearFilters}>清除筛选</button> :
          view === "selected" && <button type="button" onClick={() => switchView("all")}>去选择</button>}
      </div>}
      {limit < names.length && <button type="button" className="rp-more" onClick={() => setLimit(limit + pageSize)}>
        展开更多 · 还剩 {names.length - limit} 项<ChevronDown size={15} aria-hidden/>
      </button>}
    </div>
    <div className="rp-note" role="status">
      {undo ? <>
        <span>{undo.message}</span>
        <button type="button" disabled={disabled} onClick={() => { onChange(undo.before); setLast(null); }}>
          <Undo2 size={15} aria-hidden/>撤销
        </button>
      </> : groupMode ? "选择整组会包含全部成员，取消整组会保留独立勾选的应用。" :
        linked.length ? "单独取消组内应用会把相关组拆成单项，其他成员保留，原组不变。" :
        "批量操作覆盖全部匹配结果，未匹配项保持不变。"}
    </div>
  </section>;
}
