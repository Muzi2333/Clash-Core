package platform

import "testing"

// 能力矩阵必须覆盖全部平台标识（新增平台常量时容易漏掉）。
func TestCapabilityMatrixCoversAllPlatforms(t *testing.T) {
	all := []PlatformID{Windows, Linux, FnOS, Docker, Android, MacOS, IOS}
	for _, id := range all {
		if _, ok := CapabilityMatrix[id]; !ok {
			t.Fatalf("能力矩阵缺少平台 %q", id)
		}
	}
	if len(CapabilityMatrix) != len(all) {
		t.Fatalf("能力矩阵存在未知平台：%v", CapabilityMatrix)
	}
}

// 01 §5.3 的关键约束：Windows/Linux 必须支持 tun 与 hostProxyEnvironment；
// Android/iOS 不支持 hostProxyEnvironment；docker 不支持 bypassRouter。
func TestCapabilityMatrixDocumentedConstraints(t *testing.T) {
	if !CapabilityMatrix[Windows].Tun || !CapabilityMatrix[Linux].Tun {
		t.Fatal("Windows/Linux 必须支持 tun")
	}
	if !CapabilityMatrix[Windows].HostProxyEnvironment || !CapabilityMatrix[Linux].HostProxyEnvironment {
		t.Fatal("Windows/Linux 必须支持 hostProxyEnvironment")
	}
	if CapabilityMatrix[Android].HostProxyEnvironment || CapabilityMatrix[IOS].HostProxyEnvironment {
		t.Fatal("Android/iOS 不应支持 hostProxyEnvironment")
	}
	if CapabilityMatrix[Docker].BypassRouter {
		t.Fatal("docker 不应支持 bypassRouter")
	}
	if CapabilityMatrix[Windows].BypassRouter {
		t.Fatal("Windows 不应支持 bypassRouter")
	}
}
