package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const panelPort = 8765
const appMark = "freenodepanel"

// serviceVersion 服务自检版本：每次发布递增，启动器靠它识别并拒绝复用旧后台
const serviceVersion = 20

var (
	tokenMu  sync.RWMutex
	subToken string
)

func currentToken() string {
	tokenMu.RLock()
	defer tokenMu.RUnlock()
	return subToken
}

func saveTokenFile(t string) {
	b, _ := json.Marshal(map[string]string{"token": t})
	os.WriteFile(filepath.Join(dataDir, "sub.json"), b, 0o644)
}

func loadToken() string {
	p := filepath.Join(dataDir, "sub.json")
	if b, err := os.ReadFile(p); err == nil {
		var j map[string]any
		if json.Unmarshal(b, &j) == nil && strOf(j["token"]) != "" {
			t := strOf(j["token"])
			tokenMu.Lock()
			subToken = t
			tokenMu.Unlock()
			return t
		}
	}
	t := randToken()
	tokenMu.Lock()
	subToken = t
	tokenMu.Unlock()
	saveTokenFile(t)
	return t
}

// resetToken 生成新密钥并落盘，旧订阅地址随即失效（面板上的「重置订阅密钥」按钮用）
func resetToken() string {
	t := randToken()
	tokenMu.Lock()
	subToken = t
	tokenMu.Unlock()
	saveTokenFile(t)
	return t
}

func subURL() string { return fmt.Sprintf("http://127.0.0.1:%d/sub/%s", currentPort(), currentToken()) }

// listenAddr 服务监听地址。默认只监听本机（127.0.0.1），面板和订阅只
// 能本机访问，这是最安全的默认。
// VPS / 软路由托管时设 FNP_LISTEN=0.0.0.0:8765（或具体内网地址）才
// 对外监听：面板里的订阅地址会自动跟随你打开面板时用的主机名，
// 不用手动改地址。注意：面板的操作接口（删除源、重置密钥、退出等）
// 没有登录保护，对外监听务必只放在可信内网，或用防火墙/反代挡住，
// 不要直接暴露到公网。
func listenAddr() string {
	if a := strings.TrimSpace(os.Getenv("FNP_LISTEN")); a != "" {
		if !strings.Contains(a, ":") {
			a += fmt.Sprintf(":%d", currentPort())
		}
		return a
	}
	return fmt.Sprintf("127.0.0.1:%d", currentPort())
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	b, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	w.Write(b)
}

func buildSubV2ray() string {
	nodes, _ := aggregateNodes(true)
	nodes = sortByLatency(nodes)
	var links []string
	for _, n := range nodes {
		links = append(links, n.Link)
	}
	return base64.StdEncoding.EncodeToString([]byte(strings.Join(links, "\n")))
}

func statusCounts() (int, map[string]int) {
	nodes, _ := aggregateNodes(true)
	counts := map[string]int{}
	for _, n := range nodes {
		counts[n.Protocol]++
	}
	return len(nodes), counts
}

