package app.raychat;

import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.os.Build;
import android.graphics.Typeface;
import android.net.Uri;
import android.os.Bundle;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * Raychat for Android. Three states: not connected to Sol (a native screen with Connect), starting
 * or stopped (a native screen with what happened), and running (the Raychat UI in a WebView,
 * served by the backend on loopback). Everything a person does in the UI goes through Raychat's
 * own actions, exactly as on desktop.
 */
public class MainActivity extends Activity implements Backend.Listener {
    private static final int CONNECT = 1;
    /** Sol's package: only Sol may answer CONNECT. */
    static final String SOL_PACKAGE = "app.sol";

    private WebView web;
    private String origin;
    /** A conversation to open (from a notification) once the UI is loaded. */
    private String openPeer;

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        openPeer = getIntent().getStringExtra("peer");
        Backend.addListener(this);
        render(null);
    }

    @Override
    protected void onNewIntent(Intent i) {
        super.onNewIntent(i);
        String peer = i.getStringExtra("peer");
        if (peer == null) return;
        if (web != null && origin != null && web.getParent() != null) web.loadUrl(origin + "/#" + Uri.encode(peer));
        else openPeer = peer;
    }

    private SharedPreferences prefs() { return RaychatService.prefs(this); }

    /** Shows the connect screen (with msg) or starts the backend. */
    private void render(String msg) {
        String api = prefs().getString("api", null), token = prefs().getString("token", null);
        if (api == null || token == null) {
            screen(msg != null ? msg : "Raychat sends end-to-end encrypted messages to your Sol contacts. "
                    + "Connect it to Sol on this phone to begin.", "Connect to Sol", new Runnable() {
                public void run() { connect(); }
            }, null, null);
            return;
        }
        screen("Starting Raychat…", null, null, null, null);
        askToNotify();
        RaychatService.start(this);
    }

    /** Android 13+: notifications need the person's permission; ask once connected. */
    private void askToNotify() {
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission("android.permission.POST_NOTIFICATIONS") != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{"android.permission.POST_NOTIFICATIONS"}, 2);
        }
    }

    @Override
    public void ready(String url, String secret) {
        if (isFinishing() || isDestroyed()) return;
        origin = url;
        CookieManager cm = CookieManager.getInstance();
        cm.setCookie(url, "raychat_ui=" + secret + "; Path=/; HttpOnly; SameSite=Strict");
        cm.flush();
        if (web == null) web = makeWebView();
        if (web.getParent() == null) setContentView(web);
        web.loadUrl(url + "/" + (openPeer != null ? "#" + Uri.encode(openPeer) : ""));
        openPeer = null;
    }

    @Override
    public void stopped(int code) {
        if (isFinishing() || isDestroyed()) return;
        dropWebView();
        if (code == Backend.EXIT_UNAUTHORIZED) {
            prefs().edit().remove("token").remove("api").apply(); // the service does it too; order is not guaranteed
            render("Sol no longer accepts Raychat on this phone (it was removed in Sol, or connected again). Connect again to continue.");
            return;
        }
        screen("Raychat could not reach Sol. Open Sol so it is running; Raychat keeps trying.", "Try now", new Runnable() {
            public void run() { Backend.stop(); render(null); }
        }, "Connect again", new Runnable() {
            public void run() { connect(); }
        });
    }

    // ---- connecting (Sol's android/README.md "For Android developers") ----

    /**
     * Pinned to Sol's package: any app can declare the action, and one that answered would hand us
     * a token and a loopback "api" of its own, and see who we talk to.
     */
    private void connect() {
        try (InputStream input = getResources().openRawResource(R.raw.sol_connect)) {
            ByteArrayOutputStream buffer = new ByteArrayOutputStream();
            byte[] bytes = new byte[1024];
            for (int n; (n = input.read(bytes)) != -1;) buffer.write(bytes, 0, n);
            JSONObject manifest = new JSONObject(new String(buffer.toByteArray(), StandardCharsets.UTF_8));
            manifest.put("version", getPackageManager().getPackageInfo(getPackageName(), 0).versionName);
            if (!BuildConfig.CHANNEL) manifest.remove("updates");
            Intent i = new Intent("app.sol.action.CONNECT")
                    .setPackage(SOL_PACKAGE)
                    .putExtra("app_id", "raychat")
                    .putExtra("manifest", manifest.toString());
            startActivityForResult(i, CONNECT);
        } catch (IOException | JSONException | PackageManager.NameNotFoundException e) {
            screen("Raychat could not read its Sol registration. Check the installed build.", null, null, null, null);
        } catch (ActivityNotFoundException e) {
            screen("Sol is not installed on this phone. Install Sol, set it up, then connect.", "Connect to Sol", new Runnable() {
                public void run() { connect(); }
            }, null, null);
        }
    }

    @Override
    protected void onActivityResult(int req, int res, Intent data) {
        super.onActivityResult(req, res, data);
        if (req != CONNECT) return;
        String id = data == null ? null : data.getStringExtra("app_id");
        String token = data == null ? null : data.getStringExtra("token");
        String api = data == null ? null : data.getStringExtra("api");
        if (res == RESULT_OK && token != null && api != null && api.startsWith("http://127.0.0.1:") && (id == null || id.equals("raychat"))) {
            prefs().edit().putString("api", api).putString("token", token).apply();
            Backend.stop(); // a backend still running holds the old token
            render(null);
            return;
        }
        String err = data == null ? "canceled" : String.valueOf(data.getStringExtra("error"));
        String msg;
        switch (err) {
            case "denied": msg = "You did not allow Raychat in Sol."; break;
            case "not_set_up": msg = "Sol is not set up yet. Open Sol, set it up, then connect."; break;
            case "canceled": msg = "Connecting was canceled."; break;
            case "not_for_result": msg = "Sol did not see who asked. Update Raychat and Sol, then connect again."; break;
            default: msg = "Sol could not connect Raychat (" + err + ").";
        }
        if (prefs().getString("token", null) != null) {
            render(null); // still connected from before
            return;
        }
        render(msg);
    }

    // ---- the WebView ----

    private WebView makeWebView() {
        WebView w = new WebView(this);
        WebSettings s = w.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        s.setGeolocationEnabled(false);
        s.setSupportMultipleWindows(false);
        w.setWebChromeClient(new WebChromeClient()); // JS confirm() dialogs
        w.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest r) {
                Uri u = r.getUrl();
                // Only Raychat's own origin loads here; nothing in the UI links elsewhere.
                return origin == null || !(u.getScheme() + "://" + u.getAuthority()).equals(origin);
            }

            @Override
            public boolean onRenderProcessGone(WebView v, RenderProcessGoneDetail d) {
                dropWebView();
                render(null);
                return true;
            }
        });
        w.addJavascriptInterface(new AndroidBridge(), "RaychatAndroid");
        return w;
    }

    private void dropWebView() {
        if (web == null) return;
        ViewGroup parent = (ViewGroup) web.getParent();
        if (parent != null) parent.removeView(web);
        web.destroy();
        web = null;
    }

    /** What the page may ask of Android: only sharing an export the person asked for. */
    final class AndroidBridge {
        @JavascriptInterface
        public void share(final String filename, final String text) {
            runOnUiThread(new Runnable() {
                public void run() {
                    Intent send = new Intent(Intent.ACTION_SEND).setType("text/markdown")
                            .putExtra(Intent.EXTRA_SUBJECT, filename).putExtra(Intent.EXTRA_TEXT, text);
                    startActivity(Intent.createChooser(send, "Export conversation"));
                }
            });
        }
    }

    @Override
    public void onBackPressed() {
        if (web == null || web.getParent() == null) {
            super.onBackPressed();
            return;
        }
        web.evaluateJavascript("globalThis.raychatBack ? globalThis.raychatBack() : false", new ValueCallback<String>() {
            public void onReceiveValue(String v) {
                if (!"true".equals(v)) moveTaskToBack(true); // keep the backend: messages keep coming
            }
        });
    }

    @Override
    protected void onDestroy() {
        // The backend stays: RaychatService keeps it running for notifications.
        Backend.removeListener(this);
        dropWebView();
        super.onDestroy();
    }

    // ---- native screens ----

    private void screen(String text, String button, final Runnable action, String button2, final Runnable action2) {
        int pad = dp(24);
        LinearLayout col = new LinearLayout(this);
        col.setOrientation(LinearLayout.VERTICAL);
        col.setGravity(Gravity.CENTER);
        col.setPadding(pad, pad, pad, pad);
        TextView title = new TextView(this);
        title.setText("Raychat");
        title.setTextSize(28);
        title.setTypeface(Typeface.DEFAULT_BOLD);
        title.setTextColor(getColor(R.color.label));
        title.setGravity(Gravity.CENTER);
        col.addView(title);
        TextView body = new TextView(this);
        body.setText(text);
        body.setTextSize(16);
        body.setTextColor(getColor(R.color.label2));
        body.setGravity(Gravity.CENTER);
        body.setPadding(0, dp(12), 0, dp(20));
        col.addView(body);
        if (button != null) col.addView(button(button, action));
        if (button2 != null) col.addView(button(button2, action2));
        setContentView(col);
    }

    private Button button(String label, final Runnable action) {
        Button b = new Button(this);
        b.setText(label);
        b.setAllCaps(false);
        b.setOnClickListener(new View.OnClickListener() {
            public void onClick(View v) { action.run(); }
        });
        return b;
    }

    private int dp(int v) { return Math.round(v * getResources().getDisplayMetrics().density); }
}
