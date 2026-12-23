package me.czx.ikuainexus;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.SocketTimeoutException;
import java.security.MessageDigest;

// No URI from an Intent or the WebView is used to construct a network request.
final class UpdateRequest {
    static final String MIME = "application/vnd.android.package-archive";
    static final String PATH = "/downloads/lan-steward.apk";
    static final String URL = MainActivity.ORIGIN + PATH;
    private static final String SESSION = BuildConfig.CONSOLE_COOKIE_NAME + "=";
    private static final int LIMIT = 4 * 1024 * 1024;

    private UpdateRequest() {}

    static final class Rejected extends IOException {
        Rejected(String explanation) {
            super(explanation);
        }
    }

    static boolean allowed(String target, String method, boolean mainFrame, boolean gesture, boolean redirect) {
        return URL.equals(target) && "GET".equals(method) && mainFrame && gesture && !redirect;
    }

    private static String session(String cookies) throws Rejected {
        String result = null;
        if (cookies != null) {
            for (String item : cookies.split(";")) {
                String part = item.trim();
                if (!part.startsWith(SESSION)) continue;
                if (result != null || !part.substring(SESSION.length()).matches("[A-Za-z0-9_-]{16,512}")) {
                    throw new Rejected("登录状态异常，请重新登录后再试。");
                }
                result = part;
            }
        }
        if (result == null) throw new Rejected("请先登录控制台，再保存安装包。");
        return result;
    }

    // A new user gesture is required on failure. Never replay a session on redirect or retry.
    static byte[] read(HttpURLConnection connection, String cookies) throws IOException {
        try {
            if (!URL.equals(connection.getURL().toExternalForm())) {
                throw new Rejected("下载地址与家庭控制台不匹配。");
            }
            connection.setInstanceFollowRedirects(false);
            connection.setUseCaches(false);
            connection.setConnectTimeout(6000);
            connection.setReadTimeout(8000);
            connection.setRequestMethod("GET");
            connection.setRequestProperty("Accept", MIME);
            connection.setRequestProperty("Accept-Encoding", "identity");
            connection.setRequestProperty("Cache-Control", "no-store");
            connection.setRequestProperty("Connection", "close");
            connection.setRequestProperty("Cookie", session(cookies));
            long began = System.nanoTime();
            int status = connection.getResponseCode();
            if (status == 401 || status == 403) throw new Rejected("登录已失效，请重新登录后再试。");
            if (status != 200) throw new Rejected("下载失败，控制台返回 HTTP " + status + "。");
            String type = connection.getContentType();
            if (type == null || !MIME.equalsIgnoreCase(type.split(";", 2)[0].trim())) {
                throw new Rejected("控制台没有返回安卓安装包。");
            }
            long length = connection.getContentLengthLong();
            if (length == 0 || length > LIMIT) throw new Rejected("安装包为空或超过 4 MiB。");
            try (InputStream in = connection.getInputStream()) {
                ByteArrayOutputStream data = new ByteArrayOutputStream(32768);
                byte[] buffer = new byte[8192];
                for (int n; (n = in.read(buffer)) != -1; ) {
                    if (Thread.currentThread().isInterrupted() || System.nanoTime() - began > 20000000000L) {
                        throw new SocketTimeoutException();
                    }
                    if (n > LIMIT - data.size()) throw new Rejected("安装包超过 4 MiB。");
                    data.write(buffer, 0, n);
                }
                if (data.size() == 0 || (length >= 0 && data.size() != length)) {
                    throw new Rejected("安装包不完整，请检查网络后重试。");
                }
                return data.toByteArray();
            }
        } finally {
            connection.disconnect();
        }
    }

    static void check(String name, long version, long installedVersion,
                      byte[] signer, byte[] installedSigner) throws Rejected {
        if (!"me.czx.ikuainexus".equals(name) || signer == null || installedSigner == null
                || signer.length == 0 || !MessageDigest.isEqual(signer, installedSigner)) {
            throw new Rejected("包名或签名不匹配，已取消保存。");
        }
        if (version < installedVersion) throw new Rejected("安装包早于当前版本，已取消保存。");
    }
}
