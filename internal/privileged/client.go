package privileged

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// TokenEnv 是 App / 本地壳注入给 Core 的一次性 helper 访问口令。
// helper 校验 Authorization: Bearer <token>；未设置时（开发调试）不要求鉴权。
const TokenEnv = "CORE_HELPER_TOKEN"

// Client 是特权 helper 的本地 HTTP 客户端。
//
// SocketPath 的含义按平台由 dialHelper 解释：
//   - Unix：Unix domain socket 路径；
//   - Windows：回环 TCP 地址（默认 127.0.0.1:17891），兼容传入空值或遗留路径。
type Client struct {
	SocketPath string
	// Token 可选：为空时回退读取环境变量 CORE_HELPER_TOKEN。
	Token string
}

// bearer 返回本次请求使用的 token（优先显式字段，其次环境变量）。
func (c Client) bearer() string {
	if c.Token != "" {
		return c.Token
	}
	return strings.TrimSpace(os.Getenv(TokenEnv))
}

func (c Client) GetJSON(ctx context.Context, apiPath string, target any) error {
	return c.DoJSON(ctx, http.MethodGet, apiPath, nil, target, 10*time.Second)
}

func (c Client) DoJSON(ctx context.Context, method, apiPath string, payload, target any, timeout time.Duration) error {
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialHelper(ctx, c.SocketPath)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: timeout}
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://helper.internal"+apiPath, body)
	if err != nil {
		return err
	}
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token := c.bearer(); token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("请求特权助手失败: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var result struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&result)
		if result.Error != "" {
			return fmt.Errorf("%s", result.Error)
		}
		return fmt.Errorf("特权助手返回 %s", response.Status)
	}
	if target == nil {
		return nil
	}
	if err := json.NewDecoder(response.Body).Decode(target); err != nil {
		return fmt.Errorf("解析特权助手响应失败: %w", err)
	}
	return nil
}

// CheckAuth 校验一次请求的 Authorization 头是否符合 helper 的 token 约定。
// token 为空表示未启用鉴权（开发/测试），一律放行。供 helper 服务端复用。
func CheckAuth(header, token string) bool {
	if token == "" {
		return true
	}
	return header == "Bearer "+token
}

// ErrUnauthorized 表示 helper 拒绝了请求（缺少或错误的 Bearer token）。
var ErrUnauthorized = errors.New("特权助手拒绝了请求：缺少或错误的访问令牌")
