package app.freenodepanel;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.ActivityNotFoundException;
import android.content.DialogInterface;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.PowerManager;
import android.provider.Settings;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.DownloadListener;
import android.webkit.JsPromptResult;
import android.webkit.JsResult;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import java.io.BufferedReader;
import java.io.File;
import java.io.FileOutputStream;
import java.io.FileReader;
import java.io.IOException;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;

public class MainActivity extends Activity {

    private String panelBaseUrl;
    private int panelPort = -1;

    private static final int MAX_POLLS = 40;
    private static final String PREFS = "fnp_shell";
    private static final String KEY_PORT = "panel_port";
    private static final String KEY_BATTERY_PROMPTED = "battery_prompted";

    private final Handler ui = new Handler(Looper.getMainLooper());
    private FrameLayout root;
    private WebView webView;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        root = new FrameLayout(this);
        setContentView(root);
        requestNotificationPermission();
        startFlow();
    }

    private void requestNotificationPermission() {
        if (Build.VERSION.SDK_INT >= 33
                && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
                != PackageManager.PERMISSION_GRANTED) {
            try {
                requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, 1001);
            } catch (Exception ignored) {
            }
        }
    }

    // ---------------- 启动流程 ----------------

    private void startFlow() {
        showLoading("正在启动节点服务…");

        new Thread(new Runnable() {
            @Override
            public void run() {
                try {
                    final int port = choosePort();
                    ui.post(new Runnable() {
                        @Override
                        public void run() {
                            panelPort = port;
                            panelBaseUrl = "http://127.0.0.1:" + port;
                            startPanelService(port);

                            new Thread(new Runnable() {
                                @Override
                                public void run() {
                                    pollUntilReady(0);
                                }
                            }).start();
                        }
                    });
                } catch (IOException e) {
                    final String msg = e.getMessage();
                    ui.post(new Runnable() {
                        @Override
                        public void run() {
                            showError("端口探测失败：" + msg);
                        }
                    });
                }
            }
        }).start();
    }

    /**
     * 端口存储与复用逻辑：
     * 1) 优先读取上次保存的端口；
     * 2) 如果该端口上服务已在运行（HTTP 200），直接复用；
     * 3) 如果该端口当前空闲可绑定（说明上次端口可用且未被占用），也直接复用，不再扫描；
     * 4) 只有保存端口不存在或被其他进程占用时，才重新扫描 1000-8000。
     */
    private int choosePort() throws IOException {
        SharedPreferences sp = getSharedPreferences(PREFS, MODE_PRIVATE);
        int saved = sp.getInt(KEY_PORT, -1);

        if (saved >= 1000 && saved <= 8000) {
            if (probeHttp(saved)) {
                return saved;
            }
            if (PortScanner.isPortAvailable(saved)) {
                return saved;
            }
        }

        int port = PortScanner.findAvailablePort();
        sp.edit().putInt(KEY_PORT, port).apply();
        return port;
    }

    private boolean probeHttp(int port) {
        HttpURLConnection c = null;
        try {
            c = (HttpURLConnection) new URL("http://127.0.0.1:" + port + "/").openConnection();
            c.setConnectTimeout(800);
            c.setReadTimeout(800);
            c.setRequestMethod("GET");
            return c.getResponseCode() == 200;
        } catch (Exception e) {
            return false;
        } finally {
            if (c != null) c.disconnect();
        }
    }

    private void startPanelService(int port) {
        Intent intent = new Intent(this, PanelService.class);
        intent.putExtra("port", port);
        try {
            startForegroundService(intent);
        } catch (Exception e) {
            try {
                startService(intent);
            } catch (Exception ignored) {
            }
        }
    }

    private void pollUntilReady(final int n) {
        if (panelReachable()) {
            ui.post(new Runnable() {
                @Override
                public void run() {
                    showWeb();
                }
            });
            return;
        }
        if (n >= MAX_POLLS) {
            ui.post(new Runnable() {
                @Override
                public void run() {
                    showError("节点服务 20 秒内没有响应。\n可能是启动失败，下面是服务日志的最后部分，可以截图反馈：");
                }
            });
            return;
        }
        try {
            Thread.sleep(500);
        } catch (InterruptedException ignored) {
        }
        pollUntilReady(n + 1);
    }

    private boolean panelReachable() {
        if (panelPort < 1000) return false;
        return probeHttp(panelPort);
    }

    // ---------------- 界面状态 ----------------

    private void showLoading(String text) {
        root.removeAllViews();
        webView = null;
        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setGravity(Gravity.CENTER);
        ProgressBar bar = new ProgressBar(this);
        box.addView(bar);
        TextView tv = new TextView(this);
        tv.setText(text);
        tv.setTextSize(16);
        tv.setGravity(Gravity.CENTER);
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        lp.topMargin = 24;
        box.addView(tv, lp);
        root.addView(box, new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
    }

    private void showError(String text) {
        root.removeAllViews();
        webView = null;
        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        int pad = 32;
        box.setPadding(pad, pad, pad, pad);
        TextView tv = new TextView(this);
        tv.setText(text);
        tv.setTextSize(15);
        box.addView(tv);
        Button retry = new Button(this);
        retry.setText("重试");
        retry.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                startFlow();
            }
        });
        box.addView(retry);
        TextView logTv = new TextView(this);
        logTv.setText(tailOfLog(30));
        logTv.setTextSize(11);
        logTv.setTypeface(android.graphics.Typeface.MONOSPACE);
        ScrollView sc = new ScrollView(this);
        sc.addView(logTv);
        box.addView(sc, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f));
        root.addView(box, new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
    }

    private String tailOfLog(int maxLines) {
        File f = new File(getFilesDir(), "applog.txt");
        File svcLog = new File(getFilesDir(), "server.log");
        StringBuilder sb = new StringBuilder();
        appendTail(sb, f, maxLines);
        appendTail(sb, svcLog, maxLines);
        return sb.length() == 0 ? "（暂无日志）" : sb.toString();
    }

    private void appendTail(StringBuilder sb, File f, int maxLines) {
        if (!f.exists()) return;
        try {
            BufferedReader r = new BufferedReader(new FileReader(f));
            java.util.ArrayList<String> lines = new java.util.ArrayList<String>();
            String line;
            while ((line = r.readLine()) != null) lines.add(line);
            r.close();
            sb.append("—— ").append(f.getName()).append(" ——\n");
            int from = Math.max(0, lines.size() - maxLines);
            for (int i = from; i < lines.size(); i++) sb.append(lines.get(i)).append("\n");
        } catch (IOException ignored) {
        }
    }

    private void showWeb() {
        root.removeAllViews();
        webView = new WebView(this);
        WebSettings s = webView.getSettings();
        s.setUserAgentString(s.getUserAgentString() + " FreeNodePanel-Android");
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setUseWideViewPort(true);
        s.setLoadWithOverviewMode(true);

        webView.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
                String url = request.getUrl().toString();
                return handleUrl(url);
            }

            @Override
            public boolean shouldOverrideUrlLoading(WebView view, String url) {
                return handleUrl(url);
            }

            @Override
            public void onPageFinished(WebView view, String url) {
                injectPortRewriteJs(view);
            }

            @Override
            public void onReceivedError(WebView view, WebResourceRequest request, WebResourceError error) {
                if (request.isForMainFrame()
                        && panelBaseUrl != null
                        && request.getUrl().toString().startsWith(panelBaseUrl)) {
                    showError("后台服务没有在运行（可能已被系统回收，或你刚点了「退出后台」）。\n点下面按钮重新启动：");
                }
            }
        });

        webView.setDownloadListener(new DownloadListener() {
            @Override
            public void onDownloadStart(String url, String userAgent, String contentDisposition,
                                        String mimetype, long contentLength) {
                handleUrl(url);
            }
        });

        webView.setWebChromeClient(new WebChromeClient() {
            @Override
            public boolean onJsAlert(WebView view, String url, String message, final JsResult result) {
                new AlertDialog.Builder(MainActivity.this)
                        .setMessage(message)
                        .setPositiveButton("确定", new DialogInterface.OnClickListener() {
                            @Override
                            public void onClick(DialogInterface d, int w) {
                                result.confirm();
                            }
                        })
                        .setOnCancelListener(new DialogInterface.OnCancelListener() {
                            @Override
                            public void onCancel(DialogInterface d) {
                                result.confirm();
                            }
                        })
                        .show();
                return true;
            }

            @Override
            public boolean onJsConfirm(WebView view, String url, String message, final JsResult result) {
                new AlertDialog.Builder(MainActivity.this)
                        .setMessage(message)
                        .setPositiveButton("确定", new DialogInterface.OnClickListener() {
                            @Override
                            public void onClick(DialogInterface d, int w) {
                                result.confirm();
                            }
                        })
                        .setNegativeButton("取消", new DialogInterface.OnClickListener() {
                            @Override
                            public void onClick(DialogInterface d, int w) {
                                result.cancel();
                            }
                        })
                        .setOnCancelListener(new DialogInterface.OnCancelListener() {
                            @Override
                            public void onCancel(DialogInterface d) {
                                result.cancel();
                            }
                        })
                        .show();
                return true;
            }

            @Override
            public boolean onJsPrompt(WebView view, String url, String message, String defaultValue,
                                      final JsPromptResult result) {
                final android.widget.EditText input = new android.widget.EditText(MainActivity.this);
                input.setText(defaultValue);
                new AlertDialog.Builder(MainActivity.this)
                        .setMessage(message)
                        .setView(input)
                        .setPositiveButton("确定", new DialogInterface.OnClickListener() {
                            @Override
                            public void onClick(DialogInterface d, int w) {
                                result.confirm(input.getText().toString());
                            }
                        })
                        .setNegativeButton("取消", new DialogInterface.OnClickListener() {
                            @Override
                            public void onClick(DialogInterface d, int w) {
                                result.cancel();
                            }
                        })
                        .setOnCancelListener(new DialogInterface.OnCancelListener() {
                            @Override
                            public void onCancel(DialogInterface d) {
                                result.cancel();
                            }
                        })
                        .show();
                return true;
            }
        });

        root.addView(webView, new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));

        webView.loadUrl(panelBaseUrl + "/");
        maybePromptBatteryWhitelist();
    }

    /**
     * 兜底修复：Go 面板内部若硬编码/默认输出 127.0.0.1:8765，
     * 这里在 WebView 层把 8765 重写为当前探测到的动态端口，
     * 同时拦截 fetch 响应和复制操作，确保复制订阅地址得到正确端口。
     */
    private void injectPortRewriteJs(WebView view) {
        if (view == null || panelPort < 1000) return;
        String js = "(function(){" +
                "var oldPort=8765,newPort=" + panelPort + ";" +
                "if(oldPort===newPort)return;" +
                "function fixStr(s){return typeof s==='string'?s.split(':'+oldPort).join(':'+newPort):s;}" +
                "function fixNode(n){" +
                "if(!n)return;" +
                "if(n.nodeType===3){if(n.nodeValue&&n.nodeValue.indexOf(':'+oldPort)!==-1)n.nodeValue=fixStr(n.nodeValue);}" +
                "else if(n.nodeType===1){" +
                "if(n.attributes){for(var i=0;i<n.attributes.length;i++){var a=n.attributes[i];if(a.value&&a.value.indexOf(':'+oldPort)!==-1)a.value=fixStr(a.value);}}" +
                "for(var j=0;j<n.childNodes.length;j++)fixNode(n.childNodes[j]);" +
                "}}" +
                "try{fixNode(document.documentElement);}catch(e){}" +
                "try{var obs=new MutationObserver(function(ms){ms.forEach(function(m){fixNode(m.target);});});" +
                "obs.observe(document.documentElement,{childList:true,subtree:true,characterData:true,attributes:true});}catch(e){}" +
                "try{if(window.fetch){var of=window.fetch;window.fetch=function(){return of.apply(this,arguments).then(function(r){" +
                "var ct=(r.headers&&r.headers.get('content-type'))||'';" +
                "if(ct.indexOf('text')!==-1||ct.indexOf('json')!==-1){return r.clone().text().then(function(t){" +
                "if(t.indexOf(':'+oldPort)!==-1){t=fixStr(t);return new Response(t,{status:r.status,statusText:r.statusText,headers:r.headers});}return r;});}" +
                "return r;});};}}catch(e){}" +
                "try{if(navigator.clipboard&&navigator.clipboard.writeText){var ow=navigator.clipboard.writeText.bind(navigator.clipboard);" +
                "navigator.clipboard.writeText=function(t){return ow(fixStr(t));};}}catch(e){}" +
                "try{var oe=document.execCommand;document.execCommand=function(cmd){if(cmd&&cmd.toLowerCase()==='copy'){" +
                "try{var sel=(window.getSelection?window.getSelection().toString():'');if(sel&&sel.indexOf(':'+oldPort)!==-1){" +
                "var ta=document.createElement('textarea');ta.value=fixStr(sel);ta.style.position='fixed';ta.style.opacity='0';" +
                "document.body.appendChild(ta);ta.select();var ok=oe.call(document,'copy');document.body.removeChild(ta);return ok;}}catch(e){}" +
                "}return oe.apply(document,arguments);};}catch(e){}" +
                "})();";
        view.evaluateJavascript(js, null);
    }

    // ---------------- 电池白名单引导 ----------------

    private void maybePromptBatteryWhitelist() {
        try {
            PowerManager pm = (PowerManager) getSystemService(POWER_SERVICE);
            if (pm == null) return;
            if (pm.isIgnoringBatteryOptimizations(getPackageName())) return;
            SharedPreferences sp = getSharedPreferences(PREFS, MODE_PRIVATE);
            if (sp.getBoolean(KEY_BATTERY_PROMPTED, false)) return;
            sp.edit().putBoolean(KEY_BATTERY_PROMPTED, true).apply();
            new AlertDialog.Builder(this)
                    .setTitle("让订阅不断线")
                    .setMessage("系统可能会在后台停掉节点服务，FlClash / v2rayNG 就会拉不到订阅。\n\n建议把本 App 设为「不限制电量 / 允许后台运行」。")
                    .setPositiveButton("去设置", new DialogInterface.OnClickListener() {
                        @Override
                        public void onClick(DialogInterface d, int w) {
                            openBatterySettings();
                        }
                    })
                    .setNegativeButton("以后再说", null)
                    .show();
        } catch (Exception ignored) {
        }
    }

    private void openBatterySettings() {
        try {
            Intent i = new Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS);
            i.setData(Uri.parse("package:" + getPackageName()));
            startActivity(i);
            return;
        } catch (Exception ignored) {
        }
        try {
            startActivity(new Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS));
        } catch (Exception ignored) {
        }
    }

    private boolean handleUrl(String url) {
        if (url == null) return true;
        if (panelBaseUrl == null) return true;

        if (url.startsWith(panelBaseUrl + "/api/clash.yaml")) {
            downloadClashYaml(url);
            return true;
        }

        if (url.startsWith(panelBaseUrl)
                || url.startsWith("http://127.0.0.1:" + panelPort)
                || url.startsWith("http://localhost:" + panelPort)) {
            return false;
        }

        Uri uri = Uri.parse(url);
        String scheme = uri.getScheme() == null ? "" : uri.getScheme();

        if ("http".equals(scheme) || "https".equals(scheme)) {
            try {
                startActivity(new Intent(Intent.ACTION_VIEW, uri));
            } catch (Exception ignored) {
            }
            return true;
        }

        if ("flclash".equals(scheme) || "clash".equals(scheme) || "clashmeta".equals(scheme)) {
            try {
                startActivity(new Intent(Intent.ACTION_VIEW, uri));
            } catch (ActivityNotFoundException e) {
                Toast.makeText(this,
                        "未检测到 FlClash，请先安装 FlClash，或复制订阅地址手动添加",
                        Toast.LENGTH_LONG).show();
            }
            return true;
        }

        Toast.makeText(this,
                "「一键导入」是给电脑版 Clash 用的。安卓请点面板里的复制按钮复制订阅地址，再到 v2rayNG 里添加订阅。",
                Toast.LENGTH_LONG).show();
        return true;
    }

    private void downloadClashYaml(final String url) {
        Toast.makeText(this, "正在下载 Clash 配置文件…", Toast.LENGTH_SHORT).show();
        new Thread(new Runnable() {
            @Override
            public void run() {
                String result;
                try {
                    HttpURLConnection c = (HttpURLConnection) new URL(url).openConnection();
                    c.setConnectTimeout(5000);
                    c.setReadTimeout(15000);
                    InputStream in = c.getInputStream();
                    File dir = getExternalFilesDir(null);
                    if (dir == null) dir = getFilesDir();
                    File out = new File(dir, "clash.yaml");
                    FileOutputStream fos = new FileOutputStream(out);
                    byte[] buf = new byte[8192];
                    int n;
                    while ((n = in.read(buf)) != -1) fos.write(buf, 0, n);
                    fos.close();
                    in.close();
                    result = "已保存到：" + out.getAbsolutePath();
                } catch (Exception e) {
                    result = "下载失败：" + e.getMessage();
                }
                final String msg = result;
                ui.post(new Runnable() {
                    @Override
                    public void run() {
                        Toast.makeText(MainActivity.this, msg, Toast.LENGTH_LONG).show();
                    }
                });
            }
        }).start();
    }

    // ---------------- 生命周期 ----------------

    @Override
    public void onBackPressed() {
        if (webView != null && webView.canGoBack()) {
            webView.goBack();
        } else {
            super.onBackPressed();
        }
    }

    @Override
    protected void onDestroy() {
        if (webView != null) {
            webView.destroy();
            webView = null;
        }
        super.onDestroy();
    }
}
