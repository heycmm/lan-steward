package me.czx.ikuainexus.lab;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.pm.ResolveInfo;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.os.Bundle;
import android.provider.Settings;
import android.view.Gravity;
import android.view.View;
import android.view.WindowManager;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

import java.text.Collator;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;

/** An explicit, local-only comparison. No service or background polling. */
public final class TrialActivity extends Activity {
    private static final int PAPER = 0xfff3f6f3;
    private static final int INK = 0xff163d35;
    private static final int MUTED = 0xff536d65;
    private static final int TEAL = 0xff096956;
    private static final int MINT = 0xffdcf1e8;
    private static final int WHITE = 0xffffffff;
    private static final int FILL = LinearLayout.LayoutParams.MATCH_PARENT;
    private static final int AUTO = LinearLayout.LayoutParams.WRAP_CONTENT;

    private String selected;
    private TrialMeter meter;
    private boolean granted;
    private boolean finished;
    private long used;
    private long elapsed;
    private String failure;
    private TextView state;
    private TextView foregroundTime;
    private TextView wallTime;
    private TextView permission;
    private TextView app;
    private TextView notice;
    private Button pick;
    private Button start;
    private Button stop;
    private Button settings;

    @Override protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        getWindow().getDecorView().setSystemUiVisibility(
                View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
        buildScreen();
        if (savedInstanceState != null) {
            selected = savedInstanceState.getString("selected");
            Bundle session = savedInstanceState.getBundle("session");
            if (session != null && selected != null) {
                try {
                    meter = TrialMeter.restore(session);
                } catch (IllegalArgumentException | IllegalStateException ex) {
                    interrupt("无法恢复本次核对，请重新开始。");
                }
            }
        }
    }

    @Override protected void onSaveInstanceState(Bundle out) {
        super.onSaveInstanceState(out);
        if (selected != null) out.putString("selected", selected);
        if (meter != null) out.putBundle("session", meter.save());
    }

    @Override protected void onResume() {
        super.onResume();
        refresh();
    }

    @Override protected void onPause() {
        wallTime.removeCallbacks(tick);
        super.onPause();
    }

    private final Runnable tick = new Runnable() {
        @Override public void run() {
            if (meter == null) return;
            try {
                elapsed = meter.elapsedMillis();
                wallTime.setText(duration(elapsed));
                wallTime.postDelayed(this, 1000);
            } catch (IllegalStateException ex) {
                interrupt("设备时间发生变化，本次核对已停止。");
            }
        }
    };

    private void refresh() {
        wallTime.removeCallbacks(tick);
        try {
            granted = TrialMeter.authorized(this);
            if (meter != null) {
                if (!granted) throw new SecurityException();
                used = meter.read(this);
                elapsed = meter.elapsedMillis();
                wallTime.postDelayed(tick, 1000);
            }
            render();
        } catch (SecurityException ex) {
            granted = false;
            interrupt("使用情况访问权限不可用，请重新授权后开始。");
        } catch (IllegalStateException | IllegalArgumentException ex) {
            interrupt("系统未提供可信的用时记录，本次核对已停止。");
        }
    }

    private void openSettings() {
        try {
            startActivity(new Intent(Settings.ACTION_USAGE_ACCESS_SETTINGS));
        } catch (ActivityNotFoundException | SecurityException ex) {
            interrupt("请在系统设置中搜索“使用情况访问”，为本应用授权。");
        }
    }

