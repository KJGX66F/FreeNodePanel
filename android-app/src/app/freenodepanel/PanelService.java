package app.freenodepanel;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.ServiceInfo;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.os.Build;
import android.os.IBinder;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.InetAddress;
import java.net.URL;
import java.text.SimpleDateFormat;
import java.util.Date;
import java.util.List;
import java.util.Locale;

public class PanelService extends Service {

    private static final String PREFS = "fnp_shell";
    private static final String KEY_PORT = "panel_port";
    private static final String CHANNEL_ID = "fnp_node_service";
    private static final int NOTIF_ID = 8765;

    private static final long WATCH_INTERVAL_MS = 3000;
    private static final int DEAD_CHECKS_TO_STOP = 4;
    private static final long START_GRACE_MS = 45000;

    private volatile int panelPort = 8765;
    private volatile Process goProcess;
    private volatile Thread keeper;
    private volatile boolean keeperStop;
    private volatile boolean restartRequested;

    private String panelUrl() {
        return "http://127.0.0.1:" + panelPort + "/";
    }

    @Override
    public void onCreate() {
        super.onCreate();
        createChannel();
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        int port = readPort(intent);
        boolean changed = (port != panelPort);
        panelPort = port;
        savePort(port);

        if (changed) {
            Process p = goProcess;
            if (p != null && p.isAlive()) {
                p.destroy();
            }
            goProcess = null;
            restartRequested = true;
        }

        Notification n = buildNotification();
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(NOTIF_ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE);
        } else {
            startForeground(NOTIF_ID, n);
        }

