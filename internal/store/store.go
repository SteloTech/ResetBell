// Package store SQLite 持久化：提醒冷却记录、用量历史、每日摘要状态。
package store

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// Store SQLite 存储。
type Store struct {
	db *sql.DB
}

// Open 打开（或创建）数据库。
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// modernc/sqlite 单写多读，限制连接数避免锁竞争
	db.SetMaxOpenConns(1)

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS reminder_log (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			dedup_key  TEXT NOT NULL,
			account_id INTEGER NOT NULL,
			rule       TEXT NOT NULL,
			fired_at   INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_reminder_dedup ON reminder_log(dedup_key)`,
		`CREATE TABLE IF NOT EXISTS usage_history (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id   INTEGER NOT NULL,
			window_kind  TEXT NOT NULL,
			used_percent REAL NOT NULL,
			recorded_at  INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_account_time ON usage_history(account_id, recorded_at)`,
		`CREATE TABLE IF NOT EXISTS kv (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	return nil
}

// ---- 提醒冷却 ----

// ReminderFiredWithin 判断 dedup_key 在过去 dur 内是否已触发过。
func (s *Store) ReminderFiredWithin(dedupKey string, dur time.Duration) (bool, error) {
	var n int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM reminder_log WHERE dedup_key = ? AND fired_at > ?`,
		dedupKey, time.Now().Add(-dur).Unix(),
	).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// RecordReminder 记录一次提醒触发。
func (s *Store) RecordReminder(dedupKey string, accountID int64, rule string) error {
	_, err := s.db.Exec(
		`INSERT INTO reminder_log (dedup_key, account_id, rule, fired_at) VALUES (?, ?, ?, ?)`,
		dedupKey, accountID, rule, time.Now().Unix(),
	)
	return err
}

// CleanupReminderLog 清理过期的提醒记录（保留最近 7 天）。
func (s *Store) CleanupReminderLog() error {
	_, err := s.db.Exec(`DELETE FROM reminder_log WHERE fired_at < ?`, time.Now().Add(-7*24*time.Hour).Unix())
	return err
}

// ---- 用量历史 ----

// RecordUsage 记录一次窗口用量采样。
func (s *Store) RecordUsage(accountID int64, windowKind string, usedPercent float64) error {
	return s.RecordUsageAt(accountID, windowKind, usedPercent, time.Now())
}

// RecordUsageAt 记录一次指定时间的窗口用量采样。
func (s *Store) RecordUsageAt(accountID int64, windowKind string, usedPercent float64, at time.Time) error {
	_, err := s.db.Exec(
		`INSERT INTO usage_history (account_id, window_kind, used_percent, recorded_at) VALUES (?, ?, ?, ?)`,
		accountID, windowKind, usedPercent, at.Unix(),
	)
	return err
}

// UsageTrend 计算账号某窗口在 lookback 内的用量变化斜率（百分点/小时）。
// 采样点不足 2 个时返回 0, false。
func (s *Store) UsageTrend(accountID int64, windowKind string, lookback time.Duration) (float64, bool, error) {
	rows, err := s.db.Query(
		`SELECT used_percent, recorded_at FROM usage_history
		 WHERE account_id = ? AND window_kind = ? AND recorded_at > ?
		 ORDER BY recorded_at ASC`,
		accountID, windowKind, time.Now().Add(-lookback).Unix(),
	)
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()

	type sample struct {
		pct float64
		at  time.Time
	}
	var samples []sample
	for rows.Next() {
		var s sample
		var ts int64
		if err := rows.Scan(&s.pct, &ts); err != nil {
			return 0, false, err
		}
		s.at = time.Unix(ts, 0)
		samples = append(samples, s)
	}
	if err := rows.Err(); err != nil {
		return 0, false, err
	}
	if len(samples) < 2 {
		return 0, false, nil
	}

	first, last := samples[0], samples[len(samples)-1]
	hours := last.at.Sub(first.at).Hours()
	if hours < 0.1 {
		return 0, false, nil
	}
	return (last.pct - first.pct) / hours, true, nil
}

// UsagePoint 图表采样点。
type UsagePoint struct {
	At  time.Time
	Pct float64
}

// UsageSeries 查询账号某窗口在 lookback 内的采样序列（用于趋势图）。
// 每个时间桶取最后一次采样，最多 maxPoints 个点。
func (s *Store) UsageSeries(accountID int64, windowKind string, lookback time.Duration, maxPoints int) ([]UsagePoint, error) {
	if maxPoints <= 0 {
		maxPoints = 48
	}
	bucket := lookback / time.Duration(maxPoints)
	if bucket < time.Minute {
		bucket = time.Minute
	}
	rows, err := s.db.Query(
		`SELECT MAX(recorded_at), used_percent FROM (
			SELECT recorded_at, used_percent,
				(recorded_at / ?) AS bucket_id,
				ROW_NUMBER() OVER (PARTITION BY (recorded_at / ?) ORDER BY recorded_at DESC) AS rn
			FROM usage_history
			WHERE account_id = ? AND window_kind = ? AND recorded_at > ?
		) WHERE rn = 1 ORDER BY 1 ASC`,
		int64(bucket.Seconds()), int64(bucket.Seconds()),
		accountID, windowKind, time.Now().Add(-lookback).Unix(),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []UsagePoint
	for rows.Next() {
		var p UsagePoint
		var ts int64
		if err := rows.Scan(&ts, &p.Pct); err != nil {
			return nil, err
		}
		p.At = time.Unix(ts, 0)
		out = append(out, p)
	}
	return out, rows.Err()
}

// CleanupUsageHistory 清理过期历史（保留最近 14 天）。
func (s *Store) CleanupUsageHistory() error {
	_, err := s.db.Exec(`DELETE FROM usage_history WHERE recorded_at < ?`, time.Now().Add(-14*24*time.Hour).Unix())
	return err
}

// ---- KV ----

// GetKV 读取键值。
func (s *Store) GetKV(key string) (string, bool, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM kv WHERE key = ?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// SetKV 写入键值。
func (s *Store) SetKV(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO kv (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}
