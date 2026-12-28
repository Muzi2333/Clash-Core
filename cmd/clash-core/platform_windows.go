//go:build windows

package main

// 按编译目标注册当前平台的 SPI 实现（init 中调用 platform.Register）。
import _ "github.com/Muzi2333/clash-core/platform/windows"