func serveMain() int {
	if err := initDirs(); err != nil {
		fmt.Println("初始化数据目录失败：", err)
		return 1
	}
	installAndroidDNS() // 安卓模式下先装好 DNS 解析器再做任何拉取/测活；桌面版自动跳过
	loadToken()
	// 安卓版端口可变（#16）：先把端口绑好（被占自动顺延、实际端口落盘），
	// 壳 App 才找得到真正的面板；电脑版不走这里，固定 8765。
	var androidLn net.Listener
	if androidMode() && strings.TrimSpace(os.Getenv("FNP_LISTEN")) == "" {
		ln, err := bindAndroidPort()
		if err != nil {
			logf("面板端口绑定失败：%v", err)
			return 1
		}
		androidLn = ln
	}
	startUpdateChecker()
	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		total, counts := statusCounts()
		stateMu.Lock()
		sr, er := slotsRefreshing, extRefreshing
		stateMu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		html := statusHTML
		html = strings.ReplaceAll(html, "{{SUB}}", subURL())
		html = strings.ReplaceAll(html, "{{TOTAL}}", fmt.Sprint(total))
		html = strings.ReplaceAll(html, "{{VLESS}}", fmt.Sprint(counts["vless"]))
		html = strings.ReplaceAll(html, "{{VMESS}}", fmt.Sprint(counts["vmess"]))
		html = strings.ReplaceAll(html, "{{TROJAN}}", fmt.Sprint(counts["trojan"]))
		html = strings.ReplaceAll(html, "{{SS}}", fmt.Sprint(counts["ss"]))
		html = strings.ReplaceAll(html, "{{HY2}}", fmt.Sprint(counts["hysteria2"]))
		html = strings.ReplaceAll(html, "{{SR}}", fmt.Sprint(sr))
		html = strings.ReplaceAll(html, "{{ER}}", fmt.Sprint(er))
		w.Write([]byte(html))
	})

	mux.HandleFunc("/api/tools", func(w http.ResponseWriter, r *http.Request) {
		stateMu.Lock()
		sr, er := slotsRefreshing, extRefreshing
		stateMu.Unlock()
		total, _ := statusCounts()
		m := map[string]any{
			"app": appMark, "version": serviceVersion, "sub_url": subURL(), "port": currentPort(),
			"slots_refreshing": sr, "ext_refreshing": er, "total": total,
			"release": releaseVersion,
		}
		if latest := updateAvailable(); latest != "" {
			m["update_available"] = latest
			m["release_url"] = releasesLatest
		}
		writeJSON(w, 200, m)
	})

	mux.HandleFunc("/api/diag", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"text": buildDiagText()})
	})

	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		total, counts := statusCounts()
		stateMu.Lock()
		sr, er := slotsRefreshing, extRefreshing
		se := slotsErrors
		sp, ep := slotsProgress, extProgress
		stateMu.Unlock()
		writeJSON(w, 200, map[string]any{
			"app": appMark, "total": total, "counts": counts,
			"slots_refreshing": sr, "ext_refreshing": er, "slots_errors": se,
			"slots_progress": progressJSON(sp), "ext_progress": progressJSON(ep),
		})
	})

	mux.HandleFunc("/api/ext", func(w http.ResponseWriter, r *http.Request) {
		var items []map[string]any
		stateMu.Lock()
		er := extRefreshing
		errs := extErrors
		attempts := extAttempt
		stateMu.Unlock()
		for _, src := range extSources {
			it := map[string]any{"key": src.Key, "label": src.Label, "fetched": nil,
				"total": nil, "tcp": 0, "tcp_alive": 0, "hy1": 0, "hy2": 0, "keep": 0,
				"failed_at": nil, "error": nil}
			if c := readExtCache(src.Key); c != nil {
				it["fetched"] = c.Fetched
				it["total"] = c.Total
				it["tcp"] = c.TCP
				it["tcp_alive"] = c.TCPAlive
				it["hy1"] = c.Hy1
				it["hy2"] = c.Hy2
				it["keep"] = c.Keep
			}
			if e, ok := errs[src.Key]; ok {
				it["error"] = e
			}
			if t, ok := attempts[src.Key]; ok {
				it["failed_at"] = t.Format("15:04")
			}
			items = append(items, it)
		}
		for _, cs := range loadCustomSources() {
			it := map[string]any{"key": cs.key(), "label": cs.label(), "custom": true, "id": cs.ID, "url": cs.URL,
				"fetched": nil, "total": nil, "tcp": 0, "tcp_alive": 0, "hy1": 0, "hy2": 0, "keep": 0,
				"failed_at": nil, "error": nil}
			if c := readExtCache(cs.key()); c != nil {
				it["fetched"] = c.Fetched
				it["total"] = c.Total
				it["tcp"] = c.TCP
				it["tcp_alive"] = c.TCPAlive
				it["hy1"] = c.Hy1
				it["hy2"] = c.Hy2
				it["keep"] = c.Keep
			}
			if e, ok := errs[cs.key()]; ok {
				it["error"] = e
			}
			if t, ok := attempts[cs.key()]; ok {
				it["failed_at"] = t.Format("15:04")
			}
			items = append(items, it)
		}
		writeJSON(w, 200, map[string]any{"ext": items, "refreshing": er,
			"keep_tcp": extKeepTCP, "keep_hy1": extKeepHy1, "keep_hy2": extKeepHy2,
			"proxy_cfg": userProxy()})
	})

	mux.HandleFunc("/api/nodes", func(w http.ResponseWriter, r *http.Request) {
		nodes, _ := aggregateNodes(false)
		items := make([]map[string]any, 0, len(nodes))
		v2n := 0
		for _, n := range nodes {
			if n.V2N {
				v2n++
			}
			items = append(items, map[string]any{
				"name": n.Name, "protocol": n.Protocol, "server": n.Server,
				"port": n.Port, "link": n.Link, "v2n": n.V2N, "source": n.Source,
				"ms": n.Ms,
			})
		}
		writeJSON(w, 200, map[string]any{"total": len(nodes), "v2n_total": v2n, "nodes": items})
	})

	mux.HandleFunc("/api/fetch_all", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"error": "POST only"})
			return
		}
		if !tryStartSlots() {
			writeJSON(w, 200, map[string]any{"ok": true, "hint": "已在刷新中"})
			return
		}
		// 后台刷新，面板轮询 /api/status 显示进度，页面不用等、也不用盯黑窗口
		go func() {
			_, errs := refreshSlotsSync()
			endSlots(errs)
		}()
		writeJSON(w, 200, map[string]any{"ok": true, "hint": "已开始后台刷新"})
	})

	mux.HandleFunc("/api/ext_refresh", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"error": "POST only"})
			return
		}
		if !tryStartExt() {
			writeJSON(w, 200, map[string]any{"ok": true, "hint": "已在刷新中"})
			return
		}
		go func() {
			defer endExt()
			refreshExtAllSync()
		}()
		writeJSON(w, 200, map[string]any{"ok": true, "hint": "后台刷新中，TCP 节点要真握手测活，通常一分多钟"})
	})

	mux.HandleFunc("/api/custom_add", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"error": "POST only"})
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		name := strings.TrimSpace(strOf(body["name"]))
		u := strings.TrimSpace(strOf(body["url"]))
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "地址要以 http:// 或 https:// 开头"})
			return
		}
		if len([]rune(name)) > 30 {
			name = string([]rune(name)[:30])
		}
		customMu.Lock()
		list := loadCustomSources()
		for _, cs := range list {
			if cs.URL == u {
				customMu.Unlock()
				writeJSON(w, 200, map[string]any{"ok": false, "error": "这个地址已经添加过了"})
				return
			}
		}
		if len(list) >= 20 {
			customMu.Unlock()
			writeJSON(w, 200, map[string]any{"ok": false, "error": "最多添加 20 个自定义源"})
			return
		}
		id := randToken()
		if len(id) > 10 {
			id = id[:10]
		}
		list = append(list, customSource{ID: id, Name: name, URL: u, Added: time.Now().Format("2006-01-02 15:04")})
		saveCustomSources(list)
		customMu.Unlock()
		// 立刻后台刷新一遍，新源马上就能出节点
		if tryStartExt() {
			go func() {
				defer endExt()
				refreshExtAllSync()
			}()
		}
		writeJSON(w, 200, map[string]any{"ok": true, "hint": "已添加，正在后台拉取并测活，约 1-2 分钟后出节点"})
	})

	mux.HandleFunc("/api/custom_delete", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"error": "POST only"})
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if !deleteCustomSource(strOf(body["id"])) {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "没找到这个源"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "hint": "已删除"})
	})

	mux.HandleFunc("/api/clash.yaml", func(w http.ResponseWriter, r *http.Request) {
		// 给 Clash Verge 的下载器绕路用：面板直接下发 YAML 文件，Verge 里以本地文件导入
		nodes, _ := aggregateNodes(false)
		w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''%E5%85%8D%E8%B4%B9%E5%85%AC%E7%9B%8A%E8%8A%82%E7%82%B9.yaml")
		w.Write([]byte(buildClashYAML(nodes)))
	})

	mux.HandleFunc("/api/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"error": "POST only"})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "hint": "后台服务即将退出"})
		go func() {
			time.Sleep(500 * time.Millisecond)
			logf("收到面板退出请求，后台服务退出")
			exitService()
		}()
	})

	mux.HandleFunc("/api/reset_token", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"error": "POST only"})
			return
		}
		resetToken()
		logf("订阅密钥已重置，旧地址失效")
		writeJSON(w, 200, map[string]any{"ok": true, "sub_url": subURL(), "hint": "已生成新订阅地址，旧地址立即作废"})
	})

	// 面板手动改端口（仅安卓版，#16）：保存期望端口，重启 App 生效
	mux.HandleFunc("/api/port", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"error": "POST only"})
			return
		}
		if !androidMode() {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "电脑版端口固定 8765，不用改"})
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		p := 0
		if f, ok := body["port"].(float64); ok {
			p = int(f)
		}
		if err := saveDesiredPort(p); err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		logf("面板端口已改为 %d，重启 App 后生效", p)
		writeJSON(w, 200, map[string]any{"ok": true, "port": p, "hint": fmt.Sprintf("已保存端口 %d。关掉 App 再重新打开就生效，生效后记得去客户端把订阅地址换成面板里新的。", p)})
	})

	// 使用条款同意门：首次打开面板须同意，同意记录存本机
	mux.HandleFunc("/api/terms", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"agreed": termsAgreed(), "text": termsText})
	})
	mux.HandleFunc("/api/terms_agree", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"error": "POST only"})
			return
		}
		if err := agreeTerms(); err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	// WARP 保底节点：状态 / 注册通道出口自查 / 生成 / 删除
	mux.HandleFunc("/api/warp_status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, warpStatus())
	})
	mux.HandleFunc("/api/warp_channel", func(w http.ResponseWriter, r *http.Request) {
		loc, ip, err := channelExitLoc()
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "查不到当前出口：" + err.Error()})
			return
		}
		// IP 只给打码版，面板截图不泄露完整出口
		masked := ip
		if i := strings.LastIndex(ip, "."); i > 0 {
			masked = ip[:i] + ".*"
		} else if len(ip) > 12 {
			masked = ip[:12] + "…"
		}
		writeJSON(w, 200, map[string]any{"ok": true, "loc": loc, "label": countryLabel(loc), "ip": masked, "via_proxy": userProxy() != ""})
	})
	mux.HandleFunc("/api/warp_register", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"error": "POST only"})
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		a, err := registerWarp(strOf(body["country"]))
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "reg_loc": a.RegLoc, "label": countryLabel(a.RegLoc),
			"hint": "WARP 保底节点已生成并加入订阅。去客户端更新订阅，就能看到「🛡️ WARP保底」节点。"})
	})
	mux.HandleFunc("/api/warp_delete", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"error": "POST only"})
			return
		}
		deleteWarp()
		logf("WARP 保底节点已删除")
		writeJSON(w, 200, map[string]any{"ok": true, "hint": "已删除 WARP 保底节点，更新订阅后消失。"})
	})

	mux.HandleFunc("/api/proxy", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"error": "POST only"})
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		p := strings.TrimSpace(strOf(body["proxy"]))
		if p != "" && !strings.Contains(p, "://") {
			p = "http://" + p
		}
		if p != "" {
			if !strings.HasPrefix(p, "http://") && !strings.HasPrefix(p, "https://") {
				writeJSON(w, 200, map[string]any{"ok": false, "error": "只支持 HTTP 代理，格式如 http://127.0.0.1:7890"})
				return
			}
			if strings.Contains(p, fmt.Sprintf(":%d", currentPort())) {
				writeJSON(w, 200, map[string]any{"ok": false, "error": "这是面板自己的端口，不能填"})
				return
			}
		}
		setUserProxy(p)
		writeJSON(w, 200, map[string]any{"ok": true, "hint": "已保存"})
	})

	mux.HandleFunc("/sub", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(403)
		w.Write([]byte("订阅地址无效：请打开启动器或状态页复制带密钥的订阅地址（老地址已停用）"))
	})
	mux.HandleFunc("/sub/", func(w http.ResponseWriter, r *http.Request) {
		given := strings.Trim(strings.TrimPrefix(r.URL.Path, "/sub/"), "/")
		if given != currentToken() {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(403)
			w.Write([]byte("订阅地址无效：请打开启动器或状态页复制带密钥的订阅地址（老地址已停用）"))
			return
		}
		ua := strings.ToLower(r.UserAgent())
		if strings.Contains(ua, "clash") || strings.Contains(ua, "mihomo") {
			nodes, _ := aggregateNodes(false)
			w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
			w.Write([]byte(buildClashYAML(nodes)))
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte(buildSubV2ray()))
	})

	// 后台定时刷新：每 3 小时把全部源再更新一遍，后台一直开着也不会用到过期节点
	go func() {
		t := time.NewTicker(3 * time.Hour)
		defer t.Stop()
		for range t.C {
			if tryStartSlots() {
				_, errs := refreshSlotsSync()
				endSlots(errs)
			}
			if tryStartExt() {
				refreshExtAllSync()
				endExt()
			}
			logf("定时刷新完成")
		}
	}()

	// 启动即自动刷新一遍全部源（后台进行）：保证每次打开用的都是新节点
	go func() {
		if tryStartSlots() {
			_, errs := refreshSlotsSync()
			endSlots(errs)
		}
		if tryStartExt() {
			refreshExtAllSync()
			endExt()
		}
		logf("启动自动刷新完成")
	}()

	addr := listenAddr()
	logf("后台服务启动 -> http://%s/sub/****（密钥不记日志）", addr)
	srv := &http.Server{Addr: addr, Handler: mux}
	serve := serveWithTray
	if androidLn != nil {
		serve = func(s *http.Server) error { return s.Serve(androidLn) }
	}
	if err := serve(srv); err != nil {
		logf("服务退出：%v", err)
		return 1
	}
	return 0
}

