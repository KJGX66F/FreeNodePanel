package app.freenodepanel;

import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.ServerSocket;

public class PortScanner {
    private static final int START_PORT = 1000;
    private static final int END_PORT = 8000;

    public static int findAvailablePort() throws IOException {
        for (int port = START_PORT; port <= END_PORT; port++) {
            if (isPortAvailable(port)) {
                return port;
            }
        }
        throw new IOException("No available port in range " + START_PORT + "-" + END_PORT);
    }

    private static boolean isPortAvailable(int port) {
        try (ServerSocket socket = new ServerSocket()) {
            socket.setReuseAddress(true);
            socket.bind(new InetSocketAddress(port));
            return true;
        } catch (IOException e) {
            return false;
        }
    }
}
