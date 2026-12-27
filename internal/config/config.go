// Package config 加载并校验 ResetBell 配置。
//
// 密钥来源优先级(高→低):
//  1. 已存在的进程环境变量(shell export 或 docker env_file)
//  2. .env 文件(若存在,逐行 KEY=VALUE 注入;不覆盖已存在的环境变量)
//
// config.yaml 中的 ${VAR} 占位符在加载时从环境变量展开,避免密钥落盘。
package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config ResetBell 全局配置。
type Config struct {
	Feishu FeishuConfig `yaml:"feishu"`
	Resets ResetsConfig `yaml:"resets"`
	Store  StoreConfig  `yaml:"store"`
	Log    LogConfig    `yaml:"log"`
}

// FeishuConfig 飞书自建应用配置。
type FeishuConfig struct {
	AppID     string `yaml:"app_id"`
	AppSecret string `yaml:"app_secret"`
	ChatID    string `yaml:"chat_id"`
	DryRun    bool   `yaml:"dry_run"`
}

// ResetsConfig codex-resets.com 轮询配置。
type ResetsConfig struct {
	Claude         *bool         `yaml:"claude"`
	Antigravity    *bool         `yaml:"antigravity"`
	Enabled        bool          `yaml:"enabled"`
	BaseURL        string        `yaml:"base_url"`
	PollInterval   time.Duration `yaml:"poll_interval"`
	FirstRunNotify bool          `yaml:"first_run_notify"`
	// Events 各类重置事件推送开关（nil = 默认开启）。
	Events ResetsEventToggles `yaml:"events"`
}

// ResetsEventToggles resets 事件推送开关。
type ResetsEventToggles struct {
	ResetExecuted *bool `yaml:"reset_executed"` // 新重置已执行
	Scheduled     *bool `yaml:"scheduled"`      // 新预告 / 预告撤回
	Watch         *bool `yaml:"watch"`          // 活跃观察（出现/升级/解除）
}

// ToggleOn 开关值解析：nil 视为开启（未配置 = 默认推送）。
func ToggleOn(p *bool) bool {
	return p == nil || *p
}

// LogConfig 日志配置。
type LogConfig struct {
	Level string `yaml:"level"`
}

// StoreConfig 存储配置。
type StoreConfig struct {
	Path string `yaml:"path"`
}

// Load 从路径加载配置并填充默认值。
// 加载前先注入同目录/工作目录的 .env（不覆盖已有环境变量），
// 再把 config.yaml 里的 ${VAR} 占位符从环境变量展开。
func Load(path string) (*Config, error) {
	if err := loadDotEnv(path); err != nil {
		return nil, fmt.Errorf("加载 .env: %w", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	expanded := expandEnv(string(raw))
	cfg := &Config{}
	if err := yaml.Unmarshal([]byte(expanded), cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	applyDefaults(cfg)
	if err := validate(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// envVarRe 匹配 ${VAR} 占位符。
var envVarRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expandEnv 展开 ${VAR} 占位符；未设置的变量展开为空串。
func expandEnv(s string) string {
	return envVarRe.ReplaceAllStringFunc(s, func(m string) string {
		name := m[2 : len(m)-1]
		return os.Getenv(name)
	})
}

// loadDotEnv 按候选路径找 .env 并注入环境变量（不覆盖已存在的变量）。
// 候选顺序：config.yaml 同目录、可执行文件同目录、工作目录。
// 文件不存在视为正常（可选文件），返回 nil。
func loadDotEnv(configPath string) error {
	candidates := []string{".env"}
	if configPath != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(configPath), ".env"))
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), ".env"))
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if err := injectDotEnv(p); err != nil {
			return err
		}
		return nil
	}
	return nil
}

// injectDotEnv 解析 KEY=VALUE 行注入环境变量（跳过注释/空行/已存在变量）。
func injectDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		// 去掉成对引号
		if len(val) >= 2 && (val[0] == '"' && val[len(val)-1] == '"' || val[0] == '\'' && val[len(val)-1] == '\'') {
			val = val[1 : len(val)-1]
		}
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
	return sc.Err()
}

func applyDefaults(cfg *Config) {
	if cfg.Resets.BaseURL == "" {
		cfg.Resets.BaseURL = "https://codex-resets.com"
	}
	if cfg.Resets.PollInterval <= 0 {
		cfg.Resets.PollInterval = 30 * time.Second
	}
	if cfg.Log.Level == "" {
		cfg.Log.Level = "info"
	}
	if cfg.Store.Path == "" {
		cfg.Store.Path = "tibocheck.db"
	}
}

func validate(cfg *Config) error {
	if cfg.Resets.Enabled && !cfg.Feishu.DryRun {
		if cfg.Feishu.AppID == "" || cfg.Feishu.AppSecret == "" {
			return fmt.Errorf("feishu.app_id / feishu.app_secret 未配置（或在 dry_run 模式下运行）")
		}
		// chat_id 不再必填：留空时进入绑定模式（在群里发消息自动绑定）
	}
	return nil
}