        ensureKeeper();
        return START_STICKY;
    }

    private int readPort(Intent intent) {
        int port = -1;
        if (intent != null && intent.hasExtra("port")) {
            port = intent.getIntExtra("port", -1);
        }
        if (port < 1000 || port > 8000) {
            SharedPreferences sp = getSharedPreferences(PREFS, MODE_PRIVATE);
            port = sp.getInt(KEY_PORT, -1);
        }
        if (port < 1000 || port > 8000) {
            port = 8765;
        }
        return port;
    }

    private void savePort(int port) {
        getSharedPreferences(PREFS, MODE_PRIVATE)
                .edit()
                .putInt(KEY_PORT, port)
                .apply();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    @Override
    public void onDestroy() {
        keeperStop = true;
        Thread k = keeper;
        if (k != null) k.interrupt();
        super.onDestroy();
    }

    // ---------------- 看护线程 ----------------

    private synchronized void ensureKeeper() {
        if (keeper != null && keeper.isAlive()) return;
        keeperStop = false;
        keeper = new Thread(new Runnable() {
            @Override
            public void run() {
                keeperLoop();
            }
        }, "fnp-keeper");
        keeper.start();
    }

    private void keeperLoop() {
        long startedAt = System.currentTimeMillis();
        boolean everAlive = panelReachable();
        int dead = 0;

        while (!keeperStop) {
            if (restartRequested) {
                restartRequested = false;
                everAlive = false;
                dead = 0;
                startedAt = System.currentTimeMillis();
            }

            Process p = goProcess;
            if (p == null || !p.isAlive()) {
                if (!everAlive) {
                    try {
                        startGoProcess();
                    } catch (Exception e) {
                        appendLog("PanelService 拉起 Go 进程失败：" + e);
                    }
                } else {
                    appendLog("PanelService 检测到 Go 进程已退出，服务自停");
                    shutdown();
                    return;
                }
            }

            if (panelReachable()) {
                everAlive = true;
                dead = 0;
            } else {
                if (!everAlive) {
                    if (System.currentTimeMillis() - startedAt > START_GRACE_MS) {
                        appendLog("PanelService 冷启动超时（端口迟迟无响应），服务自停");
                        shutdown();
                        return;
                    }
                } else if (++dead >= DEAD_CHECKS_TO_STOP) {
                    appendLog("PanelService 检测到面板端口持续无响应，服务自停");
                    shutdown();
                    return;
                }
            }

            try {
                Thread.sleep(WATCH_INTERVAL_MS);
            } catch (InterruptedException e) {
                return;
            }
        }
    }

    private void shutdown() {
        try {
            stopForeground(true);
        } catch (Exception ignored) {
        }
        stopSelf();
    }

    private boolean panelReachable() {
        HttpURLConnection c = null;
        try {
            c = (HttpURLConnection) new URL(panelUrl()).openConnection();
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

    // ---------------- Go 子进程 ----------------

    private void startGoProcess() throws IOException {
        Process p = goProcess;
        if (p != null && p.isAlive()) return;

        File bin = new File(getApplicationInfo().nativeLibraryDir, "libfreenodepanel.so");
        if (!bin.exists()) {
            throw new IOException("找不到内置服务程序：" + bin.getAbsolutePath());
        }

        String listenAddr = "127.0.0.1:" + panelPort;
        String baseUrl = "http://" + listenAddr;

        ProcessBuilder pb = new ProcessBuilder(bin.getAbsolutePath());
        pb.directory(getFilesDir());
        pb.environment().put("FNP_DATA_DIR", getFilesDir().getAbsolutePath());
        pb.environment().put("FNP_NO_BROWSER", "1");

        // 监听地址与端口
        pb.environment().put("FNP_LISTEN", listenAddr);
        pb.environment().put("FNP_ADDR", listenAddr);
        pb.environment().put("FNP_PORT", String.valueOf(panelPort));

        // 供面板生成订阅地址时使用的基础 URL
        pb.environment().put("FNP_BASE_URL", baseUrl);
        pb.environment().put("FNP_PUBLIC_URL", baseUrl);
        pb.environment().put("FNP_EXTERNAL_URL", baseUrl);

        try {
            String tz = java.util.TimeZone.getDefault().getID();
            if (tz != null && !tz.isEmpty()) {
                pb.environment().put("TZ", tz);
            }
        } catch (Exception ignored) {
        }

        String dns = systemDnsServers();
        if (dns != null && !dns.isEmpty()) {
            pb.environment().put("FNP_DNS", dns);
        }

        pb.redirectErrorStream(true);
        final Process proc = pb.start();
        goProcess = proc;

        final File logFile = new File(getFilesDir(), "applog.txt");
        new Thread(new Runnable() {
            @Override
            public void run() {
                try {
                    InputStream in = proc.getInputStream();
                    FileOutputStream out = new FileOutputStream(logFile, true);
                    byte[] buf = new byte[4096];
                    int n;
                    while ((n = in.read(buf)) != -1) {
                        out.write(buf, 0, n);
                        out.flush();
                    }
                    out.close();
                } catch (IOException ignored) {
                }
            }
        }, "applog-writer").start();
    }

    private String systemDnsServers() {
        try {
            ConnectivityManager cm = (ConnectivityManager) getSystemService(CONNECTIVITY_SERVICE);
            if (cm == null) return null;
            Network net = cm.getActiveNetwork();
            if (net == null) return null;
            LinkProperties lp = cm.getLinkProperties(net);
            if (lp == null) return null;
            List<InetAddress> servers = lp.getDnsServers();
            if (servers == null || servers.isEmpty()) return null;
            StringBuilder sb = new StringBuilder();
            for (InetAddress a : servers) {
                String h = a.getHostAddress();
                if (h == null || h.isEmpty()) continue;
                if (sb.length() > 0) sb.append(',');
                sb.append(h);
            }
            return sb.length() == 0 ? null : sb.toString();
        } catch (Exception e) {
            return null;
        }
    }

    private void appendLog(String msg) {
        try {
            File f = new File(getFilesDir(), "applog.txt");
            FileOutputStream out = new FileOutputStream(f, true);
            String ts = new SimpleDateFormat("HH:mm:ss", Locale.US).format(new Date());
            out.write(("[" + ts + "] " + msg + "\n").getBytes("UTF-8"));
            out.close();
        } catch (Exception ignored) {
        }
    }

    // ---------------- 前台通知 ----------------

    private void createChannel() {
        NotificationManager nm = (NotificationManager) getSystemService(NOTIFICATION_SERVICE);
        if (nm == null) return;
        NotificationChannel ch = new NotificationChannel(
                CHANNEL_ID, "节点服务", NotificationManager.IMPORTANCE_LOW);
        ch.setDescription("免费公益节点面板在手机本机运行的节点服务");
        ch.setShowBadge(false);
        nm.createNotificationChannel(ch);
    }

    private Notification buildNotification() {
        Intent open = new Intent(this, MainActivity.class);
        open.setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
        PendingIntent pi = PendingIntent.getActivity(this, 0, open,
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);

        return new Notification.Builder(this, CHANNEL_ID)
                .setSmallIcon(R.drawable.ic_launcher_foreground)
                .setContentTitle("免费公益节点面板")
                .setContentText("节点服务运行中 · 点按打开面板")
                .setOngoing(true)
                .setContentIntent(pi)
                .build();
    }
}
