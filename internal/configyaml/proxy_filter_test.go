package configyaml

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestProxyKeywordFilterSetSemantics(t *testing.T) {
	names := []string{"香港-01", "香港-试看", "日本-01", "印度-01", "美国-01", "香港HK"}
	cases := []struct {
		name    string
		include []string
		exclude []string
		want    []string
	}{
		{"only exclude", nil, []string{"印度", "试看"}, []string{"香港-01", "日本-01", "美国-01", "香港HK"}},
		{"include only", []string{"香港", "日本"}, nil, []string{"香港-01", "香港-试看", "日本-01", "香港HK"}},
		{"include minus exclude", []string{"香港", "日本"}, []string{"试看"}, []string{"香港-01", "日本-01", "香港HK"}},
		{"include all miss is empty", []string{"不存在"}, nil, []string{}},
		{"case insensitive", []string{"hk"}, nil, []string{"香港HK"}},
		{"full width normalized", []string{"ＨＫ"}, nil, []string{"香港HK"}},
		{"negated exclude protects", []string{"香港"}, []string{"试看", "!香港-试看"}, []string{"香港-01", "香港-试看", "香港HK"}},
		{"negated include vetoes", []string{"香港", "!试看"}, nil, []string{"香港-01", "香港HK"}},
		{"regex mode", []string{"re:^日本"}, nil, []string{"日本-01"}},
		{"invalid regex falls back literal", []string{"re:["}, nil, []string{}},
		{"empty keywords ignored", []string{"  ", "日本"}, nil, []string{"日本-01"}},
		{"duplicate keywords", []string{"日本", "日本"}, nil, []string{"日本-01"}},
	}
	for _, tc := range cases {
		got := ApplyProxyKeywordFilterForTest(names, tc.include, tc.exclude)
		if len(got) == 0 && len(tc.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestApplyProfileExtensionsProxyKeywordFilter(t *testing.T) {
	raw := []byte(`proxies:
  - {name: 香港-01, type: ss, server: hk1.example.com, port: 443}
  - {name: 香港-试看, type: ss, server: hk2.example.com, port: 443}
  - {name: 印度-01, type: ss, server: in1.example.com, port: 443}
  - {name: 美国-01, type: ss, server: us1.example.com, port: 443}
proxy-groups:
  - name: 节点选择
    type: select
    proxies: [香港-01, 香港-试看, 印度-01, 美国-01]
  - name: 自动选择
    type: url-test
    url: http://www.gstatic.com/generate_204
    interval: 300
    proxies: [香港-01, 印度-01]
rules:
  - MATCH,节点选择
`)
	extensions := map[string]string{
		"proxies": "prepend:\n  - {name: 手动节点, type: socks5, server: 127.0.0.1, port: 1080}\nappend: []\ndelete: [美国-01]\ninclude: [香港, 日本]\nexclude: [试看]\n",
	}
	out, err := ApplyProfileExtensions(raw, "测试订阅", extensions)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err = yaml.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	proxies := got["proxies"].([]any)
	var names []string
	for _, item := range proxies {
		names = append(names, proxyName(item))
	}
	sort.Strings(names)
	// 手动节点（prepend）不受关键词约束；香港-01 命中白名单；香港-试看被黑名单排除；
	// 印度-01 未命中白名单；美国-01 被 delete 精确排除。
	want := []string{"手动节点", "香港-01"}
	sort.Strings(want)
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("proxies=%v want %v", names, want)
	}

	groups := got["proxy-groups"].([]any)
	first := groups[0].(map[string]any)
	members := first["proxies"].([]any)
	// 显式成员中已被筛掉的（试看/印度/美国）必须移除，手动节点被 prepend 进首个 select 组。
	var memberNames []string
	for _, m := range members {
		memberNames = append(memberNames, m.(string))
	}
	if !containsString(memberNames, "香港-01") || containsString(memberNames, "香港-试看") || containsString(memberNames, "印度-01") || containsString(memberNames, "美国-01") {
		t.Fatalf("proxy-groups[0] members=%v", memberNames)
	}
}

func TestApplyProfileExtensionsProxyFilterEmptyWhitelistRejected(t *testing.T) {
	raw := []byte("proxies:\n  - {name: 香港-01, type: ss, server: a, port: 1}\nproxy-groups:\n  - name: G\n    type: select\n    proxies: [香港-01]\n")
	_, err := ApplyProfileExtensions(raw, "x", map[string]string{
		"proxies": "prepend: []\nappend: []\ndelete: []\ninclude: [不存在]\n",
	})
	if err == nil || !strings.Contains(err.Error(), "白名单未命中") {
		t.Fatalf("白名单全不命中应报错，实际 %v", err)
	}
}

func TestValidateExtensionRejectsKeywordOnNonProxies(t *testing.T) {
	if err := ValidateExtension("rules", "prepend: []\nappend: []\ndelete: []\ninclude: [香港]\n"); err == nil {
		t.Fatal("rules 增强不应接受 include")
	}
	if err := ValidateExtension("proxies", "prepend: []\nappend: []\ndelete: []\ninclude: [\"  \"]\n"); err == nil {
		t.Fatal("空关键词应被拒绝")
	}
	if err := ValidateExtension("proxies", "prepend: []\nappend: []\ndelete: []\ninclude: [香港]\nexclude: [试看]\n"); err != nil {
		t.Fatalf("proxies 增强应接受 include/exclude，实际 %v", err)
	}
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}
