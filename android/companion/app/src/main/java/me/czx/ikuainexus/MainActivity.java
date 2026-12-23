package me.czx.ikuainexus;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.app.AlertDialog;
import android.app.Application;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.graphics.Bitmap;
import android.graphics.Insets;
import android.net.Uri;
import android.net.http.SslError;
import android.os.Build;
import android.os.Bundle;
import android.util.Log;
import android.view.View;
import android.view.WindowInsets;
import android.webkit.CookieManager;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.SslErrorHandler;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;
import android.widget.TextView;
import android.widget.Toast;
import android.window.OnBackInvokedDispatcher;

import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.net.SocketTimeoutException;
import java.util.Collections;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

public final class MainActivity extends Activity {
    public static final class ConsoleApplication extends Application {
        @Override
        public void onCreate() {
            super.onCreate();
            VerifiedUpdate.clean(this);
            // Isolate the new HTTP session from the previous TLS-only profile.
            if (Build.VERSION.SDK_INT >= 28) {
                WebView.setDataDirectorySuffix("lan_steward_http");
            }
        }
    }

    private static final String AUTHORITY = BuildConfig.CONSOLE_AUTHORITY;
    static final String ORIGIN = "http://" + AUTHORITY;
    private static final String CONSOLE = ORIGIN + "/#quotas";
    private static final int SAVE_APK = 113;
    private String startPage = CONSOLE;
    private final ExecutorService transfers = Executors.newSingleThreadExecutor();
    private VerifiedUpdate pendingUpdate;
    private AlertDialog confirmation;
    private boolean transferring;
    // The second check guards a navigation race between getUrl and script execution.
    private static final String PAGE_GUARD = "window === window.top && location.origin === '"
            + ORIGIN + "' && location.pathname === '/' && document.readyState === 'complete'";
    private static final String RESUME_SCRIPT = "if (" + PAGE_GUARD
            + ") window.dispatchEvent(new Event('steward-resume'));";
    private static final String BACK_SCRIPT = "(function(){if (!(" + PAGE_GUARD + ")) return null;"
            + "var dialogs=document.querySelectorAll('dialog[open]');"
            + "var dialog=dialogs[dialogs.length-1];if(!dialog) return false;"
            + "if(typeof dialog.requestClose==='function') dialog.requestClose();"
            + "else if(dialog.dispatchEvent(new Event('cancel',{cancelable:true}))) dialog.close();"
            + "return true;})()";
    private static final String TAG = "LANSteward";
    private static final long SLOW_LOAD_MS = 8000;
    private static final long CONNECTION_TIMEOUT_MS = 60000;

    private FrameLayout content;
    private WebView browser;
    private View connection;
    private View retry;
    private View progress;
    private TextView title;
    private TextView message;
    private boolean loading;
    private boolean pageReady;
    private boolean paused;
    private boolean backPending;
    private boolean retryOnResume;
    private final Runnable persistSession = () -> CookieManager.getInstance().flush();
    private final Runnable slowLoad = () -> {
        if (loading) {
            message.setText(R.string.slow_loading);
            retry.setVisibility(View.VISIBLE);
        }
    };
    private final Runnable timeout = () -> {
        if (loading && browser != null) {
            Log.w(TAG, "event=load_timeout");
            browser.stopLoading();
            showProblem(R.string.timeout_title, getString(R.string.timeout_hint));
        }
    };

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        String route = shortcut(getIntent());
        if (route != null) startPage = route;
        setContentView(R.layout.main);
        content = findViewById(R.id.content);
        connection = findViewById(R.id.connection);
        title = findViewById(R.id.title);
        message = findViewById(R.id.message);
        retry = findViewById(R.id.retry);
        progress = findViewById(R.id.progress);
        findViewById(R.id.open_update).setOnClickListener(v->me.czx.appupdate.AppUpdateActivity.open(this));
        retry.setOnClickListener(view -> connect());

