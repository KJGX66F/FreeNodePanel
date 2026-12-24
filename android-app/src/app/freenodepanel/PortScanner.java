package app.freenodepanel;

import java.io.IOException;
import java.net.ServerSocket;

public class PortScanner {
    private static final int START_PORT = 1000;
    private static final int END_PORT = 8000;

    /**
     * 从 START_PORT 开始逐个尝试绑定，返回第一个可用端口。
     * 若 1000-8000 全部被占用，抛出异常。
     */
    public static int findAvailablePort() throws IOException {
        for (int port = START_PORT; port <= END_PORT; port++) {
            if (isPortAvailable(port)) {
                return port;
            }
        }
        throw new IOException("No available port in range " + START_PORT + "-" + END_PORT);
    }

    private static boolean isPortAvailable(int port) {
        try (ServerSocket socket = new ServerSocket(port)) {
            socket.setReuseAddress(true);
            return true; // 绑定成功即表示端口可用
        } catch (IOException e) {
            return false; // 端口被占用或权限不足
        }
    }
}
