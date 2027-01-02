package legacy

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/Muzi2333/clash-core/internal/configyaml"
	"github.com/Muzi2333/clash-core/internal/mihomo"
)

func (g *gateway) setLiveRuntimeMode(ctx context.Context, live *mihomo.Client, mode string) error {
	if g.config.embeddedKernel {
		if g.config.setEmbeddedMode == nil {
			return errors.New("嵌入式内核运行模式控制未初始化")
		}
		if err := g.config.setEmbeddedMode(mode); err != nil {
			return err
		}
		return nil
	}
	return patchRuntimeMode(ctx, live, mode)
}

func (g *gateway) updateRuntimeMode(ctx context.Context, live *mihomo.Client, mode string) error {
	g.networkMu.Lock()
	defer g.networkMu.Unlock()
	g.configMu.Lock()
	defer g.configMu.Unlock()
	client, err := live.Snapshot()
	if err != nil {
		return err
	}
	current, err := mihomoJSON(ctx, client, "/configs")
	if err != nil {
		return err
	}
	previousMode, _ := current["mode"].(string)
	if previousMode != "rule" && previousMode != "global" && previousMode != "direct" {
		return errors.New("无法确认原运行模式")
	}
	helper := g.helperClient()
	var prepared map[string]any
	if err = helper.DoJSON(ctx, http.MethodPost, "/config/mode", map[string]any{"mode": mode}, &prepared, time.Minute); err != nil {
		return fmt.Errorf("准备运行模式失败: %w", err)
	}
	txID, _ := prepared["txId"].(string)
	previous, readErr := os.ReadFile(g.config.managedConfigFile)
	rollback := func(cause error) error {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		diskErr := helper.DoJSON(cleanup, http.MethodPost, "/config/rollback", map[string]any{"txId": txID}, nil, 20*time.Second)
		if diskErr != nil {
			cause = errors.Join(cause, fmt.Errorf("模式配置回滚失败: %w", diskErr))
		}
		if liveErr := g.setLiveRuntimeMode(cleanup, client, previousMode); liveErr != nil {
			cause = errors.Join(cause, fmt.Errorf("运行模式回滚失败: %w", liveErr))
		}
		return cause
	}
	if err = helper.DoJSON(ctx, http.MethodPost, "/config/activate", map[string]any{"txId": txID}, nil, time.Minute); err != nil {
		return rollback(err)
	}
	if err = g.setLiveRuntimeMode(ctx, client, mode); err != nil {
		return rollback(err)
	}
	actual, err := mihomoJSON(ctx, client, "/configs")
	if err != nil {
		return rollback(err)
	}
	if actual["mode"] != mode {
		return rollback(errors.New("内核运行模式未按预期生效"))
	}
	if mode == "global" && previousMode != "global" {
		// Mode activation must remain successful even when an older Controller
		// omits /proxies or all automatic candidates are temporarily unavailable.
		// The selector logic itself verifies any successful selection.
		if err := g.chooseGlobalNode(ctx, client); err != nil {
			log.Printf("global proxy auto-selection skipped: %v", err)
		}
	}
	if readErr == nil {
		effective, mergeErr := configyaml.MergeOverrides(previous, map[string]any{"mode": mode})
		if mergeErr != nil {
			return rollback(mergeErr)
		}
		if err = writeAtomicFile(g.config.managedConfigFile, effective); err != nil {
			return rollback(err)
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return rollback(readErr)
	}
	if err = helper.DoJSON(ctx, http.MethodPost, "/config/commit", map[string]any{"txId": txID}, nil, 10*time.Second); err != nil {
		restoreFileSnapshot(g.config.managedConfigFile, previous, readErr == nil)
		return rollback(err)
	}
	return nil
}