        if (Build.VERSION.SDK_INT >= 30) {
            applyInsets(findViewById(R.id.root));
        }
        if (Build.VERSION.SDK_INT >= 33) {
            getOnBackInvokedDispatcher().registerOnBackInvokedCallback(
                    OnBackInvokedDispatcher.PRIORITY_DEFAULT, this::back);
        }
        connect();
    }

    @Override public void onWindowFocusChanged(boolean focused){super.onWindowFocusChanged(focused);if(focused)me.czx.appupdate.AppUpdateActivity.poll(this);}
    private static String shortcut(Intent intent) {
        String action = intent.getAction();
        if ("me.czx.ikuainexus.QUOTAS".equals(action)) return CONSOLE;
        if ("me.czx.ikuainexus.DEVICES".equals(action)) return ORIGIN + "/#devices";
        return null;
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        String route = shortcut(intent);
        if (route == null) return;
        startPage = route;
        if (browser != null && pageReady && isPage(browser.getUrl())) {
            if (!route.equals(browser.getUrl())) browser.loadUrl(route);
        } else {
            connect();
        }
    }

    @android.annotation.TargetApi(30)
    private void applyInsets(View root) {
        getWindow().setDecorFitsSystemWindows(false);
        root.setOnApplyWindowInsetsListener((view, windowInsets) -> {
            int types = WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout()
                    | WindowInsets.Type.ime();
            Insets insets = windowInsets.getInsets(types);
            view.setPadding(insets.left, insets.top, insets.right, insets.bottom);
            return WindowInsets.CONSUMED;
        });
        root.requestApplyInsets();
    }

    @SuppressLint("SetJavaScriptEnabled")
    private void connect() {
        disposeBrowser();
        retryOnResume = false;
        title.setText(R.string.app_name);
        message.setText(R.string.loading);
        progress.setVisibility(View.VISIBLE);
        retry.setVisibility(View.GONE);
        connection.setVisibility(View.VISIBLE);

        WebView.setWebContentsDebuggingEnabled(false);
        browser = new WebView(this);
        // The WebView exposes virtual HTML fields to the system autofill provider.
        browser.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_YES);
        browser.setVisibility(View.INVISIBLE);
        WebSettings settings = browser.getSettings();
        settings.setAllowFileAccess(false);
        settings.setAllowContentAccess(false);
        settings.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(true);
        settings.setUserAgentString(settings.getUserAgentString() + " LANStewardAndroid/1.1.3");
        settings.setGeolocationEnabled(false);
        settings.setJavaScriptCanOpenWindowsAutomatically(false);
        settings.setSupportMultipleWindows(false);
        CookieManager cookies = CookieManager.getInstance();
        cookies.setAcceptCookie(true);
        cookies.setAcceptThirdPartyCookies(browser, false);
        browser.setWebViewClient(new ConsoleClient());
        browser.setWebChromeClient(new WebChromeClient());
        browser.setDownloadListener((url, agent, disposition, mimeType, length) ->
                Toast.makeText(this, R.string.download_hint, Toast.LENGTH_LONG).show());
        content.addView(browser);
        loading = true;
        content.postDelayed(slowLoad, SLOW_LOAD_MS);
        content.postDelayed(timeout, CONNECTION_TIMEOUT_MS);
        browser.loadUrl(startPage, Collections.singletonMap("Cache-Control", "no-cache"));
    }

    private static boolean isConsole(Uri url) {
        return "http".equals(url.getScheme()) && AUTHORITY.equals(url.getEncodedAuthority());
    }

    private static boolean isPage(String address) {
        if (address == null) return false;
        Uri uri = Uri.parse(address);
        return isConsole(uri) && "/".equals(uri.getEncodedPath());
    }

    private boolean interactive(WebView view) {
        return view != null && browser == view && !paused && pageReady && !loading
                && connection.getVisibility() == View.GONE && isPage(view.getUrl());
    }

    private final class ConsoleClient extends WebViewClient {
        @Override
        public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
            Uri url = request.getUrl();
            if (UpdateRequest.URL.equals(url.toString())) {
                if (interactive(view) && UpdateRequest.allowed(url.toString(), request.getMethod(),
                        request.isForMainFrame(), request.hasGesture(), request.isRedirect())) {
                    confirmDownload(view);
                }
                return true;
            }
            if (isConsole(url) && (!request.isForMainFrame() || "/".equals(url.getEncodedPath()))) {
                return false;
            }
            if (view == browser && request.isForMainFrame()) {
                int hint = isConsole(url) && url.getPath() != null && url.getPath().startsWith("/downloads/")
                        ? R.string.download_hint : R.string.unsafe_hint;
                Toast.makeText(MainActivity.this, hint, Toast.LENGTH_LONG).show();
            }
            return true;
        }

        @Override
        public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest request) {
            String path = request.getUrl().getPath();
            if (isConsole(request.getUrl()) && path != null && !path.startsWith("/downloads/")) {
                // SPA sign-in and sign-out can change cookies without a page navigation.
                if ("POST".equals(request.getMethod())) {
                    view.postDelayed(persistSession, 1500);
                }
                return null;
            }
            return new WebResourceResponse("text/plain", "UTF-8", 403, "Forbidden",
                    Collections.emptyMap(), new ByteArrayInputStream(new byte[0]));
        }

        @Override
        public void onPageStarted(WebView view, String url, Bitmap favicon) {
            if (browser != view) return;
            pageReady = false;
            backPending = false;
            if (!isPage(url)) {
                view.stopLoading();
                showProblem(R.string.unsafe_link, getString(R.string.unsafe_hint));
            }
        }

        @Override
        public void onPageCommitVisible(WebView view, String url) {
            if (browser == view) Log.i(TAG, "event=page_committed");
        }

        @Override
        public void onPageFinished(WebView view, String url) {
            if (browser != view || (!loading && connection.getVisibility() == View.VISIBLE)) return;
            if (!isPage(url) || !isPage(view.getUrl())) return;
            persistSession.run();
            finishLoading();
            pageReady = true;
            connection.setVisibility(View.GONE);
            view.setVisibility(View.VISIBLE);
            view.requestFocus();
        }

        @Override
        public void doUpdateVisitedHistory(WebView view, String url, boolean isReload) {
            if (browser == view && isConsole(Uri.parse(url))) {
                persistSession.run();
            }
        }

        @Override
        public void onReceivedError(WebView view, WebResourceRequest request, WebResourceError error) {
            if (browser != view || !request.isForMainFrame() || (!loading && connection.getVisibility() == View.VISIBLE)) {
                return;
            }
            Log.w(TAG, "event=page_error code=" + error.getErrorCode());
            if (error.getErrorCode() == ERROR_FAILED_SSL_HANDSHAKE) {
                showProblem(R.string.certificate_failed, getString(R.string.certificate_hint));
            } else if (error.getErrorCode() == ERROR_CONNECT || error.getErrorCode() == ERROR_IO) {
                showProblem(R.string.unreachable_title, getString(R.string.unreachable_hint));
            } else if (error.getErrorCode() == ERROR_TIMEOUT) {
                showProblem(R.string.timeout_title, getString(R.string.timeout_hint));
            } else {
                showProblem(R.string.connection_failed, getString(R.string.connection_hint));
            }
        }

        @Override
        public void onReceivedHttpError(WebView view, WebResourceRequest request, WebResourceResponse error) {
            if (browser == view && request.isForMainFrame()) {
                Log.w(TAG, "event=http_error status=" + error.getStatusCode());
                showProblem(R.string.server_failed, getString(R.string.server_hint, error.getStatusCode()));
            }
        }

        @Override
        public void onReceivedSslError(WebView view, SslErrorHandler handler, SslError error) {
            handler.cancel();
            if (browser == view) {
                Log.w(TAG, "event=certificate_error code=" + error.getPrimaryError());
                showProblem(R.string.certificate_failed, getString(R.string.certificate_hint));
            }
        }

        @Override
        public boolean onRenderProcessGone(WebView view, RenderProcessGoneDetail detail) {
            if (browser == view) {
                Log.w(TAG, "event=renderer_gone crashed=" + detail.didCrash());
                disposeBrowser();
                showProblem(R.string.renderer_failed, getString(R.string.renderer_hint));
            }
            return true;
        }
    }

    private void inform(int messageId) {
        Toast.makeText(this, messageId, Toast.LENGTH_LONG).show();
    }

    private void confirmDownload(WebView view) {
        if (transferring || pendingUpdate != null || confirmation != null) {
            inform(R.string.download_busy);
            return;
        }
        String page = view.getUrl();
        confirmation = new AlertDialog.Builder(this)
                .setNeutralButton("应用内更新",(dialog,which)->me.czx.appupdate.AppUpdateActivity.open(this))
                .setTitle(R.string.download_prompt)
                .setMessage(R.string.download_detail)
                .setNegativeButton(android.R.string.cancel, null)
                .setPositiveButton(R.string.download_confirm, (dialog, button) -> {
                    if (interactive(view) && page.equals(view.getUrl())) download(view, page);
                })
                .setOnDismissListener(dialog -> confirmation = null)
                .show();
    }

    private void download(WebView view, String page) {
        transferring = true;
        inform(R.string.download_active);
        transfers.execute(() -> {
            try {
                VerifiedUpdate update = VerifiedUpdate.fetch(getApplicationContext());
                runOnUiThread(() -> {
                    transferring = false;
                    if (isDestroyed() || isFinishing()) return;
                    if (!interactive(view) || !page.equals(view.getUrl())) {
                        inform(R.string.save_cancelled);
                        return;
                    }
                    chooseDestination(update);
                });
            } catch (UpdateRequest.Rejected rejected) {
                downloadFailed(rejected.getMessage());
            } catch (SocketTimeoutException timeout) {
                downloadFailed("下载超时，请检查家庭网络后再次点按保存。");
            } catch (PackageManager.NameNotFoundException | SecurityException | IllegalArgumentException invalid) {
                downloadFailed("无法核对安装包身份，已取消保存。");
            } catch (IOException network) {
                downloadFailed("下载或读取安装包失败，请检查家庭网络和可用存储空间。");
            }
        });
    }

    private void downloadFailed(String explanation) {
        runOnUiThread(() -> {
            transferring = false;
            if (!isDestroyed() && !isFinishing()) {
                Toast.makeText(this, explanation, Toast.LENGTH_LONG).show();
            }
        });
    }

    private void chooseDestination(VerifiedUpdate update) {
        Intent save = new Intent(Intent.ACTION_CREATE_DOCUMENT)
                .addCategory(Intent.CATEGORY_OPENABLE)
                .setType(UpdateRequest.MIME)
                .putExtra(Intent.EXTRA_TITLE, update.filename);
        pendingUpdate = update;
        try {
            startActivityForResult(save, SAVE_APK);
        } catch (ActivityNotFoundException | SecurityException unavailable) {
            pendingUpdate = null;
            inform(R.string.save_unavailable);
        }
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (requestCode != SAVE_APK) return;
        VerifiedUpdate update = pendingUpdate;
        pendingUpdate = null;
        Uri dest = data == null ? null : data.getData();
        if (resultCode != RESULT_OK || update == null || dest == null || !"content".equals(dest.getScheme())) {
            inform(R.string.save_cancelled);
            return;
        }
        transferring = true;
        transfers.execute(() -> {
            try (OutputStream out = getContentResolver().openOutputStream(dest, "wt")) {
                if (out == null) throw new IOException("Document provider unavailable");
                out.write(update.payload);
            } catch (IOException | SecurityException | IllegalArgumentException failed) {
                downloadFailed(getString(R.string.save_failed));
                return;
            }
            runOnUiThread(() -> {
                transferring = false;
                if (!isDestroyed() && !isFinishing()) inform(R.string.download_saved);
            });
        });
    }

    private void finishLoading() {
        loading = false;
        content.removeCallbacks(slowLoad);
        content.removeCallbacks(timeout);
    }

    private void showProblem(int titleId, String description) {
        finishLoading();
        pageReady = false;
        retryOnResume = titleId == R.string.connection_failed || titleId == R.string.timeout_title
                || titleId == R.string.unreachable_title || titleId == R.string.server_failed;
        title.setText(titleId);
        message.setText(description);
        progress.setVisibility(View.GONE);
        retry.setVisibility(View.VISIBLE);
        connection.setVisibility(View.VISIBLE);
        if (browser != null) {
            browser.setVisibility(View.INVISIBLE);
        }
    }

    private void back() {
        WebView view = browser;
        if (!interactive(view)) {
            moveTaskToBack(true);
            return;
        }
        if (backPending) return;
        backPending = true;
        String previous = view.getUrl();
        view.evaluateJavascript(BACK_SCRIPT, result -> {
            if (browser != view) return;
            backPending = false;
            if (!"false".equals(result) || !interactive(view) || !previous.equals(view.getUrl())) return;
            if (view.canGoBack()) {
                view.goBack();
            } else {
                moveTaskToBack(true);
            }
        });
    }

    @Override
    public void onBackPressed() {
        back();
    }

    @Override
    protected void onPause() {
        paused = true;
        if (browser != null) {
            browser.onPause();
            persistSession.run();
        }
        super.onPause();
    }

    @Override
    protected void onStop() {
        persistSession.run();
        super.onStop();
    }

    @Override
    protected void onResume() {
        super.onResume();
        boolean returning = paused;
        paused = false;
        if (returning && retryOnResume && !loading) {
            connect();
            return;
        }
        WebView view = browser;
        if (view == null) return;
        view.onResume();
        if (returning && interactive(view)) {
            // Keep open forms and the current hash route intact on foregrounding.
            view.postOnAnimation(() -> {
                if (interactive(view)) view.evaluateJavascript(RESUME_SCRIPT, null);
            });
        }
    }

    private void disposeBrowser() {
        finishLoading();
        pageReady = false;
        backPending = false;
        if (browser != null) {
            WebView previous = browser;
            browser = null;
            previous.removeCallbacks(persistSession);
            content.removeView(previous);
            previous.destroy();
        }
    }

    @Override
    protected void onDestroy() {
        if (confirmation != null) confirmation.dismiss();
        pendingUpdate = null;
        transfers.shutdown();
        persistSession.run();
        disposeBrowser();
        super.onDestroy();
    }
}
