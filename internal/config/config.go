package config

import (
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds runtime configuration for reader-tool.
type Config struct {
	Addr                  string   `json:"addr"`
	DataDir               string   `json:"data_dir"`
	LibraryDirs           []string `json:"library_dirs"`
	SharePaths            []string `json:"share_paths"`
	SocketPath            string   `json:"socket_path"`
	GatewayPrefix         string   `json:"gateway_prefix"`
	ScanIntervalMinutes   int      `json:"scan_interval_minutes"`
	CFAccessTeam          string   `json:"cf_access_team"`
	CFAccessAud           string   `json:"cf_access_aud"`
	AllowNonStandardPorts bool     `json:"allow_non_standard_ports"`
	MaxHTMLBytes          int64    `json:"max_html_bytes"`
	MaxImageBytes         int64    `json:"max_image_bytes"`
	LogLevel              string   `json:"log_level"`
}

// Default returns a safe default configuration bound strictly to loopback.
func Default() Config {
	return Config{
		Addr:                  "127.0.0.1:8787",
		DataDir:               "./data",
		LibraryDirs:           []string{},
		SharePaths:            []string{},
		GatewayPrefix:         "/app/jingdu",
		ScanIntervalMinutes:   0,
		AllowNonStandardPorts: false,
		MaxHTMLBytes:          5 << 20,  // 5 MiB
		MaxImageBytes:         10 << 20, // 10 MiB
		LogLevel:              "info",
	}
}

type stringListFlag []string

func (s *stringListFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringListFlag) Set(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	*s = append(*s, v)
	return nil
}

// Load merges configuration in order: defaults -> JSON config file -> env vars -> CLI flags.
func Load(args []string) (Config, error) {
	cfg := Default()

	fs := flag.NewFlagSet("reader", flag.ContinueOnError)
	var (
		configPath    string
		addr          string
		dataDir       string
		socketPath    string
		gatewayPrefix string
		libs          stringListFlag
		scanInterval  int
		cfTeam        string
		cfAud         string
		allowPorts    bool
		logLevel      string
	)
	fs.StringVar(&configPath, "config", "", "path to JSON config file")
	fs.StringVar(&addr, "addr", "", "HTTP listen address (default 127.0.0.1:8787, 'off' disables TCP)")
	fs.StringVar(&dataDir, "data", "", "data directory path (default ./data)")
	fs.StringVar(&socketPath, "socket", "", "Unix socket path for fnOS unified gateway")
	fs.StringVar(&gatewayPrefix, "gateway-prefix", "", "gateway URL prefix (default /app/jingdu)")
	fs.Var(&libs, "library", "local library directory path (repeatable)")
	fs.IntVar(&scanInterval, "scan-interval", -1, "periodic scan interval in minutes (0 disables)")
	fs.StringVar(&cfTeam, "cf-access-team", "", "Cloudflare Access team domain")
	fs.StringVar(&cfAud, "cf-access-aud", "", "Cloudflare Access application AUD")
	fs.BoolVar(&allowPorts, "allow-nonstd-ports", false, "allow book sources to access non-80/443 ports")
	fs.StringVar(&logLevel, "log-level", "", "log level (debug|info|warn|error)")

	if err := fs.Parse(args); err != nil {
		return cfg, err
	}

	// Track which flags were explicitly set.
	setFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})

	// 1. Optional JSON config file.
	if configPath == "" {
		configPath = strings.TrimSpace(os.Getenv("READER_CONFIG"))
	}
	if configPath != "" {
		raw, err := os.ReadFile(configPath)
		if err != nil {
			return cfg, fmt.Errorf("read config file %q: %w", configPath, err)
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return cfg, fmt.Errorf("parse config file %q: %w", configPath, err)
		}
	}

	// 2. Environment variables.
	if v := strings.TrimSpace(os.Getenv("READER_ADDR")); v != "" {
		cfg.Addr = v
	}
	if v := strings.TrimSpace(os.Getenv("READER_DATA_DIR")); v != "" {
		cfg.DataDir = v
	}
	if v := strings.TrimSpace(os.Getenv("READER_LIBRARY_DIRS")); v != "" {
		parts := strings.Split(v, ",")
		cfg.LibraryDirs = cfg.LibraryDirs[:0]
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				cfg.LibraryDirs = append(cfg.LibraryDirs, p)
			}
		}
	}
	if v := strings.TrimSpace(os.Getenv("READER_SHARE_PATHS")); v != "" {
		parts := strings.Split(v, string(os.PathListSeparator))
		cfg.SharePaths = cfg.SharePaths[:0]
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				cfg.SharePaths = append(cfg.SharePaths, p)
			}
		}
	}
	if v := strings.TrimSpace(os.Getenv("READER_SOCKET")); v != "" {
		cfg.SocketPath = v
	}
	if v := strings.TrimSpace(os.Getenv("READER_GATEWAY_PREFIX")); v != "" {
		cfg.GatewayPrefix = v
	}
	if v := strings.TrimSpace(os.Getenv("READER_SCAN_INTERVAL_MINUTES")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return cfg, fmt.Errorf("invalid READER_SCAN_INTERVAL_MINUTES %q", v)
		}
		cfg.ScanIntervalMinutes = n
	}
	if v := strings.TrimSpace(os.Getenv("READER_CF_ACCESS_TEAM")); v != "" {
		cfg.CFAccessTeam = v
	}
	if v := strings.TrimSpace(os.Getenv("READER_CF_ACCESS_AUD")); v != "" {
		cfg.CFAccessAud = v
	}
	if v := strings.TrimSpace(os.Getenv("READER_ALLOW_NONSTD_PORTS")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("invalid READER_ALLOW_NONSTD_PORTS %q", v)
		}
		cfg.AllowNonStandardPorts = b
	}
	if v := strings.TrimSpace(os.Getenv("READER_LOG_LEVEL")); v != "" {
		cfg.LogLevel = v
	}

	// 3. CLI flags override env/file.
	if setFlags["addr"] {
		cfg.Addr = addr
	}
	if setFlags["data"] {
		cfg.DataDir = dataDir
	}
	if setFlags["socket"] {
		cfg.SocketPath = socketPath
	}
	if setFlags["gateway-prefix"] {
		cfg.GatewayPrefix = gatewayPrefix
	}
	if setFlags["library"] {
		cfg.LibraryDirs = append([]string(nil), libs...)
	}
	if setFlags["scan-interval"] && scanInterval >= 0 {
		cfg.ScanIntervalMinutes = scanInterval
	}
	if setFlags["cf-access-team"] {
		cfg.CFAccessTeam = cfTeam
	}
	if setFlags["cf-access-aud"] {
		cfg.CFAccessAud = cfAud
	}
	if setFlags["allow-nonstd-ports"] {
		cfg.AllowNonStandardPorts = allowPorts
	}
	if setFlags["log-level"] {
		cfg.LogLevel = logLevel
	}

	// Normalize paths & bounds.
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:8787"
	}
	cfg.GatewayPrefix = NormalizeGatewayPrefix(cfg.GatewayPrefix)
	if cfg.DataDir == "" {
		cfg.DataDir = "./data"
	}
	if abs, err := filepath.Abs(cfg.DataDir); err == nil {
		cfg.DataDir = abs
	}
	if cfg.MaxHTMLBytes <= 0 {
		cfg.MaxHTMLBytes = 5 << 20
	}
	if cfg.MaxImageBytes <= 0 {
		cfg.MaxImageBytes = 10 << 20
	}
	if cfg.ScanIntervalMinutes < 0 {
		cfg.ScanIntervalMinutes = 0
	}

	dedup := make([]string, 0, len(cfg.LibraryDirs))
	seen := make(map[string]struct{}, len(cfg.LibraryDirs))
	for _, d := range cfg.LibraryDirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if abs, err := filepath.Abs(d); err == nil {
			d = abs
		}
		if _, ok := seen[d]; ok {
			continue
		}
		seen[d] = struct{}{}
		dedup = append(dedup, d)
	}
	cfg.LibraryDirs = dedup

	// Normalize SharePaths.
	dedupShares := make([]string, 0, len(cfg.SharePaths))
	seenShares := make(map[string]struct{}, len(cfg.SharePaths))
	for _, d := range cfg.SharePaths {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if abs, err := filepath.Abs(d); err == nil {
			d = abs
		}
		if _, ok := seenShares[d]; ok {
			continue
		}
		seenShares[d] = struct{}{}
		dedupShares = append(dedupShares, d)
	}
	cfg.SharePaths = dedupShares

	// Validate CF Access config consistency.
	if (cfg.CFAccessTeam != "") != (cfg.CFAccessAud != "") {
		return cfg, fmt.Errorf("both cf_access_team and cf_access_aud must be set together")
	}

	return cfg, nil
}

// IsLoopbackAddr reports whether addr listens strictly on a loopback host.
func IsLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return ip.Unmap().IsLoopback()
}

// NormalizeGatewayPrefix ensures a leading slash and no trailing slash (or "" if empty).
func NormalizeGatewayPrefix(p string) string {
	t := strings.Trim(strings.TrimSpace(p), "/")
	if t == "" {
		return ""
	}
	return "/" + t
}

// WarnIfNonLoopback emits a security warning when binding outside loopback.
func (c Config) WarnIfNonLoopback(logger *slog.Logger) {
	if logger == nil {
		return
	}
	if strings.EqualFold(c.Addr, "off") {
		return
	}
	if !IsLoopbackAddr(c.Addr) {
		logger.Warn("listening on non-loopback address without built-in login; ensure external access control protects this port",
			"addr", c.Addr)
	}
}

// ParseLogLevel converts a level string into slog.Level.
func ParseLogLevel(level string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
