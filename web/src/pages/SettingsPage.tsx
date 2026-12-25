import { useEffect, useState } from 'react';
import { Download, FolderPlus, Play, RefreshCw, Trash2, Upload } from 'lucide-react';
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
  contains_js: '含 JS',
  requires_webview: '需 WebView/人机',
  requires_login: '需登录',
  non_text_source: '非文本源',
  unsupported_java_pkg: '含 Java 反射',
};

export function SettingsPage({ fonts, onFontsChanged, toast }: Props) {
  const [tab, setTab] = useState<TabKey>('libraries');

  const [libs, setLibs] = useState<LibraryRoot[]>([]);
  const [newLibName, setNewLibName] = useState('');
  const [newLibPath, setNewLibPath] = useState('');

  const [sources, setSources] = useState<BookSourceRecord[]>([]);
  const [srcFilter, setSrcFilter] = useState<'all' | 'supported' | 'unsupported'>('all');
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
      setSources(srcRes.sources || []);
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
      toast('目录已添加并触发增量扫描');
      loadAll();
    } catch (e: any) {
      toast(e.message);
    }
  };

  const handleImportJSON = async () => {
    if (!importJSON.trim()) return;
    try {
      const r = await api.importSourcesJSON(importJSON);
      toast(`导入完成：共 ${r.total_parsed} 个，新增 ${r.added}，更新 ${r.updated}，禁用不支持 ${r.unsupported}`);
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
      toast(`远程导入完成：新增 ${r.added}，更新 ${r.updated}，不支持 ${r.unsupported}`);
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
      toast(`文件导入完成：新增 ${r.added}，更新 ${r.updated}，不支持 ${r.unsupported}`);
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
      toast(res.status === 'ok' ? '书源全链路检测通过' : `检测未通过：${res.status}`);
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

  const filteredSources = sources.filter((s) => {
    if (srcFilter === 'supported') return s.supported;
    if (srcFilter === 'unsupported') return !s.supported;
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
              <input className="input" placeholder="NAS 目录绝对路径，如 /vol1/1000/小说" value={newLibPath} onChange={(e) => setNewLibPath(e.target.value)} />
              <button className="btn btn-primary" onClick={addLib}><FolderPlus size={14} /> 添加</button>
            </div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginTop: 12, flexWrap: 'wrap', gap: 8 }}>
              <span style={{ fontSize: 12.5, color: 'var(--ink-3)' }}>严格只读扫描，不会修改或删除原始书文件。</span>
              <button className="btn btn-sm" onClick={() => api.triggerScan().then(() => toast('已启动增量扫描'))}>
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
            <div style={{ fontFamily: 'var(--font-display)', fontSize: 16, fontWeight: 600, marginBottom: 12 }}>
              导入 Legado 3.0 书源 JSON
            </div>
            <div style={{ display: 'flex', gap: 8, marginBottom: 10, flexWrap: 'wrap' }}>
              <input className="input" style={{ flex: 1, minWidth: 220 }} placeholder="远程 HTTPS URL（强制防 SSRF 校验）" value={importURL} onChange={(e) => setImportURL(e.target.value)} />
              <button className="btn btn-sm" onClick={handleImportURL}>URL 导入</button>
              <label className="btn btn-sm">
                <Upload size={13} /> 选择 JSON
                <input type="file" accept=".json,application/json" hidden onChange={handleImportFile} />
              </label>
              <a className="btn btn-sm" href={apiUrl('/api/sources/export')} download="book-sources.json">
                <Download size={13} /> 导出
              </a>
              <button
                className="btn btn-sm"
                onClick={() =>
                  api.reanalyzeSources().then((r) => {
                    toast(`已重检 ${r.total} 个书源，兼容 ${r.supported} 个（新解锁 ${r.unlocked} 个）`);
                    loadAll();
                  }).catch((e) => toast(e.message))
                }
              >
                <RefreshCw size={13} /> 重检兼容
              </button>
              <button
                className="btn btn-sm"
                onClick={() =>
                  api.enableSupportedSources().then((r) => {
                    toast(`已启用 ${r.enabled} 个兼容书源`);
                    loadAll();
                  }).catch((e) => toast(e.message))
                }
              >
                启用全部兼容源
              </button>
            </div>
            <textarea className="textarea mono" rows={4} style={{ fontSize: 12 }} placeholder="粘贴单源对象或合集数组 JSON…" value={importJSON} onChange={(e) => setImportJSON(e.target.value)} />
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginTop: 10, flexWrap: 'wrap', gap: 8 }}>
              <span style={{ fontSize: 12, color: 'var(--ink-3)' }}>支持沙箱 JS 书源（含超时与防 SSRF 隔离）；需登录 / WebView 人机验证 / Java 反射的源会自动禁用。</span>
              <button className="btn btn-primary btn-sm" onClick={handleImportJSON}>粘贴导入</button>
            </div>
          </div>

          <div className="underline-tabs">
            <button className={`tab-item ${srcFilter === 'all' ? 'active' : ''}`} onClick={() => setSrcFilter('all')}>全部 ({sources.length})</button>
            <button className={`tab-item ${srcFilter === 'supported' ? 'active' : ''}`} onClick={() => setSrcFilter('supported')}>兼容 ({sources.filter((s) => s.supported).length})</button>
            <button className={`tab-item ${srcFilter === 'unsupported' ? 'active' : ''}`} onClick={() => setSrcFilter('unsupported')}>不支持 ({sources.filter((s) => !s.supported).length})</button>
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
                          <span className="status-dot ok">兼容</span>
                        ) : (
                          s.unsupported_reasons.map((r) => (
                            <span key={r} className="status-dot warn">{REASON_LABELS[r] || r}</span>
                          ))
                        )}
                        {s.last_check_status && (
                          <span className={`status-dot ${s.last_check_status === 'ok' ? 'ok' : 'fail'}`}>
                            {s.last_check_status}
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
                          <Play size={12} /> {testingId === s.id ? '检测中' : '自检'}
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
                          [{st.ok ? 'OK' : 'FAIL'}] {st.step} ({st.duration_ms}ms): {st.summary || st.error}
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
                      {r.is_regex && <span className="tag">REGEX</span>}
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
              <Upload size={13} /> 上传字体 (.woff2 / .ttf / .otf)
              <input type="file" accept=".woff2,.woff,.ttf,.otf" hidden onChange={handleUploadFont} />
            </label>
            <span style={{ fontSize: 12, color: 'var(--ink-3)' }}>上传后存本机，多端自动同步加载。</span>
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
