package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRegisterWarpAndNodes(t *testing.T) {
	withTempPortState(t)
	// 假 Cloudflare 注册接口 + 假出口自查
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if body["key"] == "" {
			t.Error("注册请求缺公钥")
		}
		clientID := base64.StdEncoding.EncodeToString([]byte{1, 2, 3})
		json.NewEncoder(w).Encode(map[string]any{
			"config": map[string]any{
				"client_id": clientID,
				"peers":     []map[string]any{{"public_key": "peerpubkey="}},
				"interface": map[string]any{"addresses": map[string]string{
					"v4": "172.16.0.2", "v6": "2606:4700:110::2"}},
			},
		})
	}))
	defer reg.Close()
	trace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ip=203.0.113.9\nloc=JP\n"))
	}))
	defer trace.Close()
	oldReg, oldTrace := warpRegisterURL, warpTraceURL
	warpRegisterURL, warpTraceURL = reg.URL, trace.URL
	defer func() { warpRegisterURL, warpTraceURL = oldReg, oldTrace }()

	a, err := registerWarp("JP")
	if err != nil {
		t.Fatal(err)
	}
	if a.RegLoc != "JP" || a.Reserved[0] != 1 || a.IPv4 != "172.16.0.2" {
		t.Fatalf("注册结果不对：%+v", a)
	}
	nodes := warpNodes()
	if len(nodes) != len(warpEndpoints) {
		t.Fatalf("保底节点数 = %d，想要 %d", len(nodes), len(warpEndpoints))
	}
	if strings.Contains(nodes[0].Name, "日本") {
		t.Fatalf("节点名不许标注册国家误导出口：%s", nodes[0].Name)
	}
	// Clash YAML 必须含 wireguard 全字段 + 全部常用 DNS
	yaml := buildClashYAML(nodes)
	for _, want := range []string{"WARP保底", "type: wireguard", "private-key:", "public-key: peerpubkey=",
		"reserved:", "ip: 172.16.0.2", "remote-dns-resolve: true",
		"1.1.1.1", "223.5.5.5", "119.29.29.29"} {
		if !strings.Contains(yaml, want) {
			t.Fatalf("Clash YAML 缺 %q\n%s", want, yaml)
		}
	}
	if strings.Count(yaml, "WARP保底") < 5 {
		t.Fatalf("应有专门 WARP 分组并挂进节点选择\n%s", yaml)
	}
	// 状态接口不许带私钥
	st, _ := json.Marshal(warpStatus())
	if strings.Contains(string(st), a.PrivateKey) {
		t.Fatal("warpStatus 泄露私钥")
	}
	// 删除后节点消失
	deleteWarp()
	if warpNodes() != nil {
		t.Fatal("删除后不应再有保底节点")
	}
}
