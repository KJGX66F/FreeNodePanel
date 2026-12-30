package main

// ---------- 自生成 WARP 保底节点（2026-12-24） ----------
//
// 背景：面板节点全靠外部源抓，源全挂订阅就空了。WARP 保底是面板自己
// 向 Cloudflare 注册一个专属免费 WARP 账号，生成 WireGuard 节点并入
// 同一份订阅——不依赖任何外部源，永远有一条自己生成的活节点。
//
// 选出口国家已真机验证不成立（2026-12-24）：经日本辅助节点注册，
// 断开辅助节点只连 WARP，出口被 Cloudflare 按实际接入地拉回中国
// （104.28.* 广州）。所以不做选国家、不在节点名上标注册国家误导人；
// 注册请求仍走「代理设置」（直连注册不通的网络可借已有节点注册，
// 注册那一下流量经该节点，之后只走 WARP，面板文案讲清）。
//
// 密钥纪律：私钥只存本机 data/warp.json（0600），不进日志/诊断信息，
// 面板只显示状态与国家标签。订阅地址里含私钥（客户端要用），所以
// 订阅地址本身就是凭据，沿用原有打码显示。

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// warpDNSList 常用 DNS 全部配上，让客户端按当地情况自选
// （用户规矩 2026-12-23：WireGuard 换 DNS 可用、常用 DNS 全配）。
var warpDNSList = []string{"1.1.1.1", "8.8.8.8", "223.5.5.5", "119.29.29.29", "9.9.9.9"}

// warpEndpoints 同一账号的端点变体：一个端口被封换另一个。
var warpEndpoints = []struct {
	Host string
	Port int
	Tag  string
}{
	{"engage.cloudflareclient.com", 2408, "主"},
	{"engage.cloudflareclient.com", 500, "备1"},
	{"engage.cloudflareclient.com", 4500, "备2"},
}

type warpAccount struct {
	PrivateKey string `json:"private_key"`
	PublicKey  string `json:"public_key"` // Cloudflare 对端公钥
	Reserved   []int  `json:"reserved"`
	IPv4       string `json:"ipv4"`
	IPv6       string `json:"ipv6"`
	Country    string `json:"country"` // 注册时通道出口国家代码（如 JP），空=未选/直连
	RegLoc     string `json:"reg_loc"` // 注册瞬间 Cloudflare 看到的出口国家
	CreatedAt  string `json:"created_at"`
}

var warpMu sync.Mutex

func warpFile() string { return filepath.Join(dataDir, "warp.json") }

func loadWarp() *warpAccount {
	b, err := os.ReadFile(warpFile())
	if err != nil {
		return nil
	}
	var a warpAccount
	if json.Unmarshal(b, &a) != nil || a.PrivateKey == "" || a.PublicKey == "" {
		return nil
	}
	return &a
}

func saveWarp(a *warpAccount) error {
	b, _ := json.Marshal(a)
	return os.WriteFile(warpFile(), b, 0o600)
}

func deleteWarp() { os.Remove(warpFile()) }

// warpRegisterURL 可注入，单元测试指向本地假服务器。
var warpRegisterURL = "https://api.cloudflareclient.com/v0a2158/reg"
var warpTraceURL = "https://www.cloudflare.com/cdn-cgi/trace"

// channelExitLoc 查当前出网通道（代理设置优先，否则直连）的出口国家。
// 注册前用它明示「注册通道出口：XX」，避免用户盲注册错国家。
func channelExitLoc() (loc, ip string, err error) {
	c := httpClientVia(userProxy(), 10*time.Second)
	req, _ := http.NewRequest("GET", warpTraceURL, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := c.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "loc=") {
			loc = strings.TrimSpace(line[4:])
		}
		if strings.HasPrefix(line, "ip=") {
			ip = strings.TrimSpace(line[3:])
		}
	}
	if loc == "" {
		return "", "", fmt.Errorf("没查到出口国家（HTTP %d）", resp.StatusCode)
	}
	return loc, ip, nil
}

