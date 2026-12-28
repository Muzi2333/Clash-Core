package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Muzi2333/clash-core/internal/platform"
	"github.com/Muzi2333/clash-core/internal/version"
	coreapi "github.com/Muzi2333/clash-core/pkg/api"
)

// doctorCheck 是单项诊断结果。
type doctorCheck struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

// doctorReport 是 `clash-core doctor` 的结构化输出。
// 校验项：版本/平台/数据目录（W1）+ TUN 探测与系统代理支持（W3）。
type doctorReport struct {
	Version      string               `json:"version"`
	Commit       string               `json:"commit"`
	Platform     string               `json:"platform"`
	CoreBinary   string               `json:"coreBinary"`
	Elevation    platform.Elevation   `json:"elevation"`
	Paths        platform.PathLayout  `json:"paths"`
	Capabilities coreapi.Capabilities `json:"capabilities"`
	Tun          *platform.TunProbe   `json:"tun,omitempty"`
	Proxy        string               `json:"proxy,omitempty"`
	Checks       []doctorCheck        `json:"checks"`
}

func cmdDoctor(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	adapter, err := platform.Current()
	if err != nil {
		fmt.Fprintf(stderr, "clash-core: %v\n", err)
		return 1
	}

	info := version.Current()
	paths := adapter.Paths()
	report := doctorReport{
		Version:      info.Version,
		Commit:       info.Commit,
		Platform:     string(adapter.ID()),
		CoreBinary:   adapter.CoreBinaryName(),
		Elevation:    adapter.Elevation(),
		Paths:        paths,
		Capabilities: adapter.Capabilities(),
		Checks: []doctorCheck{
			checkWritable("configDir", paths.ConfigDir),
			checkWritable("stateDir", paths.StateDir),
			checkWritable("runtimeDir", paths.RuntimeDir),
		},
	}
	if tun := adapter.Tun(); tun != nil {
		probe := tun.Probe()
		report.Tun = &probe
	}
	if proxy := adapter.Proxy(); proxy != nil {
		report.Proxy = "unsupported"
		if proxy.Supported() {
			report.Proxy = "supported"
		}
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		fmt.Fprintf(stderr, "clash-core: 输出失败: %v\n", err)
		return 1
	}
	for _, c := range report.Checks {
		if !c.OK {
			return 1
		}
	}
	return 0
}

// checkWritable 校验目录可创建且可写（写入后立即删除探针文件，不留残留）。
func checkWritable(name, dir string) doctorCheck {
	if dir == "" {
		return doctorCheck{Name: name, OK: false, Message: "目录路径为空"}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return doctorCheck{Name: name, OK: false, Message: fmt.Sprintf("创建目录失败: %v", err)}
	}
	f, err := os.CreateTemp(dir, ".clash-core-doctor-*")
	if err != nil {
		return doctorCheck{Name: name, OK: false, Message: fmt.Sprintf("目录不可写: %v", err)}
	}
	probe := f.Name()
	_ = f.Close()
	_ = os.Remove(probe)
	return doctorCheck{Name: name, OK: true, Message: filepath.Clean(dir)}
}
