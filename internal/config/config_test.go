package config

import (
	"os"
	"path/filepath"
	"testing"
)

// writeTemp 写临时配置文件。
func writeTemp(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExpandEnv(t *testing.T) {
	t.Setenv("TIBO_TEST_VAR", "secret-value")
	got := expandEnv("token: ${TIBO_TEST_VAR}")
	if got != "token: secret-value" {
		t.Fatalf("expandEnv = %q", got)
	}
	// 未设置变量展开为空
	if got := expandEnv("x: ${TIBO_NOT_SET_VAR}"); got != "x: " {
		t.Fatalf("未设置变量应展开为空, got %q", got)
	}
}

func TestLoadWithEnvPlaceholders(t *testing.T) {
	t.Setenv("TIBO_APP_ID", "cli_test")
	t.Setenv("TIBO_APP_SECRET", "secret123")
	p := writeTemp(t, `
feishu:
  app_id: "${TIBO_APP_ID}"
  app_secret: "${TIBO_APP_SECRET}"
sub2api:
  enabled: true
  admin_token: "admin-test"
store:
  path: "data/tibocheck.db"
`)
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Feishu.AppID != "cli_test" || cfg.Feishu.AppSecret != "secret123" {
		t.Fatalf("环境变量未展开: %+v", cfg.Feishu)
	}
}

func TestLoadDotEnvInjection(t *testing.T) {
	// .env 与 config.yaml 同目录;不覆盖已存在的环境变量
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("TIBO_DOTENV_A=from-file\nTIBO_DOTENV_B=\"quoted\"\n# comment\n\nTIBO_DOTENV_C=third\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	content := `
feishu:
  app_id: "${TIBO_DOTENV_A}"
  app_secret: "${TIBO_DOTENV_B}"
sub2api:
  enabled: true
  admin_token: "${TIBO_DOTENV_C}"
store:
  path: "data/tibocheck.db"
`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	os.Unsetenv("TIBO_DOTENV_A")
	os.Unsetenv("TIBO_DOTENV_B")
	os.Unsetenv("TIBO_DOTENV_C")
	defer func() {
		os.Unsetenv("TIBO_DOTENV_A")
		os.Unsetenv("TIBO_DOTENV_B")
		os.Unsetenv("TIBO_DOTENV_C")
	}()

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Feishu.AppID != "from-file" {
		t.Fatalf(".env 未注入 A: %q", cfg.Feishu.AppID)
	}
	if cfg.Feishu.AppSecret != "quoted" {
		t.Fatalf("引号未剥离 B: %q", cfg.Feishu.AppSecret)
	}
	if cfg.Sub2API.AdminToken != "third" {
		t.Fatalf(".env 未注入 C: %q", cfg.Sub2API.AdminToken)
	}
}

func TestLoadProcessEnvWins(t *testing.T) {
	// 进程环境变量优先于 .env
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("TIBO_PRIO=from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	content := "feishu:\n  app_id: \"${TIBO_PRIO}\"\n  app_secret: \"sec\"\nsub2api:\n  enabled: true\n  admin_token: \"x\"\nstore:\n  path: \"data/tibocheck.db\"\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIBO_PRIO", "from-shell")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Feishu.AppID != "from-shell" {
		t.Fatalf("进程环境变量应优先, got %q", cfg.Feishu.AppID)
	}
}
