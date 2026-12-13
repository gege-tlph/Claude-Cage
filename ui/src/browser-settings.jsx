import React, { useEffect, useState } from 'react';
import { Globe2, Info, LayoutPanelLeft, Puzzle, Search, ShieldCheck, ExternalLink } from 'lucide-react';
import { api } from './api';
import { InlineSelect } from './inline-select';
import { BrowserCookies } from './browser-cookies';
import { BrowserExtensions } from './browser-extensions';
import './browser-settings.css';
import { useTranslation } from "./interface-language.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { withHttps } from "./web-address.mjs";

const sections = [
  { id: 'general', title: '新标签页', icon: Globe2, search: '启动 新标签页 主页 默认 地址 网址' },
  { id: 'appearance', title: '外观', icon: LayoutPanelLeft, search: '外观 标签栏 布局 横排 竖排' },
  { id: 'privacy', title: '隐私与网站数据', icon: ShieldCheck, search: '隐私 cookie 网站数据 权限 清除 浏览记录' },
  { id: 'extensions', title: '扩展', icon: Puzzle, search: '扩展 插件 管理 安装 导入 edge chrome' },
  { id: 'about', title: '关于浏览器', icon: Info, search: '关于 浏览器 chromium 版本' },
];
export function BrowserSettingsPage({ tab, tabs, currentHome, layout, onLayoutChange, onSaved, onInternal, onOpenPage, onConfirm, onSectionChange }) {
  const tr = useTranslation();
  const [section, setSection] = useState(tab.url.split('#')[1] || 'general'), [query, setQuery] = useState('');
  const [home, setHome] = useState(currentHome || 'https://www.bing.com/'), [savedHome, setSavedHome] = useState(currentHome || 'https://www.bing.com/');
  const [saving, setSaving] = useState(false), [error, setError] = useState(''), [saved, setSaved] = useState(false);
  const [loading, setLoading] = useState(true);
  const [cookieSession, setCookieSession] = useState('normal');
  const [info, setInfo] = useState(null);
  useEffect(() => { let live = true; api('/browser/info', {}).then(value => { if (live) setInfo(value); }).catch(() => { if (live) setInfo({ error: true }); }); return () => { live = false; }; }, []);
  useEffect(() => { const next = tab.url.split('#')[1]; if (sections.some(item => item.id === next)) { setSection(next); setQuery(''); } }, [tab.url]);
  useEffect(() => {
    let live = true;
    api('/browser/preferences').then(result => { if (live) { setHome(result.browser_home_url); setSavedHome(result.browser_home_url); } }).catch(error => { if (live) setError(error.message); }).finally(() => { if (live) setLoading(false); });
    return () => { live = false; };
  }, []);
  const changeSection = id => { setSection(id); setQuery(''); onSectionChange?.(id); };
  // A bare host is saved as an HTTPS address; 保存地址 waits for a changed,
  // non-empty address (UI scan 12-14: no bubble of the browser's own).
  const homeChanged = withHttps(home) !== savedHome;
  const save = async event => {
    event.preventDefault();
    if (saving || loading || !home.trim() || !homeChanged) return;
    setSaving(true); setError(''); setSaved(false);
    try { const result = await api('/browser/preferences', { browser_home_url: withHttps(home) }); setHome(result.browser_home_url); setSavedHome(result.browser_home_url); setSaved(true); onSaved(result); }
    catch (error) { setError(error.message); }
    finally { setSaving(false); }
  };
  const privateTab = tabs.find(item => item.incognito && !item.login);
  const cookieTab = cookieSession === 'private' && privateTab ? privateTab : tab;
  const visible = query.trim() ? sections.filter(item => `${item.title} ${item.search} ${tr(item.title)} ${tr(item.search)}`.toLowerCase().includes(query.trim().toLowerCase())) : sections.filter(item => item.id === section);
  return <section className="browser-settings-page" aria-label={tr("浏览器设置")}>
    <header className="browser-settings-top"><h1>{tr("设置")}</h1><label className="browser-settings-search"><Search size={16} /><input aria-label={tr("搜索浏览器设置")} placeholder={tr("搜索设置")} value={query} onChange={event => setQuery(event.target.value)} /></label></header>
    <div className="browser-settings-layout">
      <nav className="browser-settings-nav" aria-label={tr("浏览器设置分类")}>{sections.map(({ id, title, icon: Icon }) => <button key={id} aria-label={tr(title)} aria-description={id === 'general' && homeChanged ? tr("有未保存的更改") : undefined} aria-current={!query && section === id ? 'page' : undefined} onClick={() => changeSection(id)}><Icon size={17} /><span>{tr(title)}</span>{id === 'general' && homeChanged && <span className="settings-unsaved-dot" title={tr("有未保存的更改")} />}</button>)}</nav>
      <div className="browser-settings-compact-nav"><InlineSelect aria-label={tr("浏览器设置分类")} value={section} onValueChange={changeSection}>
        {sections.map(item => <option value={item.id} key={item.id}>{tr(item.title)}</option>)}
      </InlineSelect></div>
      <div className="browser-settings-content">
        {visible.length === 0 && <div className="browser-settings-no-results"><Search size={24} /><h2>{tr("没有找到相关设置")}</h2></div>}
        {visible.map(item => <section key={item.id} className="browser-settings-section" aria-label={tr(item.title)}>
          <h2>{tr(item.title)}</h2>
          {item.id === 'general' && <><form className="browser-setting-form" noValidate onSubmit={save}>
            <label className="browser-setting-field">{tr("新标签页地址")}<input type="text" inputMode="url" aria-label={tr("新标签页地址")} maxLength={8192} value={home} disabled={saving || loading} spellCheck={false} autoCapitalize="off" autoComplete="off" onChange={event => { setHome(event.target.value); setSaved(false); }} /></label>
            <div className="browser-setting-actions"><button className="primary" disabled={saving || loading || !home.trim() || !homeChanged}>{saving ? tr("正在保存…") : tr("保存地址")}</button>{saved && <span role="status">{tr("已保存")}</span>}</div>
            {error && <p className="browser-settings-error" role="alert">{localizeBackendMessage(error, tr)}</p>}
          </form></>}
          {item.id === 'appearance' && <><div className="browser-setting-row"><div><h3>{tr("标签栏布局")}</h3></div><InlineSelect aria-label={tr("标签栏布局")} value={layout} onValueChange={onLayoutChange}><option value="horizontal">{tr("横排（顶部）")}</option><option value="vertical">{tr("竖排（左侧）")}</option></InlineSelect></div></>}
          {item.id === 'privacy' && <>
            <div className="browser-setting-row"><div><h3>{tr("Cookie 与登录状态")}</h3></div><InlineSelect aria-label={tr("Cookie 浏览会话")} value={cookieSession} onValueChange={setCookieSession}><option value="normal">{tr("普通会话")}</option><option value="private" disabled={!privateTab}>{tr("无痕会话")}</option></InlineSelect></div>
            <BrowserCookies key={cookieTab.id} tab={cookieTab} onClose={() => changeSection('general')} />
            <div className="browser-settings-links"><button onClick={() => onInternal('permissions')}><ExternalLink size={15} />{tr("网站权限")}</button><button onClick={() => onInternal('clear')}><ExternalLink size={15} />{tr("清除普通会话浏览数据")}</button></div>
          </>}
          {item.id === 'extensions' && <><BrowserExtensions onInternal={onInternal} onOpenPage={onOpenPage} onConfirm={onConfirm} /></>}
          {item.id === 'about' && <><div className="browser-setting-row"><div><h3>{tr("浏览器引擎")}</h3><p>{info?.product || (info?.error ? tr("版本信息暂时不可用") : tr("正在读取版本…"))}</p></div></div></>}

        </section>)}
      </div>
    </div>
  </section>;
}
