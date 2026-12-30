package app.freenodepanel;

import java.io.BufferedReader;
import java.io.File;
import java.io.FileReader;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.net.HttpURLConnection;
import java.net.URL;

/**
 * 面板端口发现与身份核对（#16）。
 *
 * 教训：只看「8765 有没有返回页面」会认错人——别的模块占着 8765 时，
 * App 会把模块页面当面板打开，自己的服务根本没启动。
 *
 * 现在的规矩：
 *  1) 认人只认身份：GET /api/tools 返回里带 "app":"freenodepanel"
 *     才算我们自己的面板，别的页面一律不打开；
 *  2) 端口可变：Go 服务启动后把实际端口写进 files/port_actual.json，
 *     期望端口在 files/port.json（默认 8765，被占自动顺延并记住）；
 *  3) 发现顺序：实际端口文件 → 期望端口文件 → 8765 起顺延扫描，
 *     每一步都做身份核对。
 */
final class PanelPort {

    static final int DEFAULT_PORT = 8765;
    private static final int SCAN_TRIES = 21; // 与 Go 侧顺延范围一致

    private PanelPort() {
    }

    static String base(int port) {
        return "http://127.0.0.1:" + port;
    }

    /** 身份核对：只有我们自己的服务才返回 true，别人的页面不算。 */
    static boolean isOurPanel(int port) {
        HttpURLConnection c = null;
        try {
            c = (HttpURLConnection) new URL(base(port) + "/api/tools").openConnection();
            c.setConnectTimeout(600);
            c.setReadTimeout(600);
            c.setRequestMethod("GET");
            if (c.getResponseCode() != 200) return false;
            InputStream in = c.getInputStream();
            BufferedReader r = new BufferedReader(new InputStreamReader(in, "UTF-8"));
            StringBuilder sb = new StringBuilder();
            char[] buf = new char[1024];
            int n;
            while ((n = r.read(buf)) != -1 && sb.length() < 8192) {
                sb.append(buf, 0, n);
            }
            r.close();
            return sb.toString().contains("\"app\":\"freenodepanel\"");
        } catch (Exception e) {
            return false;
        } finally {
            if (c != null) c.disconnect();
        }
    }

    /** 读端口文件（{"port":1234}），读不到或不合法返回 0。 */
    static int readPortFile(File filesDir, String name) {
        try {
            File f = new File(filesDir, name);
            if (!f.exists()) return 0;
            BufferedReader r = new BufferedReader(new FileReader(f));
            StringBuilder sb = new StringBuilder();
            String line;
            while ((line = r.readLine()) != null) sb.append(line);
            r.close();
            String s = sb.toString();
            int i = s.indexOf("\"port\"");
            if (i < 0) return 0;
            StringBuilder num = new StringBuilder();
            for (int k = i + 6; k < s.length(); k++) {
                char ch = s.charAt(k);
                if (ch >= '0' && ch <= '9') {
                    num.append(ch);
                } else if (num.length() > 0) {
                    break;
                }
            }
            if (num.length() == 0) return 0;
            int p = Integer.parseInt(num.toString());
            return (p >= 1024 && p <= 65535) ? p : 0;
        } catch (Exception e) {
            return 0;
        }
    }

    /**
     * 找我们自己的面板端口，找不到返回 0。
     * quick=true 只查两个端口文件（看护循环用，别每 3 秒扫一遍）；
     * quick=false 再顺延扫描兜底（打开 App 等面板时用）。
     */
    static int discover(File filesDir, boolean quick) {
        int actual = readPortFile(filesDir, "port_actual.json");
        if (actual != 0 && isOurPanel(actual)) return actual;
        int desired = readPortFile(filesDir, "port.json");
        if (desired != 0 && desired != actual && isOurPanel(desired)) return desired;
        if (quick) return 0;
        int start = desired != 0 ? desired : DEFAULT_PORT;
        for (int i = 0; i < SCAN_TRIES; i++) {
            int p = start + i;
            if (p > 65535) break;
            if (p == actual || p == desired) continue;
            if (isOurPanel(p)) return p;
        }
        return 0;
    }
}
