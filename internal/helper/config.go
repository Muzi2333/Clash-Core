package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Muzi2333/clash-core/internal/configyaml"
)

func (h *Server) validateConfig(ctx context.Context, candidate, target string) error {
	if h.kernel != nil {
		// 嵌入式内核（Android）：禁止 exec 外部二进制，用进程内 Mihomo 库校验。
		return h.kernel.Validate(ctx, candidate)
	}
	proc := h.primary()
	binary := h.config.managedCore
	dir := filepath.Dir(target)
	if proc != nil && proc.Exe != "" {
		binary = proc.Exe
		if proc.ConfigDir != "" {
			dir = proc.ConfigDir
		}
	}
	if _, err := os.Stat(binary); err != nil {
		// Core 尚未安装时跳过 mihomo -t 校验（旧行为）。
		return nil
	}
	command := exec.CommandContext(ctx, binary, "-t", "-d", dir, "-f", candidate)
	out, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("Mihomo 配置校验失败: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func (h *Server) prepareConfig(ctx context.Context, content string) (map[string]any, error) {
	return h.prepareConfigCandidate(ctx, content, true, false)
}

func (h *Server) prepareConfigCandidate(ctx context.Context, content string, validate, validationRequired bool) (map[string]any, error) {
	if strings.TrimSpace(content) == "" || len(content) > maxBody || strings.IndexByte(content, 0) >= 0 {
		return nil, fail(400, "配置内容无效")
	}
	normalized, err := configyaml.NormalizeTunDNSHijack([]byte(content))
	if err != nil {
		return nil, fail(400, err.Error())
	}
	content = string(normalized)
	if _, err := configyaml.TunDNSRequirements(normalized); err != nil {
		return nil, fail(409, err.Error())
	}
	proc := h.primary()
	target := h.config.managedConfig
	if proc != nil && proc.ConfigPath != "" {
		target = proc.ConfigPath
	}
	if !filepath.IsAbs(target) {
		return nil, fail(409, "Mihomo 配置路径不安全")
	}
	if strings.Contains(content, "clash-manager-independent:") {
		previous, _ := os.ReadFile(target)
		if err := validateNetworkPorts(content, string(previous), proc == nil); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return nil, err
	}
	candidate := filepath.Join(filepath.Dir(target), fmt.Sprintf(".%s.cff.%d.new", filepath.Base(target), time.Now().UnixNano()))
	if err := os.WriteFile(candidate, []byte(content), 0o600); err != nil {
		return nil, err
	}
	if stat, statErr := os.Stat(target); statErr == nil {
		_ = os.Chmod(candidate, stat.Mode().Perm())
		if uid, gid := fileUIDGID(stat); uid >= 0 {
			_ = os.Chown(candidate, uid, gid)
		}
	} else if target == h.config.managedConfig {
		_ = os.Chmod(candidate, 0o640)
	}
	validationStarted := time.Now()
	validation := map[string]any{"ok": true, "method": "live-apply", "skipped": true, "durationMs": int64(0)}
	if validate {
		if err := h.validateConfig(ctx, candidate, target); err != nil {
			_ = os.Remove(candidate)
			return nil, err
		}
		validation = map[string]any{"ok": true, "method": "mihomo-test", "skipped": false, "durationMs": time.Since(validationStarted).Milliseconds()}
	}
	backup := ""
	mode, uid, gid := os.FileMode(0o640), -1, -1
	if _, err := os.Stat(target); err == nil {
		if stat, statErr := os.Stat(target); statErr == nil {
			mode = stat.Mode().Perm()
			uid, gid = fileUIDGID(stat)
		}
		backup = filepath.Join(h.config.backupDir, "config", filepath.Base(target)+"-"+safeStamp()+".yaml")
		if err := copyFile(target, backup, 0o600); err != nil {
			_ = os.Remove(candidate)
			return nil, err
		}
	}
	id := randomID()
	h.mu.Lock()
	h.transactions[id] = &transaction{Target: target, Backup: backup, Candidate: candidate, CreatedAt: time.Now(), Validated: validate, ValidationRequired: validationRequired, Mode: mode, UID: uid, GID: gid}
	h.mu.Unlock()
	previous, _ := os.ReadFile(target)
	return map[string]any{"ok": true, "txId": id, "target": target, "backup": nullable(backup), "validation": validation, "effectiveContent": content,
		"managed": proc != nil && proc.Managed, "tunEnabled": yamlNestedBoolean(content, "tun", "enable", false), "previousTunEnabled": yamlNestedBoolean(string(previous), "tun", "enable", false)}, nil
}

func (h *Server) validateConfigTransaction(ctx context.Context, id string) (map[string]any, error) {
	h.mu.Lock()
	tx := h.transactions[id]
	if tx == nil {
		h.mu.Unlock()
		return nil, fail(409, "配置校验事务不存在或已失效")
	}
	candidate, target := tx.Candidate, tx.Target
	h.mu.Unlock()
	proc := h.primary()
	binary := h.config.managedCore
	if proc != nil && proc.Exe != "" {
		binary = proc.Exe
	}
	if _, err := os.Stat(binary); err != nil {
		return nil, fmt.Errorf("无法执行 Mihomo 配置校验，Core 不可用: %w", err)
	}
	started := time.Now()
	if err := h.validateConfig(ctx, candidate, target); err != nil {
		return nil, err
	}
	h.mu.Lock()
	if h.transactions[id] != tx {
		h.mu.Unlock()
		return nil, fail(409, "配置校验事务已发生变化")
	}
	tx.Validated = true
	h.mu.Unlock()
	return map[string]any{"ok": true, "method": "mihomo-test", "skipped": false, "durationMs": time.Since(started).Milliseconds()}, nil
}

func (h *Server) activateConfig(ctx context.Context, id string) (map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tx := h.transactions[id]
	if tx == nil {
		return nil, fail(409, "配置事务不存在或已失效")
	}
	if tx.ValidationRequired && !tx.Validated {
		return nil, fail(409, "配置尚未通过 Mihomo 校验，拒绝激活")
	}
	if tx.Offline && (tx.Target != h.config.managedConfig || h.readMode() != "managed" || h.primary() != nil) {
		return nil, fail(409, "Core 状态已变化，请刷新后重试保存")
	}
	if len(tx.UserSettings) > 0 {
		settings, previous, err := h.readUserSettings()
		if err != nil {
			return nil, err
		}
		mergeUserSettings(settings, tx.UserSettings)
		body, err := json.MarshalIndent(settings, "", "  ")
		if err != nil {
			return nil, err
		}
		if err = atomicWrite(h.config.userSettingsFile, body, 0600); err != nil {
			return nil, err
		}
		tx.PreviousUserSettings = previous
		tx.UserSettingsApplied = true
	}
	if err := os.Rename(tx.Candidate, tx.Target); err != nil {
		return nil, errors.Join(err, h.restoreUserSettings(tx))
	}
	tx.Activation = "hot-reload"
	if tx.Offline {
		tx.Activation = "saved-only"
	}
	if tx.SaveOnlyReason != "" {
		tx.Activation = "saved-only"
	}
	result := map[string]any{"ok": true, "method": tx.Activation, "target": tx.Target}
	if tx.SaveOnlyReason != "" {
		result["reason"] = tx.SaveOnlyReason
	}
	return result, nil
}

func (h *Server) rollbackConfig(ctx context.Context, id string) (map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tx := h.transactions[id]
	if tx == nil {
		return nil, fail(409, "配置回滚事务不存在或已失效")
	}
	if err := h.restoreUserSettings(tx); err != nil {
		return nil, err
	}
	if tx.Backup != "" {
		if err := copyFile(tx.Backup, tx.Target, 0o640); err != nil {
			return nil, err
		}
		_ = os.Chmod(tx.Target, tx.Mode)
		if tx.UID >= 0 {
			_ = os.Chown(tx.Target, tx.UID, tx.GID)
		}
	}
	_ = os.Remove(tx.Candidate)
	delete(h.transactions, id)
	return map[string]any{"ok": true, "target": tx.Target, "backup": nullable(tx.Backup)}, nil
}

func (h *Server) commitConfig(id string) (map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tx := h.transactions[id]
	if tx != nil {
		_ = os.Remove(tx.Candidate)
		delete(h.transactions, id)
	}
	return map[string]any{"ok": true}, nil
}

func (h *Server) prepareStartupConfig(ctx context.Context, content string, validate bool) (map[string]any, error) {
	h.mu.Lock()
	settings, _, err := h.readUserSettings()
	h.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var document map[string]any
	if err = yaml.Unmarshal([]byte(content), &document); err != nil {
		return nil, err
	}
	patch := map[string]any{}
	for _, key := range []string{"authentication", "skip-auth-prefixes"} {
		if _, owned := settings[key]; !owned {
			continue
		}
		value := document[key]
		if value == nil {
			value = []string{}
		}
		patch[key] = value
	}
	prepared, err := h.prepareConfigCandidate(ctx, content, validate, false)
	if err == nil && len(patch) > 0 {
		h.attachUserSettings(prepared, patch)
	}
	return prepared, err
}
