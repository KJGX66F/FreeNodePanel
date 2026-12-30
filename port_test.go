package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withTempPortState 隔离 dataDir 与 activePort，测完恢复。
func withTempPortState(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	oldData, oldCache := dataDir, cacheDir
	oldPort := currentPort()
	dataDir, cacheDir = dir, filepath.Join(dir, "cache")
	setActivePort(panelPort)
	t.Setenv("FNP_PORT", "")
	t.Cleanup(func() {
		dataDir, cacheDir = oldData, oldCache
		setActivePort(oldPort)
	})
	return dir
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return p
}

func TestDesiredPortDefaultAndSaved(t *testing.T) {
	withTempPortState(t)
	if got := desiredPort(); got != panelPort {
		t.Fatalf("默认期望端口 = %d，想要 %d", got, panelPort)
	}
	writePortFile(portFile(), 19001)
	if got := desiredPort(); got != 19001 {
		t.Fatalf("保存后期望端口 = %d，想要 19001", got)
	}
	// 坏文件 / 越界值一律回落默认，不把服务带沟里
	os.WriteFile(portFile(), []byte(`{"port":80}`), 0o644)
	if got := desiredPort(); got != panelPort {
		t.Fatalf("越界端口应回落默认，得到 %d", got)
	}
	os.WriteFile(portFile(), []byte(`不是JSON`), 0o644)
	if got := desiredPort(); got != panelPort {
		t.Fatalf("坏文件应回落默认，得到 %d", got)
	}
}

// #16 核心回归：期望端口被别的程序占用时自动顺延，
// 实际端口与期望端口都落盘记住，订阅地址跟着实际端口走。
func TestBindAndroidPortFallsBackWhenOccupied(t *testing.T) {
	withTempPortState(t)
	// 占住一个端口冒充 bgfreeze-r 模块
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	occupied := blocker.Addr().(*net.TCPAddr).Port
	writePortFile(portFile(), occupied)

	ln, err := bindAndroidPort()
	if err != nil {
		t.Fatalf("被占时应自动顺延，报错：%v", err)
	}
	defer ln.Close()
	got := ln.Addr().(*net.TCPAddr).Port
	if got == occupied {
		t.Fatalf("绑到了被占端口 %d", got)
	}
	if currentPort() != got {
		t.Fatalf("activePort = %d，想要实际端口 %d", currentPort(), got)
	}
	if p := readPortFile(portActualFile()); p != got {
		t.Fatalf("port_actual.json = %d，想要 %d", p, got)
	}
	if p := readPortFile(portFile()); p != got {
		t.Fatalf("顺延后应记住新端口，port.json = %d，想要 %d", p, got)
	}
	// 订阅地址必须跟实际端口走
	tokenMu.Lock()
	oldTok := subToken
	subToken = "testtoken"
	tokenMu.Unlock()
	defer func() {
		tokenMu.Lock()
		subToken = oldTok
		tokenMu.Unlock()
	}()
	want := fmt.Sprintf("http://127.0.0.1:%d/sub/testtoken", got)
	if subURL() != want {
		t.Fatalf("subURL = %s，想要 %s", subURL(), want)
	}
}

func TestBindAndroidPortUsesDesiredWhenFree(t *testing.T) {
	withTempPortState(t)
	want := freePort(t)
	writePortFile(portFile(), want)
	ln, err := bindAndroidPort()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if got := ln.Addr().(*net.TCPAddr).Port; got != want {
		t.Fatalf("空闲时应绑期望端口 %d，实际 %d", want, got)
	}
}

func TestSaveDesiredPortValidation(t *testing.T) {
	withTempPortState(t)
	if err := saveDesiredPort(80); err == nil {
		t.Fatal("系统保留端口应拒绝")
	}
	if err := saveDesiredPort(70000); err == nil {
		t.Fatal("越界端口应拒绝")
	}
	// 被占端口当场报错、不落盘
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	occupied := blocker.Addr().(*net.TCPAddr).Port
	if err := saveDesiredPort(occupied); err == nil || !strings.Contains(err.Error(), "占用") {
		t.Fatalf("被占端口应明确报错，得到 %v", err)
	}
	if p := readPortFile(portFile()); p == occupied {
		t.Fatal("被占端口不应落盘")
	}
	// 空闲端口保存成功
	free := freePort(t)
	if err := saveDesiredPort(free); err != nil {
		t.Fatal(err)
	}
	if p := readPortFile(portFile()); p != free {
		t.Fatalf("保存后 port.json = %d，想要 %d", p, free)
	}
}
