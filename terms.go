package main

// ---------- 使用条款同意门（2026-12-24 用户定） ----------
// 首次打开面板先弹使用条款，点「同意并继续」才能用面板；同意记录存
// 本机 data/terms.json，之后不再弹。订阅接口不受影响（客户端更新
// 订阅不用过门），门只管面板页面本身。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

const termsText = "本工具仅供学习交流，下载后请于 24 小时内删除，不得用于任何违法用途，使用后果由使用者自行承担。公共节点是陌生人运营的服务器，不要用它登录重要账号、输入密码或做转账支付。"

func termsFile() string { return filepath.Join(dataDir, "terms.json") }

func termsAgreed() bool {
	b, err := os.ReadFile(termsFile())
	if err != nil {
		return false
	}
	var v map[string]any
	if json.Unmarshal(b, &v) != nil {
		return false
	}
	ok, _ := v["agreed"].(bool)
	return ok
}

func agreeTerms() error {
	b, _ := json.Marshal(map[string]any{
		"agreed": true,
		"at":     time.Now().Format("2006-01-02 15:04:05"),
	})
	return os.WriteFile(termsFile(), b, 0o644)
}
