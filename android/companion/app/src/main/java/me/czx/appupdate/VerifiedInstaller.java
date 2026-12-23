package me.czx.appupdate;

import android.app.Activity;
import android.content.ClipData;
import android.content.pm.ResolveInfo;
import android.content.pm.ApplicationInfo;
import android.content.ComponentName;
import java.util.List;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.net.Uri;
import android.os.Build;
import android.provider.Settings;
import androidx.core.content.FileProvider;
import java.io.File;
import java.io.FileInputStream;
import java.io.IOException;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.Locale;

/** User-confirmed installation of a verified, strictly newer release of this application. */
public final class VerifiedInstaller {
    private VerifiedInstaller() {}
    private static final String MIME = "application/vnd.android.package-archive";
    private static final class InvalidUpdate extends IOException { InvalidUpdate(String m) { super(m); } }
    public static final class PermissionRequired extends IOException {
        public PermissionRequired() { super("请先在系统设置中允许此应用安装更新"); }
    }
    public static final class VerifiedCandidate {
        private final File file;
        private final String owner;
        private final long length, mtime, newCode;
        private VerifiedCandidate(File f, String p, long code) {
            file = f; owner = p; newCode = code; length = f.length(); mtime = f.lastModified();
        }
    }
    public static boolean hasInstallPermission(Context c) {
        return Build.VERSION.SDK_INT < 26 || c.getPackageManager().canRequestPackageInstalls();
    }
    /** Call only after a user taps the explicitly labeled settings action. */
    public static void openPermissionSettings(Activity a) {
        if (Build.VERSION.SDK_INT >= 26) {
            a.startActivity(new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                Uri.parse("package:" + a.getPackageName())));
        }
    }
    private static String digest(byte[] b) { StringBuilder s = new StringBuilder(64);
        for (byte x:b) s.append(Character.forDigit((x >>> 4) & 15,16)).append(Character.forDigit(x & 15,16)); return s.toString(); }
    private static MessageDigest sha() { try {return MessageDigest.getInstance("SHA-256");} catch(NoSuchAlgorithmException e){throw new AssertionError(e);} }
    @SuppressWarnings("deprecation")
    private static String signer(PackageInfo p) throws IOException {
        Signature[] sigs;
        if (Build.VERSION.SDK_INT >= 28) {
            if (p.signingInfo == null || p.signingInfo.hasMultipleSigners()) throw new InvalidUpdate("无法确认唯一的当前签名");
            sigs = p.signingInfo.getApkContentsSigners();
        } else sigs = p.signatures;
        if (sigs == null || sigs.length != 1) throw new InvalidUpdate("无法读取安装包签名");
        return digest(sha().digest(sigs[0].toByteArray()));
    }
    @SuppressWarnings("deprecation")
    private static long version(PackageInfo p) {return Build.VERSION.SDK_INT >= 28 ? p.getLongVersionCode() : p.versionCode;}
    @SuppressWarnings("deprecation")
    private static PackageInfo installed(Context c) throws IOException {
        try { return c.getPackageManager().getPackageInfo(c.getPackageName(),flags()); }
        catch(PackageManager.NameNotFoundException e) {throw new IOException("无法读取当前应用",e);}
    }
    @SuppressWarnings("deprecation")
    private static int flags() {return Build.VERSION.SDK_INT >= 28 ? PackageManager.GET_SIGNING_CERTIFICATES : PackageManager.GET_SIGNATURES;}
    public static long installedVersionCode(Context c) throws IOException {return version(installed(c));}
    public static String installedSigner(Context c) throws IOException {return signer(installed(c));}

    /** Use the system's canonical app-cache root; do not follow links below that root. */
    public static File updateCacheDirectory(Context c) throws IOException {
        File dir = new File(c.getCacheDir().getCanonicalFile(),"apk-updates");
        if (!dir.equals(dir.getCanonicalFile()) || (dir.exists() && !dir.isDirectory()))
            throw new InvalidUpdate("更新文件位置无效");
        return dir;
    }

    /** Hash bytes and compare package, version and signer against both installed app and manifest. Run off the UI thread. */
    public static VerifiedCandidate prepare(Context c, File download, long code, String name, String expectedSha, String expectedSigner) throws IOException {
        if (download == null || !validSha(expectedSha) || !validSha(expectedSigner) || name == null || name.isEmpty())
            throw new InvalidUpdate("更新清单不完整");
        File dir = updateCacheDirectory(c);
        File apk = new File(dir,expectedSha.toLowerCase(Locale.ROOT)+".apk");
        if (!apk.equals(apk.getCanonicalFile()) || !apk.equals(download.getAbsoluteFile()) || !apk.isFile() || apk.length()==0) throw new InvalidUpdate("更新文件位置无效");
        MessageDigest hash=sha(); byte[] buf=new byte[65536];
        try(FileInputStream is=new FileInputStream(apk)) {int n;while((n=is.read(buf))!=-1) {if(Thread.currentThread().isInterrupted())throw new IOException("更新已取消");hash.update(buf,0,n);}}
        if (!digest(hash.digest()).equalsIgnoreCase(expectedSha)) throw new InvalidUpdate("安装包校验失败");
        PackageInfo current=installed(c);
        if (code<=version(current)) throw new InvalidUpdate("已安装相同或更新的版本");
        PackageInfo candidate=c.getPackageManager().getPackageArchiveInfo(apk.getAbsolutePath(),flags());
        if (candidate==null || !c.getPackageName().equals(candidate.packageName) || version(candidate)!=code || !name.equals(candidate.versionName))
            throw new InvalidUpdate("安装包身份或版本不匹配");
        String currentSigner=signer(current);
        if(!currentSigner.equalsIgnoreCase(expectedSigner) || !signer(candidate).equals(currentSigner)) throw new InvalidUpdate("安装包签名与当前应用不匹配");
        return new VerifiedCandidate(apk,c.getPackageName(),code);
    }
    private static boolean validSha(String s) {return s!=null && s.matches("[0-9a-fA-F]{64}");}
    /** System package installer retains its own signature checks and final user confirmation. */
    public static void launch(Activity a, VerifiedCandidate c) throws IOException {
        if(c==null || !a.getPackageName().equals(c.owner) || !c.file.isFile() || c.file.length()!=c.length || c.file.lastModified()!=c.mtime)
            throw new InvalidUpdate("更新文件已变化，请重新检查");
        if (c.newCode<=installedVersionCode(a)) throw new InvalidUpdate("已安装相同或更新的版本");
        if(!hasInstallPermission(a)) throw new PermissionRequired();
        Uri content=FileProvider.getUriForFile(a,a.getPackageName()+".appupdate.files",c.file);
        Intent it = new Intent(Intent.ACTION_INSTALL_PACKAGE).setDataAndType(content,MIME).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
        PackageManager pm = a.getPackageManager();
        List<ResolveInfo> handlers=pm.queryIntentActivities(it,PackageManager.MATCH_DEFAULT_ONLY|PackageManager.MATCH_SYSTEM_ONLY);
        ComponentName chosen=null;
        for(ResolveInfo r:handlers) {
            if(r.activityInfo==null || !r.activityInfo.exported || r.activityInfo.applicationInfo==null ||
                (r.activityInfo.applicationInfo.flags & (ApplicationInfo.FLAG_SYSTEM|ApplicationInfo.FLAG_UPDATED_SYSTEM_APP))==0) continue;
            ComponentName n = new ComponentName(r.activityInfo.packageName,r.activityInfo.name);
            if (chosen==null) chosen=n; else if(!chosen.equals(n)) throw new InvalidUpdate("无法确定唯一的系统安装器");
        }
        if(chosen==null) throw new InvalidUpdate("找不到系统安装器");
        it.setComponent(chosen);
        it.setClipData(ClipData.newRawUri("APK",content));
        a.startActivity(it);
    }
}
