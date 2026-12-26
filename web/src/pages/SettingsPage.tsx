import { useEffect, useState } from 'react';
import { ChevronDown, ChevronUp, Download, FolderPlus, Play, RefreshCw, Search, Trash2, Upload } from 'lucide-react';
import { api, apiUrl, formatDuration } from '../lib/api';
import type {
  BookSourceRecord,
  CustomFont,
  DiagnosticStep,
  LibraryRoot,
  PurifyRule,
  ReadingStatsResponse,
} from '../lib/types';

interface Props {
  fonts: CustomFont[];
  onFontsChanged: () => void;
  toast: (msg: string) => void;
}

type TabKey = 'libraries' | 'sources' | 'purify' | 'fonts' | 'stats';

const REASON_LABELS: Record<string, string> = {
  contains_js: '含脚本',
  requires_webview: '需网页验证',
  requires_login: '需登录',
  non_text_source: '非文字源',
  unsupported_java_pkg: '脚本不兼容',
};

function formatCheckStatus(status: string): string {
  if (status === 'ok') return '测试正常';
  if (status.startsWith('fail:')) return '测试未通过';
  return status;
}

export function SettingsPage({ fonts, onFontsChanged, toast }: Props) {
  const [tab, setTab] = useState<TabKey>('libraries');

  const [libs, setLibs] = useState<LibraryRoot[]>([]);
  const [newLibName, setNewLibName] = useState('');
  const [newLibPath, setNewLibPath] = useState('');

  const [sources, setSources] = useState<BookSourceRecord[]>([]);
  const [srcFilter, setSrcFilter] = useState<'all' | 'supported' | 'unsupported' | 'failed'>('all');
  const [srcQuery, setSrcQuery] = useState('');
  const [showImportPanel, setShowImportPanel] = useState(false);
  const [importJSON, setImportJSON] = useState('');
  const [importURL, setImportURL] = useState('');
  const [diagMap, setDiagMap] = useState<Record<number, DiagnosticStep[]>>({});
  const [testingId, setTestingId] = useState<number | null>(null);

  const [rules, setRules] = useState<PurifyRule[]>([]);
  const [rName, setRName] = useState('');
  const [rPat, setRPat] = useState('');
  const [rRep, setRRep] = useState('');
  const [rRegex, setRRegex] = useState(true);

  const [fontName, setFontName] = useState('');
  const [stats, setStats] = useState<ReadingStatsResponse | null>(null);

  const loadAll = async () => {
    try {
      const [libRes, srcRes, ruleRes, stRes] = await Promise.all([
        api.listLibraries(),
        api.listSources(),
        api.listPurifyRules(),
        api.getStats(),
      ]);
      setLibs(libRes.libraries || []);
      const srcList = srcRes.sources || [];
      setSources(srcList);
      if (srcList.length === 0) setShowImportPanel(true);
      setRules(ruleRes.rules || []);
      setStats(stRes);
    } catch (e: any) {
      toast(e.message);
    }
  };

  useEffect(() => {
    loadAll();
  }, []);

  const addLib = async () => {
    if (!newLibPath.trim()) return;
    try {
      await api.addLibrary(newLibName.trim(), newLibPath.trim());
      setNewLibName('');
      setNewLibPath('');
      await api.triggerScan();
      toast('目录已添加，正在扫描书库');
      loadAll();
    } catch (e: any) {
      toast(e.message);
    }
  };

  const handleImportJSON = async () => {
    if (!importJSON.trim()) return;
    try {
      const r = await api.importSourcesJSON(importJSON);
      toast(`导入完成：共 ${r.total_parsed} 个，新增 ${r.added}，更新 ${r.updated}，已停用不可用源 ${r.unsupported}`);
      setImportJSON('');
      loadAll();
    } catch (e: any) {
      toast(e.message);
    }
  };

  const handleImportURL = async () => {
    if (!importURL.trim()) return;
    try {
      const r = await api.importSourcesURL(importURL.trim());
      toast(`导入完成：新增 ${r.added}，更新 ${r.updated}，不可用 ${r.unsupported}`);
      setImportURL('');
      loadAll();
    } catch (e: any) {
      toast(e.message);
    }
  };

  const handleImportFile = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    try {
      const r = await api.importSourcesFile(file);
      toast(`导入完成：新增 ${r.added}，更新 ${r.updated}，不可用 ${r.unsupported}`);
      loadAll();
    } catch (err: any) {
      toast(err.message);
    } finally {
      e.target.value = '';
    }
  };

  const runTest = async (id: number) => {
    setTestingId(id);
    try {
      const res = await api.testSource(id);
      setDiagMap((m) => ({ ...m, [id]: res.steps }));
      toast(res.status === 'ok' ? '书源测试通过' : '书源测试未通过');
      loadAll();
    } catch (e: any) {
      toast(e.message);
    } finally {
      setTestingId(null);
    }
  };

  const addPurify = async () => {
    if (!rPat.trim()) return;
    try {
      await api.addPurifyRule({
        name: rName.trim() || rPat.trim(),
        group_name: '',
        pattern: rPat,
        replacement: rRep,
        is_regex: rRegex,
        scope_title: false,
        scope_content: true,
        enabled: true,
        order_idx: 0,
      });
      setRName('');
      setRPat('');
      setRRep('');
      toast('已添加净化规则');
      loadAll();
    } catch (e: any) {
      toast(e.message);
    }
  };

  const handleUploadFont = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    try {
      await api.uploadFont(file, fontName.trim() || undefined);
      setFontName('');
      onFontsChanged();
      toast('自定义字体已上传并同步');
    } catch (err: any) {
      toast(err.message);
    } finally {
      e.target.value = '';
    }
  };

  const disableFailedSources = async () => {
    const failing = sources.filter((s) => s.enabled && s.last_check_status?.startsWith('fail:'));
    if (failing.length === 0) {
      toast('当前没有已启用的异常书源');
      return;
    }
    try {
      await Promise.all(failing.map((s) => api.patchSource(s.id, { enabled: false })));
      toast(`已停用 ${failing.length} 个异常书源`);
      loadAll();
    } catch (e: any) {
      toast(e.message || '批量停用失败');
    }
  };

  const failedCount = sources.filter((s) => s.last_check_status?.startsWith('fail:')).length;
  const enabledFailedCount = sources.filter((s) => s.enabled && s.last_check_status?.startsWith('fail:')).length;

  const filteredSources = sources.filter((s) => {
    if (srcFilter === 'supported' && !s.supported) return false;
    if (srcFilter === 'unsupported' && s.supported) return false;
    if (srcFilter === 'failed' && !s.last_check_status?.startsWith('fail:')) return false;
    const q = srcQuery.trim().toLowerCase();
    if (q) {
      return (s.name || '').toLowerCase().includes(q) || (s.source_url || '').toLowerCase().includes(q);
    }
    return true;
  });

  const maxDaySec = Math.max(60, ...(stats?.days || []).map((d) => d.seconds));

  return (
    <div>
      <div className="page-head">
        <div className="page-title-group">
          <h1 className="page-title">设置</h1>
          <span className="page-count">书库 · 书源 · 字体 · 统计</span>
        </div>
      </div>

      <div className="underline-tabs">
        {([
          ['libraries', '本地书库'],
          ['sources', `书源 (${sources.length})`],
          ['purify', '净化规则'],
          ['fonts', '自定义字体'],
          ['stats', '阅读统计'],
        ] as [TabKey, string][]).map(([k, label]) => (
          <button key={k} className={`tab-item ${tab === k ? 'active' : ''}`} onClick={() => setTab(k)}>
            {label}
          </button>
        ))}
      </div>

      {tab === 'libraries' && (
        <div>
          <div className="panel-boxed">
            <div className="form-grid-lib">
              <input className="input" placeholder="别名（可选）" value={newLibName} onChange={(e) => setNewLibName(e.target.value)} />
              <input className="input" placeholder="目录路径，如 /vol1/1000/小说" value={newLibPath} onChange={(e) => setNewLibPath(e.target.value)} />
              <button className="btn btn-primary" onClick={addLib}><FolderPlus size={14} /> 添加</button>
            </div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginTop: 12, flexWrap: 'wrap', gap: 8 }}>
              <span style={{ fontSize: 12.5, color: 'var(--ink-3)' }}>严格只读扫描，不会修改或删除原始书文件。</span>
              <button className="btn btn-sm" onClick={() => api.triggerScan().then(() => toast('正在扫描书库'))}>
                <RefreshCw size={13} /> 立即扫描
              </button>
            </div>
          </div>

          {libs.length === 0 ? (
            <div className="empty-state">尚未配置本地书库目录</div>
          ) : (
            <div className="ed-list">
              {libs.map((l) => (
                <div key={l.id} className="ed-row ed-row-plain">
                  <div>
                    <div className="ed-row-title">{l.name}</div>
                    <div className="ed-row-meta mono">{l.path}</div>
                  </div>
                  <button className="btn btn-quiet btn-sm" style={{ color: 'var(--danger)' }} onClick={() => api.deleteLibrary(l.id).then(loadAll)}>
                    <Trash2 size={14} strokeWidth={1.6} />
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'sources' && (
        <div>
          <div className="panel-boxed">
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
              <button
                type="button"
                className="btn btn-quiet btn-sm"
                style={{ padding: '2px 0', fontFamily: 'var(--font-display)', fontSize: 16, fontWeight: 600 }}
                onClick={() => setShowImportPanel((v) => !v)}
              >
                导入书源
                {showImportPanel ? <ChevronUp size={15} /> : <ChevronDown size={15} />}
              </button>
              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <button
                  className="btn btn-sm"
                  onClick={() =>
                    api.reanalyzeSources().then((r) => {
                      toast(`已检测 ${r.total} 个书源，可用 ${r.supported} 个（新增可用 ${r.unlocked} 个）`);
                      loadAll();
                    }).catch((e) => toast(e.message))
                  }
                >
                  <RefreshCw size={13} /> 重新检测
                </button>
                <button
                  className="btn btn-sm"
                  onClick={() =>
                    api.enableSupportedSources().then((r) => {
                      toast(`已启用 ${r.enabled} 个可用书源`);
                      loadAll();
                    }).catch((e) => toast(e.message))
                  }
                >
                  启用可用源
                </button>
                {enabledFailedCount > 0 && (
                  <button className="btn btn-sm btn-danger" onClick={disableFailedSources}>
                    停用异常源 ({enabledFailedCount})
                  </button>
                )}
              </div>
            </div>

            {showImportPanel && (
              <div style={{ marginTop: 14 }}>
                <div style={{ display: 'flex', gap: 8, marginBottom: 10, flexWrap: 'wrap' }}>
                  <input className="input" style={{ flex: 1, minWidth: 200 }} placeholder="书源订阅链接（仅支持公网 HTTPS）" value={importURL} onChange={(e) => setImportURL(e.target.value)} />
                  <button className="btn btn-sm" onClick={handleImportURL}>链接导入</button>
                  <label className="btn btn-sm">
                    <Upload size={13} /> 选择文件
                    <input type="file" accept=".json,application/json" hidden onChange={handleImportFile} />
                  </label>
                  <a className="btn btn-sm" href={apiUrl('/api/sources/export')} download="book-sources.json">
                    <Download size={13} /> 导出
                  </a>
                </div>
                <textarea className="textarea mono" rows={4} style={{ fontSize: 12 }} placeholder="粘贴书源配置（支持单条或合集，兼容 Legado 格式）…" value={importJSON} onChange={(e) => setImportJSON(e.target.value)} />
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginTop: 10, flexWrap: 'wrap', gap: 8 }}>
                  <span style={{ fontSize: 12, color: 'var(--ink-3)' }}>需要登录、网页验证或脚本不兼容的书源会自动停用。</span>
                  <button className="btn btn-primary btn-sm" onClick={handleImportJSON}>粘贴导入</button>
                </div>
              </div>
            )}
          </div>

          <div className="toolbar" style={{ marginBottom: 14 }}>
            <div className="search-underline">
              <Search size={14} strokeWidth={1.6} color="var(--ink-3)" />
              <input value={srcQuery} onChange={(e) => setSrcQuery(e.target.value)} placeholder="筛选书源名称或网址" />
            </div>
          </div>

          <div className="underline-tabs">
            <button className={`tab-item ${srcFilter === 'all' ? 'active' : ''}`} onClick={() => setSrcFilter('all')}>全部 ({sources.length})</button>
            <button className={`tab-item ${srcFilter === 'supported' ? 'active' : ''}`} onClick={() => setSrcFilter('supported')}>可用 ({sources.filter((s) => s.supported).length})</button>
            <button className={`tab-item ${srcFilter === 'failed' ? 'active' : ''}`} onClick={() => setSrcFilter('failed')}>异常 ({failedCount})</button>
            <button className={`tab-item ${srcFilter === 'unsupported' ? 'active' : ''}`} onClick={() => setSrcFilter('unsupported')}>不可用 ({sources.filter((s) => !s.supported).length})</button>
          </div>

          {filteredSources.length === 0 ? (
            <div className="empty-state">暂无书源</div>
          ) : (
            <div className="ed-list">
              {filteredSources.map((s) => (
                <div key={s.id} style={{ padding: '14px 4px', borderBottom: '1px solid var(--rule)' }}>
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
                    <div style={{ minWidth: 0 }}>
                      <div className="meta-inline">
                        <span className="ed-row-title">{s.name}</span>
                        {s.supported ? (
                          <span className="status-dot ok">可用</span>
                        ) : (
                          s.unsupported_reasons.map((r) => (
                            <span key={r} className="status-dot warn">{REASON_LABELS[r] || r}</span>
                          ))
                        )}
                        {s.last_check_status && (
                          <span className={`status-dot ${s.last_check_status === 'ok' ? 'ok' : 'fail'}`}>
                            {formatCheckStatus(s.last_check_status)}
                          </span>
                        )}
                      </div>
                      <div className="ed-row-meta mono">{s.source_url}</div>
                    </div>
                    <div style={{ display: 'flex', gap: 10, alignItems: 'center' }}>
                      <label style={{ fontSize: 12.5, color: 'var(--ink-2)', display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                        <input
                          type="checkbox"
                          checked={s.enabled}
                          disabled={!s.supported}
                          onChange={(e) => api.patchSource(s.id, { enabled: e.target.checked }).then(loadAll).catch((err) => toast(err.message))}
                        />
                        启用
                      </label>
                      {s.supported && (
                        <button className="btn btn-sm" disabled={testingId === s.id} onClick={() => runTest(s.id)}>
                          <Play size={12} /> {testingId === s.id ? '测试中' : '测试'}
                        </button>
                      )}
                      <button className="btn btn-quiet btn-sm" style={{ color: 'var(--danger)' }} onClick={() => api.deleteSource(s.id).then(loadAll)}>
                        <Trash2 size={14} strokeWidth={1.6} />
                      </button>
                    </div>
                  </div>
                  {diagMap[s.id] && (
                    <div className="diag-log">
                      {diagMap[s.id].map((st, idx) => (
                        <div key={idx} style={{ color: st.ok ? 'var(--ok)' : 'var(--danger)' }}>
                          [{st.ok ? '通过' : '失败'}] {st.step} ({st.duration_ms}ms): {st.summary || st.error}
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'purify' && (
        <div>
          <div className="panel-boxed">
            <div className="form-grid-purify">
              <input className="input" placeholder="规则名" value={rName} onChange={(e) => setRName(e.target.value)} />
              <input className="input" placeholder="匹配文本或正则" value={rPat} onChange={(e) => setRPat(e.target.value)} />
              <input className="input" placeholder="替换为（留空删除）" value={rRep} onChange={(e) => setRRep(e.target.value)} />
              <button className="btn btn-primary" onClick={addPurify}>添加</button>
            </div>
            <label style={{ fontSize: 12.5, color: 'var(--ink-2)', display: 'inline-flex', alignItems: 'center', gap: 5, marginTop: 10 }}>
              <input type="checkbox" checked={rRegex} onChange={(e) => setRRegex(e.target.checked)} />
              启用正则表达式
            </label>
          </div>
          {rules.length === 0 ? (
            <div className="empty-state">暂无净化规则</div>
          ) : (
            <div className="ed-list">
              {rules.map((r) => (
                <div key={r.id} className="ed-row ed-row-plain">
                  <div>
                    <div className="meta-inline">
                      <span className="ed-row-title">{r.name}</span>
                      {r.is_regex && <span className="tag">正则</span>}
                    </div>
                    <div className="ed-row-meta mono">{r.pattern} → {r.replacement || '（删除）'}</div>
                  </div>
                  <div style={{ display: 'flex', gap: 10, alignItems: 'center' }}>
                    <input
                      type="checkbox"
                      checked={r.enabled}
                      onChange={(e) => api.updatePurifyRule({ ...r, enabled: e.target.checked }).then(loadAll)}
                    />
                    <button className="btn btn-quiet btn-sm" style={{ color: 'var(--danger)' }} onClick={() => api.deletePurifyRule(r.id).then(loadAll)}>
                      <Trash2 size={14} strokeWidth={1.6} />
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'fonts' && (
        <div>
          <div className="panel-boxed" style={{ display: 'flex', gap: 10, flexWrap: 'wrap', alignItems: 'center' }}>
            <input className="input" style={{ maxWidth: 240 }} placeholder="字体显示名（可选）" value={fontName} onChange={(e) => setFontName(e.target.value)} />
            <label className="btn btn-primary btn-sm">
              <Upload size={13} /> 上传字体
              <input type="file" accept=".woff2,.woff,.ttf,.otf" hidden onChange={handleUploadFont} />
            </label>
            <span style={{ fontSize: 12, color: 'var(--ink-3)' }}>支持 woff2 / ttf / otf，上传后多端自动同步。</span>
          </div>
          {fonts.length === 0 ? (
            <div className="empty-state">暂无自定义字体</div>
          ) : (
            <div className="ed-list">
              {fonts.map((f) => (
                <div key={f.id} className="ed-row ed-row-plain">
                  <div>
                    <div style={{ fontFamily: `"${f.family}", var(--font-display)`, fontSize: 18 }}>
                      {f.name} — 山重水复疑无路，柳暗花明又一村。
                    </div>
                    <div className="ed-row-meta mono">{f.format.toUpperCase()} · {(f.file_size / 1024 / 1024).toFixed(2)} MB</div>
                  </div>
                  <button
                    className="btn btn-quiet btn-sm"
                    style={{ color: 'var(--danger)' }}
                    onClick={() => api.deleteFont(f.id).then(() => { onFontsChanged(); toast('已删除字体'); })}
                  >
                    <Trash2 size={14} strokeWidth={1.6} />
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'stats' && (
        <div>
          <div className="stat-grid">
            <div className="stat-cell">
              <div className="stat-label">今日阅读</div>
              <div className="stat-val">{formatDuration(stats?.today_seconds || 0)}</div>
            </div>
            <div className="stat-cell">
              <div className="stat-label">近 7 日</div>
              <div className="stat-val">{formatDuration(stats?.week_seconds || 0)}</div>
            </div>
            <div className="stat-cell">
              <div className="stat-label">累计时长</div>
              <div className="stat-val">{formatDuration(stats?.total_seconds || 0)}</div>
            </div>
          </div>
          <div className="shelf-section-label">近期趋势</div>
          {!stats || stats.days.length === 0 ? (
            <div className="empty-state">开始阅读后自动记录每日时长</div>
          ) : (
            <div className="bar-chart">
              {[...stats.days].reverse().slice(-14).map((d) => (
                <div key={d.day} className="bar-col" title={`${d.day}: ${formatDuration(d.seconds)}`}>
                  <div className="bar-fill" style={{ height: `${Math.max(3, (d.seconds / maxDaySec) * 90)}px` }} />
                  <span className="mono" style={{ fontSize: 10, color: 'var(--ink-3)' }}>{d.day.slice(5)}</span>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
