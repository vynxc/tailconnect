package dev.tailconnect.app;

import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.res.ColorStateList;
import android.graphics.Color;
import android.graphics.Typeface;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.util.TypedValue;
import android.view.View;
import android.view.WindowManager;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import androidx.appcompat.app.AppCompatActivity;
import androidx.core.graphics.Insets;
import androidx.core.view.ViewCompat;
import androidx.core.view.WindowCompat;
import androidx.core.view.WindowInsetsCompat;

import com.google.android.material.button.MaterialButton;
import com.google.android.material.card.MaterialCardView;
import com.google.android.material.checkbox.MaterialCheckBox;

import java.util.List;

/** Dark Material 3 control surface. It runs no VPN and asks for no VPN permission. */
public class MainActivity extends AppCompatActivity implements TailconnectState.Listener {
    private TextView statusView;
    private TextView codeView;
    private TextView policyView;
    private TextView agentView;
    private TextView errorView;
    private LinearLayout servicesBox;
    private MaterialButton startButton;
    private MaterialButton stopButton;
    private MaterialButton joinButton;
    private MaterialButton wifiButton;
    private MaterialCardView codeCard;
    private MaterialCheckBox loopback;
    private MaterialCheckBox persistent;
    private TextView codeLabel;
    private String serviceSignature = "";

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        getWindow().setFlags(WindowManager.LayoutParams.FLAG_SECURE, WindowManager.LayoutParams.FLAG_SECURE);
        getWindow().setStatusBarColor(color(com.google.android.material.R.attr.colorSurface));
        getWindow().setNavigationBarColor(color(com.google.android.material.R.attr.colorSurface));
        WindowCompat.setDecorFitsSystemWindows(getWindow(), false);
        View screen = buildUi();
        ViewCompat.setOnApplyWindowInsetsListener(screen, (view, insets) -> {
            Insets bars = insets.getInsets(WindowInsetsCompat.Type.systemBars()
                    | WindowInsetsCompat.Type.displayCutout());
            view.setPadding(bars.left, bars.top, bars.right, bars.bottom);
            return insets;
        });
        setContentView(screen);
        TailconnectState.addListener(this);
        if (Build.VERSION.SDK_INT >= 33
                && checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{android.Manifest.permission.POST_NOTIFICATIONS}, 7);
        }
    }

    @Override
    protected void onDestroy() {
        TailconnectState.removeListener(this);
        super.onDestroy();
    }

    private View buildUi() {
        int pad = dp(20);
        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setPadding(pad, pad, pad, dp(32));
        root.setBackgroundColor(color(com.google.android.material.R.attr.colorSurface));

        TextView title = text("Tailconnect", 34, Typeface.DEFAULT_BOLD,
                color(com.google.android.material.R.attr.colorOnSurface));
        root.addView(title);

        statusView = text("Stopped", 15, Typeface.DEFAULT_BOLD,
                color(com.google.android.material.R.attr.colorOnSurface));
        statusView.setPadding(0, dp(4), 0, dp(6));
        root.addView(statusView);

        LinearLayout controls = new LinearLayout(this);
        controls.setOrientation(LinearLayout.HORIZONTAL);
        controls.setPadding(0, dp(8), 0, dp(4));
        startButton = button("Start", true);
        startButton.setOnClickListener(v -> startTunnel());
        controls.addView(startButton, weight());
        stopButton = button("Stop", true);
        stopButton.setOnClickListener(v -> stopTunnel());
        controls.addView(stopButton, weight());
        root.addView(controls);
        joinButton = button("Join hub", false);
        joinButton.setOnClickListener(v -> joinHub());
        root.addView(joinButton);
        wifiButton = button("Share this Wi-Fi", false);
        wifiButton.setOnClickListener(v -> changeWifiSharing());
        root.addView(wifiButton);

        codeLabel = label("PAIR CODE", dp(20));
        root.addView(codeLabel);

        codeCard = card();
        LinearLayout codeBody = cardBody(codeCard, dp(18));
        codeView = text("—", 26, Typeface.MONOSPACE,
                color(com.google.android.material.R.attr.colorOnSurface));
        codeView.setTextIsSelectable(true);
        codeBody.addView(codeView);
        LinearLayout codeActions = new LinearLayout(this);
        codeActions.setOrientation(LinearLayout.HORIZONTAL);
        MaterialButton copy = button("Copy code", false);
        copy.setOnClickListener(v -> copyCode());
        codeActions.addView(copy, weight());
        MaterialButton share = button("Share link", false);
        share.setOnClickListener(v -> shareCode());
        codeActions.addView(share, weight());
        MaterialButton rotate = button("Rotate", false);
        rotate.setOnClickListener(v -> rotateCode());
        codeActions.addView(rotate, weight());
        codeBody.addView(codeActions);
        root.addView(codeCard, matchWrap());

        loopback = new MaterialCheckBox(this);
        loopback.setText("Allow this phone's localhost (ADB / local servers)");
        loopback.setTextSize(14);
        loopback.setTextColor(color(com.google.android.material.R.attr.colorOnSurfaceVariant));
        loopback.setPadding(0, dp(6), 0, dp(6));
        root.addView(loopback);

        persistent = new MaterialCheckBox(this);
        persistent.setText("Keep this code across restarts (long-lived credential)");
        persistent.setTextSize(14);
        persistent.setTextColor(color(com.google.android.material.R.attr.colorOnSurfaceVariant));
        persistent.setChecked(CodeStore.isEnabled(this));
        persistent.setPadding(0, dp(2), 0, dp(6));
        persistent.setOnCheckedChangeListener((b, checked) -> {
            CodeStore.setEnabled(this, checked);
            updateCodeLabel();
        });
        root.addView(persistent);

        root.addView(label("Shared network", dp(20)));
        policyView = text("No LAN shared", 14, Typeface.DEFAULT,
                color(com.google.android.material.R.attr.colorOnSurface));
        root.addView(policyView);
        agentView = text("Agent: not connected", 14, Typeface.DEFAULT,
                color(com.google.android.material.R.attr.colorOnSurfaceVariant));
        agentView.setPadding(0, dp(6), 0, 0);
        root.addView(agentView);

        errorView = text("", 14, Typeface.DEFAULT_BOLD,
                color(com.google.android.material.R.attr.colorError));
        errorView.setPadding(0, dp(10), 0, 0);
        root.addView(errorView);

        servicesBox = new LinearLayout(this);
        servicesBox.setOrientation(LinearLayout.VERTICAL);
        root.addView(servicesBox);

        updateCodeLabel();

        ScrollView scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        scroll.setBackgroundColor(color(com.google.android.material.R.attr.colorSurface));
        scroll.addView(root);
        return scroll;
    }

    private TextView label(String text, int topPadding) {
        TextView v = text(text, 14, Typeface.DEFAULT_BOLD,
                color(com.google.android.material.R.attr.colorPrimary));
        v.setPadding(0, topPadding, 0, dp(8));
        return v;
    }

    private TextView text(String value, int sp, Typeface face, int color) {
        TextView v = new TextView(this);
        v.setText(value);
        v.setTextSize(sp);
        v.setTextColor(color);
        v.setTypeface(face);
        return v;
    }

    private MaterialCardView card() {
        MaterialCardView c = new MaterialCardView(this);
        styleCard(c);
        return c;
    }

    private void styleCard(MaterialCardView c) {
        c.setCardBackgroundColor(color(com.google.android.material.R.attr.colorSurfaceVariant));
        c.setStrokeColor(color(com.google.android.material.R.attr.colorOutline));
        c.setStrokeWidth(dp(1));
        c.setRadius(dp(22));
        c.setCardElevation(0);
    }

    private LinearLayout cardBody(MaterialCardView card, int pad) {
        LinearLayout body = new LinearLayout(this);
        body.setOrientation(LinearLayout.VERTICAL);
        body.setPadding(pad, pad, pad, pad);
        card.addView(body, matchWrap());
        return body;
    }

    private MaterialButton button(String text, boolean filled) {
        MaterialButton b = new MaterialButton(this);
        b.setText(text);
        b.setAllCaps(false);
        b.setCornerRadius(dp(18));
        b.setInsetTop(0);
        b.setInsetBottom(0);
        b.setTextSize(14);
        if (filled) {
            b.setBackgroundTintList(ColorStateList.valueOf(color(com.google.android.material.R.attr.colorPrimary)));
            b.setTextColor(color(com.google.android.material.R.attr.colorOnPrimary));
            b.setStrokeWidth(0);
        } else {
            b.setBackgroundTintList(ColorStateList.valueOf(Color.TRANSPARENT));
            b.setTextColor(color(com.google.android.material.R.attr.colorPrimary));
            b.setStrokeColor(ColorStateList.valueOf(color(com.google.android.material.R.attr.colorOutline)));
            b.setStrokeWidth(dp(1));
        }
        return b;
    }

    private LinearLayout.LayoutParams matchWrap() {
        return new LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT);
    }

    private LinearLayout.LayoutParams weight() {
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f);
        lp.setMargins(dp(3), 0, dp(3), 0);
        return lp;
    }

    private int dp(int value) {
        return Math.round(value * getResources().getDisplayMetrics().density);
    }

    private int color(int attr) {
        TypedValue tv = new TypedValue();
        if (getTheme().resolveAttribute(attr, tv, true)) {
            if (tv.resourceId != 0) return getResources().getColor(tv.resourceId, getTheme());
            return tv.data;
        }
        return Color.WHITE;
    }

    private void updateCodeLabel() {
        if (codeLabel == null || persistent == null) return;
        codeLabel.setText(persistent.isChecked() ? "Saved pairing code" : "Session pairing code");
    }

    private void rotateCode() {
        boolean wasRunning = TailconnectState.get().running;
        CodeStore.clear(this);
        TailconnectState.set(TailconnectState.Snapshot.empty());
        stopService(new Intent(this, TailconnectService.class));
        if (wasRunning) {
            new Handler(Looper.getMainLooper()).postDelayed(this::startTunnel, 800);
        } else {
            Toast.makeText(this, "Next start will use a new code", Toast.LENGTH_SHORT).show();
        }
    }

    private void joinHub() {
        LinearLayout form = new LinearLayout(this);
        form.setOrientation(LinearLayout.VERTICAL);
        form.setPadding(dp(24), dp(8), dp(24), 0);
        android.widget.EditText code = new android.widget.EditText(this);
        code.setSingleLine(true);
        code.setInputType(android.text.InputType.TYPE_CLASS_TEXT | android.text.InputType.TYPE_TEXT_VARIATION_PASSWORD);
        boolean saved = CodeStore.loadHub(this) != null;
        code.setHint(saved ? "Leave blank to use saved pairing" : "Pairing code");
        form.addView(code);
        MaterialCheckBox wifi = new MaterialCheckBox(this);
        wifi.setText("Share this Wi-Fi");
        Net.LanInfo lan = Net.activeLanInfo(this);
        android.net.ConnectivityManager cm = getSystemService(android.net.ConnectivityManager.class);
        android.net.Network network = cm.getActiveNetwork();
        wifi.setEnabled(network != null && lan.type.equals("wifi") && !lan.prefix.isEmpty());
        form.addView(wifi);
        new androidx.appcompat.app.AlertDialog.Builder(this).setTitle("Join hub").setView(form)
            .setNegativeButton("Cancel", null).setPositiveButton("Connect", (dialog, which) -> {
                String entered = code.getText().toString().trim();
                if (!entered.isEmpty()) {
                    entered = entered.toUpperCase(java.util.Locale.ROOT).replace("-", "").replace(" ", "");
                    if (!entered.matches("[23456789ABCDEFGHJKMNPQRSTVWXYZ]{13}")) {
                        Toast.makeText(this, "Enter the 13-character hub code", Toast.LENGTH_SHORT).show();
                        return;
                    }
                    CodeStore.saveHub(this, entered);
                }
                if ((!entered.isEmpty() && !entered.equals(CodeStore.loadHub(this))) || CodeStore.loadHub(this)==null) {
                    Toast.makeText(this, "Could not save pairing code", Toast.LENGTH_SHORT).show();
                    return;
                }
                connectHub(TailconnectService.ACTION_JOIN, wifi.isChecked() ? network : null, lan.prefix);
            }).show();
    }

    private void connectHub(String action, android.net.Network approved, String prefix) {
        Intent intent = new Intent(this, TailconnectService.class).setAction(action);
        if (approved != null) {
            intent.putExtra("approvedNetwork", approved.getNetworkHandle());
            intent.putExtra("approvedPrefix", prefix);
        }
        startForegroundService(intent);
    }

    private void changeWifiSharing() {
        if (!TailconnectState.get().policy.isEmpty()) {
            connectHub(TailconnectService.ACTION_WIFI, null, "");
            return;
        }
        android.net.Network network = getSystemService(android.net.ConnectivityManager.class).getActiveNetwork();
        Net.LanInfo lan = Net.activeLanInfo(this);
        if (network == null || !"wifi".equals(lan.type) || lan.prefix.isEmpty()) {
            Toast.makeText(this, "Connect to a private Wi-Fi network first", Toast.LENGTH_SHORT).show();
            return;
        }
        new androidx.appcompat.app.AlertDialog.Builder(this)
                .setMessage("Share devices on " + lan.prefix + " with the hub?")
                .setNegativeButton("Cancel", null)
                .setPositiveButton("Share", (dialog, which) -> connectHub(TailconnectService.ACTION_WIFI, network, lan.prefix))
                .show();
    }

    private void startTunnel() {
        CodeStore.setEnabled(this, persistent.isChecked());
        Intent i = new Intent(this, TailconnectService.class);
        i.putExtra(TailconnectService.EXTRA_LOOPBACK, loopback.isChecked());
        i.putExtra(TailconnectService.EXTRA_PERSISTENT, persistent.isChecked());
        if (Build.VERSION.SDK_INT >= 26) startForegroundService(i);
        else startService(i);
        Toast.makeText(this, "Starting…", Toast.LENGTH_SHORT).show();
    }

    private void stopTunnel() {
        stopService(new Intent(this, TailconnectService.class));
    }

    private void copyCode() {
        TailconnectState.Snapshot s = TailconnectState.get();
        if (s.code.isEmpty()) return;
        ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
        if (cm != null) {
            cm.setPrimaryClip(ClipData.newPlainText("Tailconnect pair code", s.code));
            Toast.makeText(this, "Code copied", Toast.LENGTH_SHORT).show();
        }
    }

    private void shareCode() {
        TailconnectState.Snapshot s = TailconnectState.get();
        if (s.code.isEmpty()) return;
        String text = s.link.isEmpty() ? s.code : s.link;
        Intent i = new Intent(Intent.ACTION_SEND);
        i.setType("text/plain");
        i.putExtra(Intent.EXTRA_TEXT, text);
        startActivity(Intent.createChooser(i, "Share pairing code"));
    }

    @Override
    public void onState(TailconnectState.Snapshot s) {
        runOnUiThread(() -> render(s));
    }

    private void render(TailconnectState.Snapshot s) {
        boolean hubMode = s.running && getSharedPreferences("session", MODE_PRIVATE).getBoolean("join", false);
        String idle = hubMode ? "Connecting to hub" : "Waiting for agent";
        statusView.setText(s.running ? (s.agentConnected ? "Connected" : idle) : "Stopped");
        codeView.setText(s.code.isEmpty() ? "—" : s.code);
        policyView.setText(s.policy.isEmpty() ? "No LAN shared" : s.policy);
        agentView.setVisibility(s.agentConnected ? View.VISIBLE : View.GONE);
        agentView.setText(s.agentConnected
                ? "Agent: " + (s.agentName.isEmpty() ? "connected" : s.agentName)
                : "Agent: not connected");
        errorView.setText(s.error);
        errorView.setVisibility(s.error.isEmpty() ? View.GONE : View.VISIBLE);
        wifiButton.setVisibility(hubMode ? View.VISIBLE : View.GONE);
        wifiButton.setText(s.policy.isEmpty() ? "Share this Wi-Fi" : "Stop sharing Wi-Fi");
        codeCard.setVisibility(hubMode ? View.GONE : View.VISIBLE);
        codeLabel.setVisibility(hubMode ? View.GONE : View.VISIBLE);
        persistent.setVisibility(hubMode ? View.GONE : View.VISIBLE);
        loopback.setVisibility(hubMode ? View.GONE : View.VISIBLE);
        joinButton.setVisibility(s.running ? View.GONE : View.VISIBLE);
        startButton.setVisibility(s.running ? View.GONE : View.VISIBLE);
        stopButton.setVisibility(s.running ? View.VISIBLE : View.GONE);
        loopback.setEnabled(!s.running);
        persistent.setEnabled(!s.running);
        updateCodeLabel();

        StringBuilder sig = new StringBuilder();
        for (TailconnectState.Service svc : s.services) {
            sig.append(svc.id).append('|').append(svc.port).append('|').append(svc.url).append(';');
        }
        if (!sig.toString().equals(serviceSignature)) {
            serviceSignature = sig.toString();
            renderServices(s.services);
        }
    }

    private void renderServices(List<TailconnectState.Service> services) {
        servicesBox.removeAllViews();
        if (!services.isEmpty()) servicesBox.addView(label("Agent services", dp(20)));
        for (TailconnectState.Service svc : services) {
            MaterialCardView card = card();
            LinearLayout body = cardBody(card, dp(16));
            TextView label = text(svc.label.isEmpty() ? svc.id : svc.label, 16, Typeface.DEFAULT_BOLD,
                    color(com.google.android.material.R.attr.colorOnSurface));
            body.addView(label);
            TextView url = text(svc.url, 12, Typeface.MONOSPACE,
                    color(com.google.android.material.R.attr.colorOnSurfaceVariant));
            url.setTextIsSelectable(true);
            url.setPadding(0, dp(4), 0, dp(10));
            body.addView(url);
            MaterialButton open = button("Open in browser", false);
            open.setOnClickListener(v -> {
                try {
                    startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(svc.url)));
                } catch (Exception e) {
                    Toast.makeText(this, "No browser for " + svc.url, Toast.LENGTH_SHORT).show();
                }
            });
            if (svc.url.startsWith("http://") || svc.url.startsWith("https://")) body.addView(open, matchWrap());
            LinearLayout.LayoutParams lp = matchWrap();
            lp.setMargins(0, dp(4), 0, dp(8));
            servicesBox.addView(card, lp);
        }
    }
}