    private void chooseApp() {
        PackageManager manager = getPackageManager();
        Intent launcher = new Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER);
        Map<String, String> choices = new HashMap<>();
        try {
            for (ResolveInfo info : manager.queryIntentActivities(launcher, 0)) {
                if (info.activityInfo == null || !info.activityInfo.exported || !info.activityInfo.enabled) continue;
                String id = info.activityInfo.packageName;
                if (!getPackageName().equals(id)) choices.put(id, info.loadLabel(manager).toString());
            }
        } catch (SecurityException ex) {
            interrupt("系统拒绝读取可启动的应用。");
            return;
        }
        if (choices.isEmpty()) {
            interrupt("没有找到可核对的应用，请检查系统的应用列表权限。");
            return;
        }
        List<String> packages = new ArrayList<>(choices.keySet());
        Collator sorter = Collator.getInstance(Locale.CHINA);
        packages.sort((left, right) -> {
            int order = sorter.compare(choices.get(left), choices.get(right));
            return order == 0 ? left.compareTo(right) : order;
        });
        String[] labels = new String[packages.size()];
        for (int i = 0; i < packages.size(); i++) {
            String id = packages.get(i);
            labels[i] = choices.get(id) + "\n" + id;
        }
        new AlertDialog.Builder(this)
                .setTitle("选择要核对的应用")
                .setItems(labels, (dialog, index) -> {
                    selected = packages.get(index);
                    clearResult();
                    refresh();
                })
                .setNegativeButton("取消", null)
                .show();
    }

    private void begin() {
        if (meter != null) return;
        if (selected == null) {
            interrupt("请先选择应用。");
            return;
        }
        try {
            granted = TrialMeter.authorized(this);
            if (!granted) {
                interrupt("请先授权使用情况访问。");
                return;
            }
            Intent target = getPackageManager().getLaunchIntentForPackage(selected);
            if (target == null || target.getComponent() == null ||
                    !selected.equals(target.getComponent().getPackageName())) {
                interrupt("无法打开所选应用，请重新选择。");
                return;
            }
            clearResult();
            meter = TrialMeter.begin(this, selected);
            render();
            startActivity(target);
        } catch (ActivityNotFoundException ex) {
            interrupt("所选应用不可用，请重新选择。");
        } catch (SecurityException ex) {
            interrupt("系统拒绝启动或读取用时，请检查授权。");
        } catch (IllegalStateException | IllegalArgumentException ex) {
            interrupt("无法建立核对起点，请在亮屏解锁后重试。");
        }
    }

    private void end() {
        if (meter == null) return;
        refresh();
        if (meter == null) return;
        wallTime.removeCallbacks(tick);
        meter = null;
        finished = true;
        render();
    }

    private void clearResult() {
        wallTime.removeCallbacks(tick);
        meter = null;
        finished = false;
        failure = null;
        used = 0;
        elapsed = 0;
    }

    private void interrupt(String message) {
        clearResult();
        failure = message;
        render();
    }

    private String selectedLabel() {
        if (selected == null) return "尚未选择";
        PackageManager pm = getPackageManager();
        try {
            return pm.getApplicationLabel(pm.getApplicationInfo(selected, 0)).toString();
        } catch (PackageManager.NameNotFoundException | SecurityException ex) {
            return "应用已不可用，请重新选择";
        }
    }

    private void render() {
        boolean active = meter != null;
        state.setText(failure != null ? "核对中断" : active ? "核对中" : finished ? "已停止" :
                !granted ? "待授权" : selected == null ? "待选择" : "准备就绪");
        foregroundTime.setText(duration(used));
        wallTime.setText(duration(elapsed));
        permission.setText(granted ? "已允许读取使用时长" : "请在系统中允许访问");
        app.setText(selectedLabel());
        settings.setEnabled(!active);
        pick.setEnabled(!active);
        start.setVisibility(active ? View.GONE : View.VISIBLE);
        stop.setVisibility(active ? View.VISIBLE : View.GONE);
        start.setEnabled(granted && selected != null);
        start.setAlpha(start.isEnabled() ? 1f : 0.55f);
        notice.setTextColor(failure == null ? MUTED : 0xffa33721);
        notice.setText(failure != null ? failure : active ? "已更新前台用时。可继续使用所选应用，再回到这里查看。" :
                finished ? "核对已停止。再次开始会从零计时。" : "开始后自动打开所选应用，返回本页查看用时。");
    }

    private static String duration(long millis) {
        long seconds = millis / 1000;
        return String.format(Locale.ROOT, "%02d:%02d", seconds / 60, seconds % 60);
    }

    private void buildScreen() {
        ScrollView scroll = new ScrollView(this);
        scroll.setFitsSystemWindows(true);
        scroll.setBackgroundColor(PAPER);
        scroll.setFillViewport(true);
        LinearLayout root = column();
        root.setPadding(dp(18), dp(20), dp(18), dp(24));
        scroll.addView(root, new ScrollView.LayoutParams(FILL, AUTO));
        LinearLayout header = row();
        header.addView(title("前台用时核对", 25, INK), new LinearLayout.LayoutParams(0, AUTO, 1));
        header.addView(label("仅本机", 13, TEAL));
        add(root, header, 0);

        LinearLayout card = column();
        card.setPadding(dp(20), dp(20), dp(20), dp(18));
        card.setBackground(surface(INK, 22));
        LinearLayout top = row();
        top.addView(label("本次前台用时", 15, MINT), new LinearLayout.LayoutParams(0, AUTO, 1));
        state = title("", 13, INK);
        state.setBackground(surface(MINT, 20));
        state.setPadding(dp(12), dp(5), dp(12), dp(5));
        top.addView(state);
        add(card, top, 0);
        foregroundTime = title("00:00", 55, WHITE);
        foregroundTime.setTypeface(Typeface.MONOSPACE, Typeface.BOLD);
        foregroundTime.setAutoSizeTextTypeUniformWithConfiguration(20, 55, 1, android.util.TypedValue.COMPLEX_UNIT_SP);
        foregroundTime.setMaxLines(1);
        foregroundTime.setMinHeight(dp(82));
        foregroundTime.setGravity(Gravity.CENTER_VERTICAL);
        add(card, foregroundTime, 3);
        add(card, line(0xff45685e), 10);
        LinearLayout elapsedRow = row();
        elapsedRow.addView(label("本次经过时间", 14, MINT), new LinearLayout.LayoutParams(0, AUTO, 1));
        wallTime = title("00:00", 17, WHITE);
        elapsedRow.addView(wallTime);
        add(card, elapsedRow, 13);
        add(root, card, 16);

        LinearLayout controls = column();
        controls.setBackground(surface(WHITE, 18));
        controls.setPadding(dp(14), dp(4), dp(14), dp(4));
        settings = button("打开授权设置", MINT, TEAL, v -> openSettings());
        permission = choice(controls, "使用情况访问", settings);
        add(controls, line(0xffe4eae7), 0);
        pick = button("选择应用", MINT, TEAL, v -> chooseApp());
        app = choice(controls, "核对应用", pick);
        add(root, controls, 14);
        notice = label("", 14, MUTED);
        notice.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        add(root, notice, 14);

        LinearLayout actions = row();
        start = button("开始核对", TEAL, WHITE, v -> begin());
        stop = button("停止核对", TEAL, WHITE, v -> end());
        actions.addView(start, new LinearLayout.LayoutParams(0, AUTO, 1));
        actions.addView(stop, new LinearLayout.LayoutParams(0, AUTO, 1));
        Button clear = button("清除", WHITE, TEAL, v -> {
            selected = null;
            clearResult();
            refresh();
        });
        LinearLayout.LayoutParams clearSize = new LinearLayout.LayoutParams(dp(88), AUTO);
        clearSize.setMarginStart(dp(10));
        actions.addView(clear, clearSize);
        add(root, actions, 14);
        add(root, title("计时说明", 15, INK), 22);
        add(root, label("视频暂停也计时，息屏、锁屏或切到后台停表。", 14, MUTED), 5);
        add(root, label("只在本机核对，结果不上传，不会触发限网。", 14, MUTED), 4);
        setContentView(scroll);
    }

    private TextView choice(LinearLayout parent, String text, Button button) {
        LinearLayout row = row();
        LinearLayout caption = column();
        add(caption, title(text, 15, INK), 0);
        TextView value = label("", 13, MUTED);
        add(caption, value, 3);
        row.addView(caption, new LinearLayout.LayoutParams(0, AUTO, 1));
        row.addView(button);
        row.setPadding(0, dp(13), 0, dp(13));
        add(parent, row, 0);
        return value;
    }

    private LinearLayout column() {
        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        return box;
    }

    private LinearLayout row() {
        LinearLayout box = new LinearLayout(this);
        box.setGravity(Gravity.CENTER_VERTICAL);
        return box;
    }

    private View line(int color) {
        View divider = new View(this);
        divider.setBackgroundColor(color);
        divider.setMinimumHeight(dp(1));
        return divider;
    }

    private void add(LinearLayout parent, View child, int gap) {
        LinearLayout.LayoutParams size = new LinearLayout.LayoutParams(FILL, AUTO);
        size.topMargin = dp(gap);
        parent.addView(child, size);
    }

    private TextView label(String text, int size, int color) {
        TextView view = new TextView(this);
        view.setText(text);
        view.setTextColor(color);
        view.setTextSize(size);
        view.setIncludeFontPadding(false);
        view.setLineSpacing(dp(3), 1);
        return view;
    }

    private TextView title(String text, int size, int color) {
        TextView view = label(text, size, color);
        view.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
        return view;
    }

    private Button button(String text, int bg, int fg, View.OnClickListener click) {
        Button button = new Button(this);
        button.setAllCaps(false);
        button.setText(text);
        button.setTextSize(15);
        button.setTextColor(fg);
        button.setBackground(surface(bg, 14));
        button.setMinHeight(dp(48));
        button.setPadding(dp(13), dp(10), dp(13), dp(10));
        button.setOnClickListener(click);
        return button;
    }

    private GradientDrawable surface(int color, int radius) {
        GradientDrawable shape = new GradientDrawable();
        shape.setColor(color);
        shape.setCornerRadius(dp(radius));
        return shape;
    }

    private int dp(int value) {
        return Math.round(getResources().getDisplayMetrics().density * value);
    }
}
