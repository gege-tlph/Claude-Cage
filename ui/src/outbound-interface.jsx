import React, { useEffect, useState } from "react";
import { ChevronDown } from "lucide-react";
import { api } from "./api";
import { PopupMenu, RadioItem } from "./popup-menu";
import { useTranslation } from "./interface-language.mjs";
import { MASKED_NAME, usePrivacyMask } from "./privacy-mask.mjs";

// 出口网卡 (D31, upstream issue #1595): the physical adapter the proxy core
// binds to. 自动 (empty) keeps today's choice by route; a named adapter is the
// only one used, and when it cannot be used the network stays closed rather
// than moving to another (mock Dvpnd1R5E5FNTEwF2iLSBm).
// GET /api/network/interfaces lists the physical adapters and the one bound.

// interfaceProblem names why a chosen adapter cannot be used, or "".
export function interfaceProblem(name, list) {
  if (!name || !list) return "";
  const found = list.find((item) => item.name === name);
  if (!found) return "找不到";
  if (!found.up) return "未连接";
  if (!found.ipv4) return "没有 IPv4 地址";
  return "";
}

function useInterfaces(refresh) {
  const [state, setState] = useState({ list: null, current: "" });
  useEffect(() => {
    let live = true;
    api("/network/interfaces")
      .then((value) => { if (live) setState({ list: value.interfaces ?? [], current: value.current ?? "" }); })
      .catch(() => { if (live) setState((old) => ({ ...old, list: old.list ?? [] })); });
    return () => { live = false; };
  }, [refresh]);
  return state;
}

// field: the row as a field head of the first run's 加密 DNS block (its
// name, the state after it, the choice at the right), not a settings row.
export function OutboundInterfaceRow({ value = "", onChange, disabled, field = false }) {
  const tr = useTranslation();
  const masked = usePrivacyMask();
  const [anchor, setAnchor] = useState(null);
  // Read again each time the list opens: adapters come and go.
  const [refresh, setRefresh] = useState(0);
  const { list, current } = useInterfaces(refresh);
  const problem = interfaceProblem(value, list);
  const address = (ipv4) => (masked ? MASKED_NAME : ipv4);
  const detail = (item) => !item.up ? tr("未连接")
    : [item.ipv4 ? address(item.ipv4) : tr("没有 IPv4 地址"), item.default_route && tr("默认路由")].filter(Boolean).join(" · ");
  const state = problem ? `${value} · ${tr(problem)}` : current ? tr("当前 {0}", current) : "";
  const choose = (next) => { setAnchor(null); if (next !== value) onChange(next); };
  const stateText = state && <small className={problem ? "outbound-interface-problem" : undefined}>{state}</small>;
  const trigger = <span className="inline-select"><button type="button" className="inline-select-trigger" disabled={disabled} aria-haspopup="menu" aria-expanded={Boolean(anchor)}
      title={tr("自动：按路由选默认的物理网卡，网卡变化时自动重新绑定。指定网卡：只用这一张，它不可用时外网保持关闭。")}
      onClick={(event) => { if (anchor) return setAnchor(null); setRefresh((n) => n + 1); setAnchor(event.currentTarget); }}>
      <span>{value || tr("自动")}</span>
      <ChevronDown size={14} aria-hidden="true" />
    </button></span>;
  const menu = anchor && <PopupMenu anchor={anchor} label={tr("出口网卡")} className="outbound-interface-menu" onClose={() => setAnchor(null)}>
      <RadioItem checked={!value} hint={current ? tr("当前 {0}", current) : undefined} onSelect={() => choose("")}>{tr("自动")}</RadioItem>
      {list?.length ? <div className="status-menu-sep" /> : null}
      {(list ?? []).map((item) => <RadioItem key={item.name} value={item.name} checked={value === item.name}
        disabled={(!item.up || !item.ipv4) && value !== item.name} hint={detail(item)} onSelect={() => choose(item.name)}>{item.name}</RadioItem>)}
      {value && !list?.some((item) => item.name === value) &&
        <RadioItem checked value={value} hint={tr("找不到")} onSelect={() => {}}>{value}</RadioItem>}
    </PopupMenu>;
  if (field) return <div className="dns-field outbound-interface-row">
    <div className="dns-field-head"><span className="dns-field-name">{tr("出口网卡")}{stateText}</span>{trigger}</div>
    {menu}
  </div>;
  return <div className="settings-row outbound-interface-row">
    <span className="settings-row-copy">
      <strong>{tr("出口网卡")}</strong>
      {stateText}
    </span>
    {trigger}
    {menu}
  </div>;
}