const statusHTML = `<!DOCTYPE html>
<html lang="zh-CN"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>免费公益节点面板</title>
<style>
body{font-family:"Microsoft YaHei",system-ui,sans-serif;background:#f3f5fb;color:#172033;margin:0}
.wrap{max-width:920px;margin:0 auto;padding:22px 14px 40px}
.card{background:#fff;border-radius:14px;padding:18px 20px;margin-top:14px;box-shadow:0 4px 16px rgba(20,30,60,.07)}
h1{font-size:22px;margin:0}h2{font-size:16px;margin:0 0 10px}
code{background:#eef2ff;padding:9px 11px;border-radius:8px;display:block;word-break:break-all;margin:8px 0;font-size:14px}
button{border:0;border-radius:9px;padding:9px 15px;font-weight:700;cursor:pointer;background:#2563eb;color:#fff;margin:4px 6px 4px 0}
button.gray{background:#eef1f7;color:#24314f}button.small{padding:4px 10px;font-size:12px}
.tip{color:#5b6478;font-size:13.5px;line-height:1.7}
input{padding:9px;border:2px solid #dbe2f0;border-radius:9px}
#banner{border-radius:12px;padding:12px 16px;margin-top:14px;font-weight:700;display:none}
#banner.busy{display:block;background:#fff7e5;color:#8a5a00;border:1px solid #f2d492}
#banner.done{display:block;background:#e9f9ee;color:#137333;border:1px solid #a9dfbb}
.ext{border-top:1px dashed #e2e7f2;padding:8px 0;font-size:14px;line-height:1.8}
.src{font-weight:700;margin:14px 0 6px;color:#24314f}
.node{display:flex;align-items:center;gap:8px;padding:6px 0;border-top:1px solid #f0f2f8;font-size:13.5px;flex-wrap:wrap}
.badge{background:#eef2ff;border-radius:6px;padding:2px 8px;font-size:12px;font-weight:700}
.addr{color:#5b6478;word-break:break-all}
</style></head>
<body><div class="wrap">
<h1>🚀 免费公益节点面板</h1>
<p class="tip">服务在后台无窗口运行，你只管用这个页面操作。每次双击程序都会自动把全部内置源刷新一遍，本页会自动显示进度，刷新时不用等、可以先干别的。</p>
<div id="banner"></div>
<div id="toast" style="display:none;position:fixed;left:50%;transform:translateX(-50%);bottom:22px;z-index:99;max-width:92vw;border-radius:12px;padding:12px 18px;font-weight:700;background:#172033;color:#fff;box-shadow:0 8px 24px rgba(0,0,0,.35)"></div>
<div id="ubanner" style="display:none"></div>
<div id="termsMask" style="display:none;position:fixed;inset:0;background:rgba(10,16,32,.62);z-index:100;align-items:center;justify-content:center;padding:18px">
<div style="background:#fff;border-radius:16px;max-width:520px;width:100%;padding:24px;box-shadow:0 18px 50px rgba(0,0,0,.35)">
<h2 style="margin:0 0 12px">📜 使用条款</h2>
<p class="tip" id="termsText" style="font-size:15px"></p>
<p class="tip">点「同意并继续」即表示你已阅读并同意以上条款；不同意请关闭本页并删除本工具。</p>
<button onclick="agreeTerms()" style="width:100%;padding:13px;font-size:16px">同意并继续</button>
</div></div>
<div class="card"><h2>订阅地址（v2rayN / Clash / 手机客户端通用，格式自动适配）</h2>
<code id="sub">{{SUB}}</code>
<button onclick="cp(currentSub(),this)">复制订阅地址</button>
<button class="gray" id="eyeBtn" onclick="toggleEye()">👁 显示完整地址</button>
<button class="gray" onclick="resetKey(this)">🔑 重置订阅密钥</button>
<a href="/api/clash.yaml" download><button type="button" class="gray">⬇ 下载 Clash 配置文件</button></a>
<a id="clashImport" href="#"><button type="button" id="clashImportBtn">⚡ 一键导入 Clash Verge</button></a>
<p class="tip">🔒 不要在 VPN / 节点软件里输入账号密码：正规节点工具不会向你要账号密码，遇到要输的页面一律关掉。</p>
<p class="tip">地址默认打码显示（录屏、截图都不会泄露），点小眼睛才显示完整地址；复制按钮复制的是完整地址。地址带访问密钥，只填你自己的客户端，别外传。点「重置订阅密钥」会生成新地址、旧地址立即作废，客户端里记得换成新地址。电脑关机或后台被停掉时，订阅更新不了，节点还能用缓存顶一阵。Clash Verge 里更新订阅报 502 之类的错时，点上面「⬇ 下载 Clash 配置文件」，在 Verge 订阅页点「新建」选「本地」导入这个文件，节点完全一样。装了 Clash Verge 的话，也可以直接点「⚡ 一键导入 Clash Verge」自动打开 Verge 导入；点了没反应说明 Verge 没装或没启动，用复制地址手动导入即可。</p></div>
<div class="card"><h2>节点总览</h2>
<p id="stats">加载中…</p>
<button onclick="post('/api/fetch_all')">🔄 刷新免费公益节点池</button>
<button onclick="post('/api/ext_refresh')">🌐 更新外部源并测活</button>
<button class="gray" onclick="shutdownSvc(this)">⏹ 退出后台</button>
<button class="gray" onclick="copyDiag(this)">📋 复制诊断信息</button>
<p class="tip" id="rstatus"></p>
<p class="tip">遇到问题时点「📋 复制诊断信息」，把内容粘贴到 GitHub Issue 或发给作者，定位最快（不含订阅地址和密钥）。</p>
<p class="tip">拉不到源时，可填你正在运行的代理再刷新，如 http://127.0.0.1:10808 或 http://127.0.0.1:7890：</p>
<input id="px" style="width:60%" placeholder="留空 = 直连+镜像">
<button class="gray" onclick="saveProxy()">保存代理设置</button>
<details id="portBox" style="display:none;margin-top:10px">
<summary style="cursor:pointer;font-weight:700">⚙️ 面板端口设置（一般不用改）</summary>
<p class="tip" id="portTip">当前端口就是订阅地址里的数字。默认 8765 被别的程序占用时，App 会自动换一个空闲端口并记住，不用你管。想自己指定就填一个 1024–65535 的数字保存，关掉 App 重新打开生效；生效后订阅地址会变，记得去客户端换成面板里新的。</p>
<input id="portIn" type="number" min="1024" max="65535" style="width:140px" placeholder="如 8765">
<button class="gray" onclick="savePort()">保存端口</button>
</details>
</div>
<div class="card"><h2>🛡️ WARP 保底节点（自生成）</h2>
<p class="tip" id="warpStatus">加载中…</p>
<p class="tip">外部节点源全挂时，订阅里永远有这条自己生成的 WARP 节点（WireGuard，常用 DNS 已全部配上）。密钥只存在你自己设备上，订阅地址里含密钥、别外传。</p>
<p class="tip">出口国家由 Cloudflare 按你实际接入地分配，选不了（已实测：借别国节点注册，断开后出口会被拉回本国）。点生成报错时，先在客户端连个能用的节点、把本地端口填到上面代理设置再生成——注册那一下经那个节点，生成完流量只走 WARP。</p>
<button onclick="warpRegister(this)">⚡ 生成 WARP 保底节点</button>
<button class="gray" onclick="warpChannel(this)">查注册通道出口</button>
<button class="gray" onclick="warpDelete(this)">删除保底节点</button>
<p class="tip" id="warpMsg"></p>
</div>
<div class="card"><h2>外部公共源（自动测活后保留）</h2><div id="extlist">加载中…</div></div>
<div class="card"><h2>自定义源（自己添加的订阅 / 节点列表）</h2>
<div id="cuslist">加载中…</div>
<p class="tip">在网上看到的订阅链接、或者每行一条节点链接的列表地址，都可以加进来：它会和内置源一起，在每次打开时自动更新、测活、去重，合并进上面同一个订阅地址。支持 base64 订阅和纯文本链接列表；Clash 专用的 YAML 订阅请先转换成 v2ray 格式再添加。</p>
<input id="cusName" style="width:26%" placeholder="名称（可不填）">
<input id="cusUrl" style="width:50%" placeholder="粘贴订阅链接 / 列表地址（http:// 或 https://）">
<button onclick="addCustom()">➕ 添加源</button>
</div>
<div class="card"><h2>⚠️ 公共节点使用注意事项</h2>
<ul class="tip" style="margin:0;padding-left:20px;line-height:1.95">
<li>公共节点是陌生人运营的服务器，你的流量要经过它：<b>不要用它登录重要账号</b>（网银、支付、主邮箱、社交主账号），不要在上面输密码、做转账支付。</li>
<li>浏览器提示「证书不安全 / 连接不是私密连接」时，<b>千万不要点继续访问</b>，关掉页面换一个节点。</li>
<li>不要用公共节点传公司文件、合同、私密照片等敏感内容；重要的事用你自己付费可信的机场或自建节点。</li>
<li>免费节点随时可能失效、变慢，个别还会弹广告：遇到要求安装证书、下载软件、输入账号密码的页面，一律关闭，不要理会。</li>
<li>重要账号都开启两步验证；公共节点单独用一个订阅分组，和付费机场分开，别混在一起自动切换。</li>
<li>重要场合（会议、考试、抢购）提前备好付费或自建的备用线路，不要只依赖免费节点。</li>
<li>只用于访问公开信息和学习交流，遵守当地法律法规，以及公司 / 学校的网络使用规定。</li>
</ul></div>
<div class="card"><h2>全部线路（已去重）<button class="small gray" id="nodesBtn" style="float:right" onclick="toggleNodes()">展开查看</button></h2>
<p class="tip">这里是每个节点的明细，一般不用看：订阅地址里已经包含全部节点。只有想单独复制某一条链接（比如发给手机）、或检查某个源贡献了哪些节点时，才需要展开。</p>
<div id="nodesWrap" style="display:none">
<input id="q" style="width:60%" placeholder="按名称 / 地址搜索过滤…" oninput="renderNodes()">
<div id="nodes">加载中…</div>
</div>
</div>
<p class="tip">怎么用：v2rayN 里「订阅 → 添加订阅分组」粘贴上面的地址，更新订阅即可，客户端会定时自己来拉新节点。手机和电脑连同一个 WiFi 时，手机客户端也能填这个地址（把地址里的 127.0.0.1 换成电脑的局域网 IP 不行，本服务只监听本机；手机使用请看说明里的办法）。后台每 3 小时还会自动刷新全部源。</p>
<p class="tip">使用条款：本工具仅供学习交流，下载后请于 24 小时内删除，不得用于任何违法用途，使用后果由使用者自行承担。</p>
</div>
<script>
let NODES=[], wasBusy=false;
let SUBFULL='{{SUB}}', eyeOn=false;
const IS_ANDROID_APP=navigator.userAgent.indexOf('FreeNodePanel-Android')>=0;
if(IS_ANDROID_APP){let pb=document.getElementById('portBox');if(pb){pb.style.display='block';let pi=document.getElementById('portIn');if(pi&&location.port)pi.value=location.port}}
const IMPORT_SCHEME=IS_ANDROID_APP?'flclash://':'clash://';
const IMPORT_LABEL=IS_ANDROID_APP?'⚡ 一键导入 FlClash':'⚡ 一键导入 Clash Verge';
function maskSub(u){let i=u.lastIndexOf('/sub/');return i<0?u:u.slice(0,i+5)+'••••••••••••'}
function currentSub(){
  // VPS/软路由上用服务器地址打开面板时，订阅地址里的主机也要跟过去，
  // 不然复制到的还是 127.0.0.1，别的设备用不了。本机打开时原样不动。
  let h=location.hostname;
  if(h && h!=='127.0.0.1' && h!=='localhost') return SUBFULL.replace('127.0.0.1', h);
  return SUBFULL;
}
// showMsg：页内提示条，代替 alert()。安卓 WebView 没配 WebChromeClient
// 时 alert() 是静默的（点了没反应），页内提示条在所有端都可见。
let msgTimer=null;
function showMsg(t){let m=document.getElementById('toast');if(!m)return;m.style.display='block';m.innerText=t;clearTimeout(msgTimer);msgTimer=setTimeout(function(){m.style.display='none'},5000)}
// armBtn：两步确认，代替 confirm()。安卓 WebView 没配 WebChromeClient
// 时 confirm() 直接返回 false，点了删除/重置/退出会「没有任何反应」
// （issue #12 的根因）。点一下按钮变「再点一次确认…」，4 秒内再点才执行。
function armBtn(btn,txt,fn){if(!btn){fn();return}if(btn.dataset.armed){delete btn.dataset.armed;btn.innerText=btn.dataset.orig||btn.innerText;fn();return}btn.dataset.armed='1';btn.dataset.orig=btn.innerText;btn.innerText=txt;setTimeout(function(){if(btn.dataset.armed){delete btn.dataset.armed;btn.innerText=btn.dataset.orig}},4000)}
function showSub(){document.getElementById('sub').innerText=eyeOn?currentSub():maskSub(currentSub());document.getElementById('eyeBtn').innerText=eyeOn?'🙈 隐藏地址':'👁 显示完整地址';document.getElementById('clashImport').href=IMPORT_SCHEME+'install-config?url='+encodeURIComponent(currentSub())+'&name='+encodeURIComponent('免费公益节点');document.getElementById('clashImportBtn').innerText=IMPORT_LABEL}
function toggleEye(){eyeOn=!eyeOn;showSub()}
function resetKey(btn){armBtn(btn,'再点一次确认重置',function(){fetch('/api/reset_token',{method:'POST',headers:{'Content-Type':'application/json'},body:'{}'}).then(r=>r.json()).then(j=>{if(j.sub_url){SUBFULL=j.sub_url;eyeOn=false;showSub();showMsg('已生成新订阅地址（已自动打码）。旧地址已作废，记得去客户端把订阅地址换成新的。')}else{showMsg(j.error||'重置失败')}}).catch(()=>showMsg('重置失败，请刷新页面重试'))})}
function esc(s){return String(s==null?'':s).replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]))}
function cp(t,btn){navigator.clipboard.writeText(t).then(()=>{let o=btn.innerText;btn.innerText='已复制';setTimeout(()=>btn.innerText=o,1200)})}
function post(u){fetch(u,{method:'POST',headers:{'Content-Type':'application/json'},body:'{}'}).then(()=>setTimeout(refresh,600))}
function savePort(){let v=parseInt(document.getElementById('portIn').value,10);if(!v){showMsg('先填一个端口数字');return}fetch('/api/port',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({port:v})}).then(r=>r.json()).then(j=>showMsg(j.hint||j.error||'已保存')).catch(()=>showMsg('保存失败，请重试'))}
function agreeTerms(){fetch('/api/terms_agree',{method:'POST',headers:{'Content-Type':'application/json'},body:'{}'}).then(r=>r.json()).then(j=>{if(j.ok){document.getElementById('termsMask').style.display='none'}else{showMsg(j.error||'保存失败，请重试')}}).catch(()=>showMsg('保存失败，请重试'))}
fetch('/api/terms').then(r=>r.json()).then(j=>{if(!j.agreed){document.getElementById('termsText').innerText=j.text;document.getElementById('termsMask').style.display='flex'}}).catch(()=>{});
function warpRefresh(){fetch('/api/warp_status').then(r=>r.json()).then(j=>{let el=document.getElementById('warpStatus');if(!el)return;el.innerText=j.exists?('✅ 已生成：'+j.nodes+' 条保底节点在订阅里'+(j.reg_loc?('，注册通道出口 '+j.reg_loc_label+'（'+j.reg_loc+'）'):'')+'，生成于 '+j.created_at+'。重新生成会换新账号、旧节点作废。'):'还没生成。点下面按钮生成一条，源全挂也不怕没节点。'}).catch(()=>{})}
function warpChannel(btn){let el=document.getElementById('warpMsg');el.innerText='正在查当前注册通道出口…';fetch('/api/warp_channel').then(r=>r.json()).then(j=>{el.innerText=j.ok?('当前注册通道出口：'+j.label+'（'+j.loc+'，'+j.ip+'）'+(j.via_proxy?'，经你填的代理':'，直连没走代理')+'。国家对了就点生成。'):('查不到：'+j.error)}).catch(()=>{el.innerText='查询失败，检查网络/代理设置'})}
function warpRegister(btn){armBtn(btn,'再点一次确认生成（旧的作废）',function(){let el=document.getElementById('warpMsg');el.innerText='正在向 Cloudflare 注册…';fetch('/api/warp_register',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({country:''})}).then(r=>r.json()).then(j=>{el.innerText=j.ok?j.hint:('生成失败：'+j.error);warpRefresh();refresh()}).catch(()=>{el.innerText='生成失败，请重试'})})}
function warpDelete(btn){armBtn(btn,'再点一次确认删除',function(){fetch('/api/warp_delete',{method:'POST',headers:{'Content-Type':'application/json'},body:'{}'}).then(r=>r.json()).then(j=>{document.getElementById('warpMsg').innerText=j.hint||'已删除';warpRefresh();refresh()}).catch(()=>{})})}
warpRefresh();
function saveProxy(){fetch('/api/proxy',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({proxy:document.getElementById('px').value})}).then(r=>r.json()).then(j=>showMsg(j.hint||j.error||'已保存'))}
function copyDiag(btn){fetch('/api/diag').then(r=>r.json()).then(j=>{cp(j.text,btn)}).catch(()=>showMsg('获取诊断信息失败，请刷新页面重试'))}
function shutdownSvc(btn){armBtn(btn,'再点一次确认退出',function(){fetch('/api/shutdown',{method:'POST',headers:{'Content-Type':'application/json'},body:'{}'}).then(()=>{document.body.innerHTML='<div style="max-width:640px;margin:90px auto;text-align:center"><h2>后台服务已退出</h2><p class="tip">右下角托盘图标会随之消失。想再用时，双击「免费公益节点面板.exe」即可。</p></div>'}).catch(()=>{})})}
function addCustom(){let name=document.getElementById('cusName').value.trim(),u=document.getElementById('cusUrl').value.trim();if(!u){showMsg('先粘贴订阅链接或列表地址');return}fetch('/api/custom_add',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({name:name,url:u})}).then(r=>r.json()).then(j=>{if(j.ok){document.getElementById('cusUrl').value='';document.getElementById('cusName').value='';showMsg(j.hint||'已添加');setTimeout(refresh,800)}else{showMsg(j.error||'添加失败')}}).catch(()=>showMsg('添加失败，请重试'))}
function delCustom(id,btn){armBtn(btn,'确认删除？',function(){fetch('/api/custom_delete',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({id:id})}).then(r=>r.json()).then(j=>{if(j.ok){refresh()}else{showMsg(j.error||'删除失败')}}).catch(()=>showMsg('删除失败，请重试'))})}
let nodesOpen=false, lastNodesTotal=0;
function toggleNodes(){nodesOpen=!nodesOpen;document.getElementById('nodesWrap').style.display=nodesOpen?'block':'none';updNodesBtn()}
function updNodesBtn(){let b=document.getElementById('nodesBtn');if(nodesOpen){b.innerText='收起'}else{b.innerText='展开查看'+(lastNodesTotal>0?'（共 '+lastNodesTotal+' 条）':'')}}
function renderNodes(){
  let q=document.getElementById('q').value.trim().toLowerCase();
  let html='', lastSrc='__none__', shown=0;
  NODES.forEach((n,i)=>{
    if(q && (n.name+' '+n.server+' '+n.source).toLowerCase().indexOf(q)<0) return;
    shown++;
    if(n.source!==lastSrc){html+='<div class="src">'+esc(n.source||'其他')+'</div>';lastSrc=n.source}
    html+='<div class="node"><span class="badge">'+esc(n.protocol)+'</span><span>'+esc(n.name)+'</span>'+
      '<span class="addr">'+esc(n.server)+':'+esc(n.port)+'</span>'+
      (n.ms?'<span class="addr">⚡'+n.ms+'ms</span>':'')+
      '<span>'+(n.v2n?'v2rayN ✅':'v2rayN ❌（仅 Clash）')+'</span>'+
      (n.link?'<button class="small gray" onclick="cp(NODES['+i+'].link,this)">复制链接</button>':'')+'</div>';
  });
  document.getElementById('nodes').innerHTML = shown? html : '<p class="tip">暂无节点，刷新完成后会自动出现。</p>';
}
function refreshUpd(){
  fetch('/api/tools').then(r=>r.json()).then(j=>{
    let ub=document.getElementById('ubanner');
    if(j.update_available && localStorage.getItem('upd_dismissed')!==j.update_available){
      ub.style.display='block'; ub.className='done';
      ub.innerHTML='🎉 有新版本 '+esc(j.update_available)+' 可用（你现在是 '+esc(j.release||'')+'），<a href="'+esc(j.release_url)+'" target="_blank">点此去 GitHub 下载新版</a>　<button class="small gray" id="updX">忽略此版本</button>';
      document.getElementById('updX').onclick=function(){localStorage.setItem('upd_dismissed',j.update_available);ub.style.display='none'};
    } else { ub.style.display='none' }
  }).catch(()=>{});
}
function refresh(){
  refreshUpd();
  fetch('/api/status').then(r=>r.json()).then(j=>{
    let parts=[]; for(let k in j.counts){parts.push(k+' '+j.counts[k])}
    document.getElementById('stats').innerHTML='订阅里共 <b>'+j.total+'</b> 个节点（v2rayN 口径）：'+esc(parts.join(' · '));
    let busy=j.slots_refreshing||j.ext_refreshing, b=document.getElementById('banner');
    // #11 刷新进度：每路显示「已完成/总数 · 百分比（当前在刷哪一路）」
    let prog=function(p){return p&&p.total? p.done+'/'+p.total+' · '+p.percent+'%'+(p.current?'（'+p.current+'）':''):''};
    let progParts=[];
    if(j.slots_refreshing) progParts.push('节点池 '+prog(j.slots_progress));
    if(j.ext_refreshing) progParts.push('外部源 '+prog(j.ext_progress)+'（约 1-2 分钟）');
    document.getElementById('rstatus').innerText=progParts.length?progParts.join('；')+' 刷新中…':'';
    if(busy){b.className='busy';b.innerText='⏳ 正在后台更新节点 '+progParts.join('；')+'，完成后本页会自动刷新列表，你可以先去用已有的节点。';wasBusy=true}
    else if(wasBusy){b.className='done';b.innerText='✅ 更新完成：现在订阅里共 '+j.total+' 个节点，去客户端点一下「更新订阅」就能用上。';wasBusy=false}
    else{b.className='';b.style.display='none'}
  }).catch(()=>{});
  fetch('/api/ext').then(r=>r.json()).then(j=>{
    if(j.proxy_cfg!==undefined && document.activeElement.id!=='px') document.getElementById('px').value=j.proxy_cfg||'';
    let row=e=>{
      let s='<b>'+esc(e.label)+'</b>：';
      if(e.total!=null){s+='共 '+e.total+' 个 → 留下 <b>'+e.keep+'</b> 个 · '+esc(e.fetched||'')+' 更新'}
      else{s+='暂无缓存，等更新完成'}
      if(e.error){s+=' · <span style="color:#c0392b">最近一次失败：'+esc(e.error)+'</span>'}
      return s;
    };
    document.getElementById('extlist').innerHTML=j.ext.filter(e=>!e.custom).map(e=>'<div class="ext">'+row(e)+'</div>').join('');
    let cus=j.ext.filter(e=>e.custom);
    document.getElementById('cuslist').innerHTML=cus.length?cus.map(e=>'<div class="ext">'+row(e)+' <button class="small gray" onclick="delCustom(\''+e.id+'\',this)">删除</button><br><span class="addr">'+esc(e.url)+'</span></div>').join(''):'<p class="tip">还没有添加自定义源，在下面粘贴地址添加。</p>';
  }).catch(()=>{});
  fetch('/api/nodes').then(r=>r.json()).then(j=>{NODES=j.nodes||[];lastNodesTotal=j.total||0;renderNodes();updNodesBtn()}).catch(()=>{});
}
showSub(); refresh(); setInterval(refresh,4000);
</script>
</body></html>`