// registerWarp 向 Cloudflare 注册新 WARP 账号。country 是用户选的目标
// 国家代码（仅作标签与核对，真正决定出口的是注册通道）。
func registerWarp(country string) (*warpAccount, error) {
	warpMu.Lock()
	defer warpMu.Unlock()

	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	pubB64 := base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes())
	privB64 := base64.StdEncoding.EncodeToString(priv.Bytes())

	body, _ := json.Marshal(map[string]string{
		"key":           pubB64,
		"install_id":    "",
		"fcm_token":     "",
		"tos":           time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"model":         "PC",
		"serial_number": "",
		"locale":        "zh_CN",
		"type":          "Android",
	})
	c := httpClientVia(userProxy(), 20*time.Second)
	req, _ := http.NewRequest("POST", warpRegisterURL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "okhttp/3.12.1")
	req.Header.Set("CF-Client-Version", "a-6.10-2158")
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("注册请求没发出去：%w（检查代理设置/网络）", err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Cloudflare 拒绝注册（HTTP %d），稍后再试或换个辅助节点", resp.StatusCode)
	}
	var r struct {
		Config struct {
			ClientID string `json:"client_id"`
			Peers    []struct {
				PublicKey string `json:"public_key"`
			} `json:"peers"`
			Interface struct {
				Addresses struct {
					V4 string `json:"v4"`
					V6 string `json:"v6"`
				} `json:"addresses"`
			} `json:"interface"`
		} `json:"config"`
	}
	if json.Unmarshal(rb, &r) != nil || len(r.Config.Peers) == 0 || r.Config.Peers[0].PublicKey == "" {
		return nil, fmt.Errorf("注册响应看不懂，Cloudflare 可能改了接口")
	}
	reserved := []int{0, 0, 0}
	if raw, err := base64.StdEncoding.DecodeString(r.Config.ClientID); err == nil && len(raw) >= 3 {
		reserved = []int{int(raw[0]), int(raw[1]), int(raw[2])}
	}
	loc, _, _ := channelExitLoc() // 注册通道实际出口，查不到不拦
	a := &warpAccount{
		PrivateKey: privB64,
		PublicKey:  r.Config.Peers[0].PublicKey,
		Reserved:   reserved,
		IPv4:       r.Config.Interface.Addresses.V4,
		IPv6:       r.Config.Interface.Addresses.V6,
		Country:    strings.ToUpper(strings.TrimSpace(country)),
		RegLoc:     loc,
		CreatedAt:  time.Now().Format("2006-01-02 15:04"),
	}
	if err := saveWarp(a); err != nil {
		return nil, err
	}
	logf("WARP 保底节点已生成（注册通道出口 %s）", locOrUnknown(loc))
	return a, nil
}

func locOrUnknown(loc string) string {
	if loc == "" {
		return "未知"
	}
	return loc
}

func countryLabel(code string) string {
	names := map[string]string{
		"JP": "日本", "KR": "韩国", "US": "美国", "SG": "新加坡",
		"HK": "香港", "TW": "台湾", "GB": "英国", "DE": "德国",
		"FR": "法国", "NL": "荷兰", "AU": "澳大利亚", "CA": "加拿大",
		"IN": "印度", "CN": "中国",
	}
	if n, ok := names[code]; ok {
		return n
	}
	return code
}

// warpNodes 生成订阅里的 WARP 保底节点（端点变体各一条）。
// Link 用 wireguard:// 形式，Clash 侧由 linkToClash 转 mihomo 格式。
func warpNodes() []*Node {
	a := loadWarp()
	if a == nil {
		return nil
	}
	label := "🛡️ WARP保底"
	var out []*Node
	for _, ep := range warpEndpoints {
		q := url.Values{}
		q.Set("publickey", a.PublicKey)
		q.Set("reserved", fmt.Sprintf("%d,%d,%d", a.Reserved[0], a.Reserved[1], a.Reserved[2]))
		addr := a.IPv4
		if a.IPv6 != "" {
			addr += "," + a.IPv6
		}
		q.Set("address", addr)
		q.Set("mtu", "1280")
		q.Set("dns", strings.Join(warpDNSList, ","))
		name := label + "（" + ep.Tag + "）"
		link := fmt.Sprintf("wireguard://%s@%s:%d?%s#%s",
			url.QueryEscape(a.PrivateKey), ep.Host, ep.Port, q.Encode(), url.QueryEscape(name))
		out = append(out, &Node{
			Protocol: "wireguard", Server: ep.Host, Port: fmt.Sprint(ep.Port),
			Link: link, Name: name, V2N: true, Source: "自生成保底",
		})
	}
	return out
}

// warpStatus 面板展示用状态（不含私钥）。
func warpStatus() map[string]any {
	a := loadWarp()
	if a == nil {
		return map[string]any{"exists": false}
	}
	return map[string]any{
		"exists": true, "country": a.Country, "reg_loc": a.RegLoc,
		"reg_loc_label": countryLabel(a.RegLoc), "created_at": a.CreatedAt,
		"nodes": len(warpEndpoints),
	}
}
