package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/Muzi2333/clash-core/internal/version"
)

func cmdVersion(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	info := version.Current()
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(info); err != nil {
			fmt.Fprintf(stderr, "clash-core: 输出失败: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "clash-core %s (commit %s, %s, %s/%s)\n",
		info.Version, info.Commit, info.GoVersion, info.GOOS, info.GOARCH)
	return 0
}
