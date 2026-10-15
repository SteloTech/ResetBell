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
	Feishu FeishuConfig `yaml:"feishu"`
	Resets ResetsConfig `yaml:"resets"`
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
	Enabled        bool          `yaml:"enabled"`
	BaseURL        string        `yaml:"base_url"`
	PollInterval   time.Duration `yaml:"poll_interval"`
	FirstRunNotify bool          `yaml:"first_run_notify"`
}

// LogConfig 日志配置。
type LogConfig struct {
	Level string `yaml:"level"`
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
}

func validate(cfg *Config) error {
	if !cfg.Resets.Enabled {
		return nil // 目前唯一的数据源关闭时不校验飞书配置
	}
	if !cfg.Feishu.DryRun {
		if cfg.Feishu.AppID == "" || cfg.Feishu.AppSecret == "" {
			return fmt.Errorf("feishu.app_id / feishu.app_secret 未配置（或在 dry_run 模式下运行）")
		}
		if cfg.Feishu.ChatID == "" {
			return fmt.Errorf("feishu.chat_id 未配置（或在 dry_run 模式下运行）")
		}
	}
	return nil
}
