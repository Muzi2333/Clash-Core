package helper

import (
	"encoding/json"
	"io"
	"net/http"
)

// decodeBody 读取并解析 JSON 请求体：超过 maxBody 返回 413，空体或格式错误返回 400。
func decodeBody(w http.ResponseWriter, r *http.Request, target any) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		writeJSON(w, 413, map[string]string{"error": "请求体过大"})
		return false
	}
	if len(body) == 0 || json.Unmarshal(body, target) != nil {
		writeJSON(w, 400, map[string]string{"error": "JSON 格式错误"})
		return false
	}
	return true
}
