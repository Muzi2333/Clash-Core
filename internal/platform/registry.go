package platform

import (
	"errors"
	"fmt"
	"sync"
)

// ErrNoAdapter 表示当前二进制未注册任何平台适配器。
var ErrNoAdapter = errors.New("platform: 未注册平台适配器")

var (
	mu        sync.RWMutex
	registry  = map[PlatformID]Adapter{}
	currentID PlatformID
)

// Register 由 platform/<os> 包的 init() 调用，注册该平台的适配器实现。
// 同一平台重复注册、传入 nil 或空 ID 均视为编程错误，直接 panic。
func Register(a Adapter) {
	if a == nil {
		panic("platform: Register 传入 nil 适配器")
	}
	mu.Lock()
	defer mu.Unlock()
	id := a.ID()
	if id == "" {
		panic("platform: 适配器 ID 为空")
	}
	if _, dup := registry[id]; dup {
		panic(fmt.Sprintf("platform: 重复注册适配器 %q", id))
	}
	registry[id] = a
	if currentID == "" {
		currentID = id
	}
}

// Lookup 按平台标识查找已注册的适配器。
func Lookup(id PlatformID) (Adapter, bool) {
	mu.RLock()
	defer mu.RUnlock()
	a, ok := registry[id]
	return a, ok
}

// Current 返回当前编译目标对应的平台适配器。
// 由于 platform/<os> 由 build tag 决定只编译当前系统的一份实现，注册表中
// 通常只有一项；若尚未注册则返回 ErrNoAdapter。
func Current() (Adapter, error) {
	mu.RLock()
	defer mu.RUnlock()
	if currentID == "" {
		return nil, ErrNoAdapter
	}
	return registry[currentID], nil
}
