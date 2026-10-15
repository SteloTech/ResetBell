// Package config 加载并校验 TiboCheck 配置。
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Config TiboCheck 全局配置。
type Config struct {
	Feishu  FeishuConfig  `yaml:"feishu"`
	Resets  ResetsConfig  `yaml:"resets"`
	Sub2API Sub2APIConfig `yaml:"sub2api"`
	Engine  EngineConfig  `yaml:"engine"`
	Store   StoreConfig   `yaml:"store"`
	Log     LogConfig     `yaml:"log"`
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

// Sub2APIConfig Sub2API 追踪配置。
type Sub2APIConfig struct {
	Enabled    bool          `yaml:"enabled"`
	BaseURL    string        `yaml:"base_url"`
	AdminToken string        `yaml:"admin_token"`
	Interval   time.Duration `yaml:"poll_interval"`
	Probe      ProbeConfig   `yaml:"probe"`
}

// ProbeConfig 主动探测配置。
type ProbeConfig struct {
	Enabled  bool          `yaml:"enabled"`
	Interval time.Duration `yaml:"interval"`    // 周期兜底：全部账号轮一遍
	Stale    time.Duration `yaml:"stale_after"` // 快照超过此时间补探测
	MinGap   time.Duration `yaml:"min_gap"`     // 单账号探测最小间隔
}

// EngineConfig 提醒引擎配置。
type EngineConfig struct {
	Enabled        bool   `yaml:"enabled"`
	DailyDigestAt  string `yaml:"daily_digest_at"` // "09:00" 北京时间
	WeeklyWarn     *float64 `yaml:"weekly_warn"`     // 默认 80
	WeeklyUrgent   *float64 `yaml:"weekly_urgent"`   // 默认 95
	LowUseGap      *float64 `yaml:"low_use_gap"`     // 默认 30（百分点）
	BurnFastGap    *float64 `yaml:"burn_fast_gap"`   // 默认 20（百分点）

	// DigestEnabled 每日摘要推送开关（nil = 默认开启）。
	DigestEnabled *bool `yaml:"digest_enabled"`
	// Rules 各类提醒规则开关（nil = 默认开启）。
	Rules EngineRuleToggles `yaml:"rules"`
	// Windows 窗口粒度开关：比例类提醒只对开启的窗口类型生效
	// （如只留 weekly，5h 窗口就不推 good_time/burn_fast/用量告警）。
	Windows EngineWindowToggles `yaml:"windows"`
}

// EngineRuleToggles 引擎规则开关（nil = 默认开启）。
type EngineRuleToggles struct {
	GoodTime      *bool `yaml:"good_time"`      // 🟢 该用了
	BurnFast      *bool `yaml:"burn_fast"`      // 🟠 烧太快
	WeeklyWarn    *bool `yaml:"weekly_warn"`    // 🟡 用量告警
	WeeklyUrgent  *bool `yaml:"weekly_urgent"`  // 🔴 用量告急
	WindowBurn    *bool `yaml:"window_burn"`    // 📊 单 5h 窗口吃掉过多 7d 预算
	CreditsExpire *bool `yaml:"credits_expire"` // 🏦 banked credits 临期
	Anomaly       *bool `yaml:"anomaly"`        // ⚠️ 账号异常/限流/凭据过期
}

// EngineWindowToggles 窗口粒度开关（nil = 默认开启）。
type EngineWindowToggles struct {
	FiveHour *bool `yaml:"5h"`
	Weekly   *bool `yaml:"weekly"`
	Monthly  *bool `yaml:"monthly"`
}

// StoreConfig 存储配置。
type StoreConfig struct {
	Path string `yaml:"path"`
}

// Load 从路径加载配置并填充默认值。
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	cfg := &Config{}
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	applyDefaults(cfg)
	if err := validate(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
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
	if cfg.Sub2API.BaseURL == "" {
		cfg.Sub2API.BaseURL = "https://cli-o.lynn6.top"
	}
	if cfg.Sub2API.Interval <= 0 {
		cfg.Sub2API.Interval = 2 * time.Minute
	}
	if cfg.Sub2API.Probe.Interval <= 0 {
		cfg.Sub2API.Probe.Interval = 20 * time.Minute
	}
	if cfg.Sub2API.Probe.Stale <= 0 {
		cfg.Sub2API.Probe.Stale = 30 * time.Minute
	}
	if cfg.Sub2API.Probe.MinGap <= 0 {
		cfg.Sub2API.Probe.MinGap = 5 * time.Minute
	}
	if cfg.Engine.DailyDigestAt == "" {
		cfg.Engine.DailyDigestAt = "09:00"
	}
	if cfg.Store.Path == "" {
		cfg.Store.Path = "tibocheck.db"
	}
}

func validate(cfg *Config) error {
	if (cfg.Resets.Enabled || cfg.Sub2API.Enabled) && !cfg.Feishu.DryRun {
		if cfg.Feishu.AppID == "" || cfg.Feishu.AppSecret == "" {
			return fmt.Errorf("feishu.app_id / feishu.app_secret 未配置（或在 dry_run 模式下运行）")
		}
		// chat_id 不再必填：留空时进入绑定模式（在群里发消息自动绑定）
	}
	if cfg.Sub2API.Enabled {
		if cfg.Sub2API.AdminToken == "" {
			return fmt.Errorf("sub2api.admin_token 未配置")
		}
	}
	// 校验摘要时间格式
	if _, err := time.Parse("15:04", cfg.Engine.DailyDigestAt); err != nil {
		return fmt.Errorf("engine.daily_digest_at 格式应为 HH:MM，当前 %q", cfg.Engine.DailyDigestAt)
	}
	return nil
}
