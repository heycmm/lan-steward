package me.czx.ikuainexus;

import android.content.Context;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.os.Build;
import android.util.Log;
import android.webkit.CookieManager;

import java.io.File;
import java.io.IOException;
import java.net.HttpURLConnection;
import java.net.Proxy;
import java.net.URL;
import java.nio.file.Files;

// Only a verified in-memory snapshot survives while the system document picker is open.
final class VerifiedUpdate {
    private static final String PREFIX = "steward-verify-";
    final byte[] payload;
    final String filename;

    private VerifiedUpdate(byte[] payload, long version) {
        this.payload = payload;
        this.filename = "LAN-Steward-" + version + ".apk";
    }

    static void clean(Context context) {
        File[] stale = context.getCacheDir().listFiles((dir, name) ->
                name.startsWith(PREFIX) && name.endsWith(".apk"));
        if (stale == null) {
            Log.w("LANSteward", "event=cleanup_unavailable");
            return;
        }
        for (File item : stale) {
            if (!item.delete()) Log.w("LANSteward", "event=cache_cleanup_failed");
        }
    }

    @SuppressWarnings("deprecation")
    static VerifiedUpdate fetch(Context context) throws IOException, PackageManager.NameNotFoundException {
        String address = UpdateRequest.URL;
        byte[] payload = UpdateRequest.read((HttpURLConnection) new URL(address).openConnection(Proxy.NO_PROXY),
                CookieManager.getInstance().getCookie(address));
        File temp = File.createTempFile(PREFIX, ".apk", context.getCacheDir());
        try {
            Files.write(temp.toPath(), payload);
            PackageManager pm = context.getPackageManager();
            int flags = Build.VERSION.SDK_INT >= 28 ? PackageManager.GET_SIGNING_CERTIFICATES
                    : PackageManager.GET_SIGNATURES;
            PackageInfo current = pm.getPackageInfo(context.getPackageName(), flags);
            PackageInfo candidate = pm.getPackageArchiveInfo(temp.getAbsolutePath(), flags);
            if (candidate == null || !context.getPackageName().equals(candidate.packageName)) {
                throw new UpdateRequest.Rejected("无法识别安装包或应用标识不一致。");
            }
            long code = version(candidate);
            UpdateRequest.check(candidate.packageName, code, version(current),
                    signer(candidate), signer(current));
            return new VerifiedUpdate(payload, code);
        } finally {
            Files.deleteIfExists(temp.toPath());
        }
    }

    @SuppressWarnings("deprecation")
    private static long version(PackageInfo info) {
        return Build.VERSION.SDK_INT >= 28 ? info.getLongVersionCode() : info.versionCode;
    }

    @SuppressWarnings("deprecation")
    private static byte[] signer(PackageInfo info) throws UpdateRequest.Rejected {
        Signature[] signers;
        if (Build.VERSION.SDK_INT >= 28) {
            signers = info.signingInfo == null ? null : info.signingInfo.getApkContentsSigners();
        } else {
            signers = info.signatures;
        }
        if (signers == null || signers.length != 1 || signers[0] == null) {
            throw new UpdateRequest.Rejected("无法验证安装包的唯一签名。");
        }
        return signers[0].toByteArray();
    }
}
