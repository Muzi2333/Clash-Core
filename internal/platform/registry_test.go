package platform

import (
	"testing"

	coreapi "github.com/Muzi2333/clash-core/pkg/api"
)

type stubAdapter struct {
	id    PlatformID
	caps  coreapi.Capabilities
	paths PathLayout
}

func (s stubAdapter) ID() PlatformID                     { return s.id }
func (s stubAdapter) Capabilities() coreapi.Capabilities { return s.caps }
func (s stubAdapter) Paths() PathLayout                  { return s.paths }
func (s stubAdapter) Elevation() Elevation               { return Elevation{Level: ElevationNone} }
func (s stubAdapter) CoreBinaryName() string             { return "mihomo" }
func (s stubAdapter) Process() ProcessManager            { return nil }
func (s stubAdapter) Fs() FsAdapter                      { return nil }
func (s stubAdapter) Tun() TunAdapter                    { return nil }
func (s stubAdapter) Proxy() ProxyAdapter                { return nil }

// resetRegistry 清空全局注册表，测试结束后再次清空，避免互相污染。
func resetRegistry(t *testing.T) {
	t.Helper()
	mu.Lock()
	registry = map[PlatformID]Adapter{}
	currentID = ""
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		registry = map[PlatformID]Adapter{}
		currentID = ""
		mu.Unlock()
	})
}

func TestCurrentWithoutAdapter(t *testing.T) {
	resetRegistry(t)
	if _, err := Current(); err != ErrNoAdapter {
		t.Fatalf("未注册时应返回 ErrNoAdapter，实际: %v", err)
	}
	if _, ok := Lookup(Linux); ok {
		t.Fatal("未注册时 Lookup 应返回 false")
	}
}

func TestRegisterLookupAndCurrent(t *testing.T) {
	resetRegistry(t)
	a := stubAdapter{
		id:    Linux,
		caps:  coreapi.Capabilities{Tun: true},
		paths: PathLayout{ConfigDir: "/tmp/cfg"},
	}
	Register(a)

	got, ok := Lookup(Linux)
	if !ok {
		t.Fatal("Lookup 未找到已注册的适配器")
	}
	if got.ID() != Linux {
		t.Fatalf("ID 应为 linux，实际 %q", got.ID())
	}
	if !got.Capabilities().Tun {
		t.Fatal("Capabilities.Tun 应为 true")
	}
	if got.Paths().ConfigDir != "/tmp/cfg" {
		t.Fatalf("Paths.ConfigDir 应为 /tmp/cfg，实际 %q", got.Paths().ConfigDir)
	}

	cur, err := Current()
	if err != nil {
		t.Fatalf("Current 返回错误: %v", err)
	}
	if cur.ID() != Linux {
		t.Fatalf("Current 应返回 linux 适配器，实际 %q", cur.ID())
	}
}

func TestRegisterDuplicatePanics(t *testing.T) {
	resetRegistry(t)
	Register(stubAdapter{id: Windows})
	defer func() {
		if recover() == nil {
			t.Fatal("重复注册同一平台应 panic")
		}
	}()
	Register(stubAdapter{id: Windows})
}

func TestRegisterNilPanics(t *testing.T) {
	resetRegistry(t)
	defer func() {
		if recover() == nil {
			t.Fatal("Register(nil) 应 panic")
		}
	}()
	Register(nil)
}

func TestRegisterEmptyIDPanics(t *testing.T) {
	resetRegistry(t)
	defer func() {
		if recover() == nil {
			t.Fatal("空平台 ID 应 panic")
		}
	}()
	Register(stubAdapter{id: ""})
}

func TestCurrentReturnsFirstRegistered(t *testing.T) {
	resetRegistry(t)
	Register(stubAdapter{id: Linux})
	Register(stubAdapter{id: Windows})

	cur, err := Current()
	if err != nil {
		t.Fatalf("Current 返回错误: %v", err)
	}
	if cur.ID() != Linux {
		t.Fatalf("Current 应返回最先注册的适配器（linux），实际 %q", cur.ID())
	}
	if _, ok := Lookup(Windows); !ok {
		t.Fatal("Windows 应已注册")
	}
}
