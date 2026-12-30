package main

// ---------- 安卓版面板端口（#16） ----------
//
// 背景：安卓版原先把 8765 写死，壳 App 又只看「端口有没有返回页面」就
// 认定面板起来了。用户手机里 bgfreeze-r 模块开机占着 8765，App 直接把
// 模块页面当面板打开，自己的服务根本没启动。
//
// 修法（只在安卓模式启用，电脑版固定 8765、行为零变化）：
//   - 期望端口存 data/port.json（默认 8765，面板里可改，重启 App 生效）；
//   - 启动时先绑期望端口，被别的程序占用就自动往后找空闲端口
//     （最多顺延 20 个），实际端口写 data/port_actual.json，
//     壳 App 靠这个文件 + 身份核对找到真正的面板，绝不打开别人的页面；
//   - 自动顺延成功后把期望端口也更新成实际端口，下次直接沿用；
//   - 订阅地址按实际端口拼，用户不用自己改链接。

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	portFallbackTries = 20   // 期望端口被占时最多顺延几个
	portMin           = 1024 // 手动改端口允许范围（避开系统保留端口）
	portMax           = 65535
)

var (
	portMu     sync.RWMutex
	activePort = panelPort // 实际监听端口；电脑版恒为 8765
)

func currentPort() int {
	portMu.RLock()
	defer portMu.RUnlock()
	return activePort
}

func setActivePort(p int) {
	portMu.Lock()
	activePort = p
	portMu.Unlock()
}

func validPort(p int) bool { return p >= portMin && p <= portMax }

func portFile() string       { return filepath.Join(dataDir, "port.json") }
func portActualFile() string { return filepath.Join(dataDir, "port_actual.json") }

func readPortFile(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var j map[string]any
	if json.Unmarshal(b, &j) != nil {
		return 0
	}
	if f, ok := j["port"].(float64); ok && validPort(int(f)) {
		return int(f)
	}
	return 0
}

func writePortFile(path string, p int) {
	b, _ := json.Marshal(map[string]int{"port": p})
	os.WriteFile(path, b, 0o644)
}

// desiredPort 期望端口：环境变量 FNP_PORT（调试用）> port.json > 默认 8765。
func desiredPort() int {
	if s := strings.TrimSpace(os.Getenv("FNP_PORT")); s != "" {
		if p, err := strconv.Atoi(s); err == nil && validPort(p) {
			return p
		}
	}
	if p := readPortFile(portFile()); p != 0 {
		return p
	}
	return panelPort
}

// bindAndroidPort 在安卓模式下绑定期望端口，被占则顺延找空闲端口。
// 成功后记录实际端口（activePort + port_actual.json），顺延过则把
// 期望端口一并更新，下次启动直接沿用新端口。
func bindAndroidPort() (net.Listener, error) {
	want := desiredPort()
	var lastErr error
	for i := 0; i <= portFallbackTries; i++ {
		p := want + i
		if p > portMax {
			break
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err != nil {
			lastErr = err
			continue
		}
		setActivePort(p)
		writePortFile(portActualFile(), p)
		if p != want {
			writePortFile(portFile(), p)
			logf("端口 %d 被其他程序占用，已自动改用 %d（下次沿用）", want, p)
		} else {
			logf("面板端口 %d", p)
		}
		return ln, nil
	}
	return nil, fmt.Errorf("端口 %d 起连续 %d 个端口都被占用：%w", want, portFallbackTries+1, lastErr)
}

// saveDesiredPort 面板手动改端口：校验范围，并当场试绑一次确认没被占
// （填的是当前端口则直接通过）。只写期望端口，重启 App 后生效；
// 这样当前面板和订阅在重启前不受影响。
func saveDesiredPort(p int) error {
	if !validPort(p) {
		return fmt.Errorf("端口要在 %d–%d 之间", portMin, portMax)
	}
	if p != currentPort() {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err != nil {
			return fmt.Errorf("端口 %d 已被其他程序占用，换一个试试", p)
		}
		ln.Close()
	}
	writePortFile(portFile(), p)
	return nil
}
