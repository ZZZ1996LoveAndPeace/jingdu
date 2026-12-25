# 静读 (`reader-tool`)

跨平台、单二进制、自托管阅读工具（Go 1.26 + 纯 Go SQLite + 内嵌 React/TypeScript/Vite PWA）。

## 核心特性

- **P0 本地书库（含 EPUB 提前至 P0）**
  - 多目录只读递归增量扫描（TXT / EPUB），内容指纹追踪（移动/重命名不丢进度，离线盘不误删记录）
  - TXT 自动编码识别（UTF-8 / BOM / GB18030 / Big5 / UTF-16 LE/BE）、章节正则识别、字节偏移按章读取、单书编码与正则覆盖
  - EPUB 2 / EPUB 3 阅读（封面提取、NCX/NAV 目录、Zip Slip/体积防护、HTML 白名单清洗、外部追踪外链剥离、内部资源代理）
  - 阅读进度 / 书签 / 阅读设置跨端同步（语义定位器、防抖 + `sendBeacon` + IndexedDB 离线队列）
  - 书架 / 收藏 / 最近阅读、SQLite FTS5 + 中文子串搜索、书内全文搜索、自定义字体上传同步、简单阅读统计
  - PWA（Manifest + Service Worker + 章节离线缓存与自动预取）
  - 默认严格绑定 `127.0.0.1:8787`，零账号体系 / 零登录页，适配 Cloudflare Access 单门禁，内置 CSRF Origin 守卫与可选 `Cf-Access-Jwt-Assertion` RS256 验签
- **P1 书源引擎（路线 C：兼容 Legado 3.0 JSON 格式的自研规则子集）**
  - 导入/导出单源与合集 JSON，自动检测并禁用依赖 JS / WebView / 登录的书源（附带原因标记）
  - CSS（含 Legado 简写语法）、XPath、JSONPath、正则替换 `##pat##rep`、组合符 `||`/`&&`/`%%`、URL 模板（GET/POST、GBK/UTF-8 编码、翻页）
  - 聚合搜索、加入统一书架与进度模型、章节缓存、换源、替换净化规则、单源诊断自检
- **全链路防 SSRF**
  - 所有服务端出站请求强制通过 `SafeHTTPClient`：连接层 `net.Dialer.Control` 校验目标 IP（阻止回环、内网、链路本地、CGNAT、保留段及 IPv4-mapped IPv6，防御 DNS 重绑定）、重定向逐跳校验、协议与端口白名单、禁用环境变量代理、超时与响应体上限

## 快速构建与启动

```bash
# 安装前端依赖并构建
cd web && npm install && npm run build && cd ..

# 编译跨平台单二进制（CGO_ENABLED=0）
CGO_ENABLED=0 go build -o bin/reader ./cmd/reader

# 启动（默认仅绑 127.0.0.1:8787）
./bin/reader \
  --addr 127.0.0.1:8787 \
  --data ./data \
  --library /path/to/novels
```

## 环境变量

| 变量 | 说明 | 默认值 |
|---|---|---|
| `READER_ADDR` | 监听地址 | `127.0.0.1:8787` |
| `READER_DATA_DIR` | 数据目录（SQLite/封面/字体/缓存） | `./data` |
| `READER_LIBRARY_DIRS` | 书库目录列表（逗号分隔） | 空 |
| `READER_SCAN_INTERVAL_MINUTES` | 定时扫描间隔（0 为关闭） | `0` |
| `READER_CF_ACCESS_TEAM` | Cloudflare Access Team 域名（如 `myteam`） | 空（不验签） |
| `READER_CF_ACCESS_AUD` | Cloudflare Access Application AUD | 空（不验签） |
| `READER_ALLOW_NONSTD_PORTS` | 是否允许书源访问非 80/443 端口 | `false` |
| `READER_LOG_LEVEL` | 日志级别 | `info` |

## 许可证说明

本仓库不内置任何书源或书籍内容，书源规则由用户自行导入；依赖库均为宽松许可证（MIT / BSD / Apache-2.0），不含 GPL/AGPL 代码。
