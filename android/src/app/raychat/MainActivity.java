package app.raychat;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.ActivityNotFoundException;
import android.content.ClipData;
import android.content.DialogInterface;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.media.AudioDeviceCallback;
import android.media.AudioDeviceInfo;
import android.media.AudioManager;
import android.os.Build;
import android.os.PowerManager;
import android.graphics.Typeface;
import android.net.Uri;
import android.os.Bundle;
import android.os.Parcelable;
import android.provider.DocumentsContract;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowManager;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
import android.webkit.PermissionRequest;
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
import android.widget.Toast;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.io.File;
import java.io.IOException;
import java.io.OutputStream;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.List;
import java.util.Set;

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
    private static final int CONNECT = 1, NOTIFY = 2, MEDIA = 3, PICK = 4, SAVE = 5;
    /**
     * What Raychat asks Sol for. blobs: encrypted attachments and voice messages; dial: the call's
     * media stream to the other person's computer. A phone connected
     * before a scope was added is asked once to connect again (prefs "scopes" holds what was asked).
     */
    static final String[] SCOPES = {"feeds", "blobs", "people", "dial", "inbox"};
    /** Sol's package: only Sol may answer CONNECT. */
    static final String SOL_PACKAGE = "app.sol";

    private WebView web;
    private String origin;
    private String secret;
    /** A conversation to open (from a notification) once the UI is loaded. */
    private String openPeer;
    /** Files or text another app shared, handed to the page once it has loaded. */
    private List<Uri> sharedFiles = new ArrayList<>();
    private String sharedText;
    private boolean pageLoaded;
    /** The page's open file chooser, the camera/mic request waiting on Android's prompt, a Save in progress. */
    private ValueCallback<Uri[]> picking;
    private PermissionRequest media;
    private String[] saving;
    private boolean askedScopes;
    /** A call the ring notification asked to show or answer ({id, act}), once the page is there. */
    private String[] pendingCall;
    /** Call audio: on while a call runs; speaker or the earpiece (a headset when one is plugged in). */
    private boolean callAudioOn, callSpeaker;
    private PowerManager.WakeLock proximity;
    private final AudioDeviceCallback devices = new AudioDeviceCallback() {
        @Override public void onAudioDevicesAdded(AudioDeviceInfo[] added) { if (callAudioOn) routeAudio(); }
        @Override public void onAudioDevicesRemoved(AudioDeviceInfo[] removed) { if (callAudioOn) routeAudio(); }
    };

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        if (!takeCall(getIntent())) openPeer = getIntent().getStringExtra("peer");
        takeShare(getIntent());
        Files.clearOpen(this);
        Backend.addListener(this);
        render(null);
    }

    @Override
    protected void onNewIntent(Intent i) {
        super.onNewIntent(i);
        if (takeCall(i)) {
            if (pageLoaded) deliverCall();
            return;
        }
        if (takeShare(i)) {
            if (pageLoaded) deliverShare();
            return;
        }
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
            requestPermissions(new String[]{"android.permission.POST_NOTIFICATIONS"}, NOTIFY);
        }
    }

    @Override
    public void ready(String url, String secret) {
        if (isFinishing() || isDestroyed()) return;
        origin = url;
        this.secret = secret;
        pageLoaded = false;
        CookieManager cm = CookieManager.getInstance();
        cm.setCookie(url, "raychat_ui=" + secret + "; Path=/; HttpOnly; SameSite=Strict");
        cm.flush();
        if (web == null) web = makeWebView();
        if (web.getParent() == null) setContentView(web);
        web.loadUrl(url + "/" + (openPeer != null ? "#" + Uri.encode(openPeer) : ""));
        openPeer = null;
        askScopes();
    }

    /** A phone connected before blobs or calls existed: offer once per run to connect again; "Not now" keeps chatting. */
    private void askScopes() {
        Set<String> had = new HashSet<>(Arrays.asList(prefs().getString("scopes", "feeds,people,inbox").split(",")));
        if (askedScopes || had.containsAll(Arrays.asList(SCOPES))) return;
        askedScopes = true;
        new AlertDialog.Builder(this)
                .setTitle("Connect Raychat again")
                .setMessage("Raychat can now send files and voice messages and make calls to your computer. Sol needs to allow it to store encrypted files and connect calls. Your chats stay as they are.")
                .setPositiveButton("Connect again", new DialogInterface.OnClickListener() {
                    public void onClick(DialogInterface d, int w) { connect(); }
                })
                .setNegativeButton("Not now", null)
                .show();
    }

    @Override
    public void stopped(int code) {
        if (isFinishing() || isDestroyed()) return;
        dropWebView();
        pageLoaded = false;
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
        if (req == PICK) { picked(res, data); return; }
        if (req == SAVE) { saveTo(res == RESULT_OK && data != null ? data.getData() : null); return; }
        if (req != CONNECT) return;
        String id = data == null ? null : data.getStringExtra("app_id");
        String token = data == null ? null : data.getStringExtra("token");
        String api = data == null ? null : data.getStringExtra("api");
        if (res == RESULT_OK && token != null && api != null && api.startsWith("http://127.0.0.1:") && (id == null || id.equals("raychat"))) {
            prefs().edit().putString("api", api).putString("token", token).putString("scopes", String.join(",", SCOPES)).apply();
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
        w.setWebChromeClient(new WebChromeClient() { // also JS confirm() dialogs
            @Override
            public boolean onShowFileChooser(WebView v, ValueCallback<Uri[]> cb, FileChooserParams p) {
                if (picking != null) picking.onReceiveValue(null);
                picking = cb;
                Intent i = p.createIntent();
                if (p.getMode() == FileChooserParams.MODE_OPEN_MULTIPLE) i.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
                try {
                    startActivityForResult(Intent.createChooser(i, "Attach"), PICK);
                } catch (ActivityNotFoundException e) {
                    picking = null;
                    return false;
                }
                return true;
            }

            @Override
            public void onPermissionRequest(PermissionRequest r) { askMedia(r); }

            @Override
            public void onPermissionRequestCanceled(PermissionRequest r) {
                if (media == r) media = null;
            }
        });
        w.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest r) {
                Uri u = r.getUrl();
                // Only Raychat's own origin loads here; nothing in the UI links elsewhere.
                return origin == null || !(u.getScheme() + "://" + u.getAuthority()).equals(origin);
            }

            @Override
            public void onPageFinished(WebView v, String url) {
                if (origin == null || !url.startsWith(origin + "/")) return;
                pageLoaded = true;
                deliverShare();
                deliverCall();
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

    // ---- camera and microphone for the page ----

    /**
     * The page's getUserMedia: only Raychat's own origin, only audio and video, and only with the
     * person's Android permission (asked here when missing). A denial reaches the page as
     * NotAllowedError, which it explains.
     */
    private void askMedia(PermissionRequest r) {
        Uri o = r.getOrigin();
        if (origin == null || o == null || !(o.getScheme() + "://" + o.getAuthority()).equals(origin)) { r.deny(); return; }
        List<String> need = new ArrayList<>();
        for (String res : r.getResources()) {
            String perm = permFor(res);
            if (perm == null) { r.deny(); return; }
            if (checkSelfPermission(perm) != PackageManager.PERMISSION_GRANTED && !need.contains(perm)) need.add(perm);
        }
        if (need.isEmpty()) { r.grant(r.getResources()); return; }
        if (media != null) media.deny();
        media = r;
        requestPermissions(need.toArray(new String[0]), MEDIA);
    }

    private static String permFor(String res) {
        if (PermissionRequest.RESOURCE_AUDIO_CAPTURE.equals(res)) return Manifest.permission.RECORD_AUDIO;
        if (PermissionRequest.RESOURCE_VIDEO_CAPTURE.equals(res)) return Manifest.permission.CAMERA;
        return null;
    }

    @Override
    public void onRequestPermissionsResult(int req, String[] perms, int[] results) {
        super.onRequestPermissionsResult(req, perms, results);
        if (req != MEDIA || media == null) return;
        PermissionRequest r = media;
        media = null;
        List<String> ok = new ArrayList<>();
        for (String res : r.getResources()) {
            if (checkSelfPermission(permFor(res)) == PackageManager.PERMISSION_GRANTED) ok.add(res);
        }
        // All or nothing: a call that asked for the camera and the mic gets neither unless both
        // are allowed, so the page never thinks it is sending video it is not.
        if (ok.size() == r.getResources().length) r.grant(r.getResources()); else r.deny();
    }

    // ---- calls: the lock screen, answering from the notification, audio routing ----

    /** Keeps a call intent from the ring notification; true when the intent was one. */
    private boolean takeCall(Intent i) {
        String id = i == null ? null : i.getStringExtra("call");
        String act = i == null ? null : i.getStringExtra("call_act");
        if (id == null || act == null || !(act.equals("show") || act.equals("voice") || act.equals("video"))) return false;
        pendingCall = new String[]{id, act};
        if (!act.equals("show")) Notifier.stopRing(this, id);
        overLock(true, true);
        setIntent(new Intent(this, MainActivity.class)); // a rotation must not answer twice
        return true;
    }

    /** Hands the call to the page: it shows the ringing call, or answers it as the button said. */
    private void deliverCall() {
        if (pendingCall == null || web == null || !pageLoaded) return;
        String[] c = pendingCall;
        pendingCall = null;
        web.evaluateJavascript("globalThis.raychatCallAction && globalThis.raychatCallAction(" + JSONObject.quote(c[0]) + ", " + JSONObject.quote(c[1]) + ")", null);
    }

    /**
     * Over the lock screen only while the call screen is up (and the screen turned on for a ring):
     * once the call screen closes, the lock screen covers Raychat again, so a locked phone never
     * opens onto the chats.
     */
    private void overLock(boolean on, boolean wake) {
        if (Build.VERSION.SDK_INT >= 27) {
            setShowWhenLocked(on);
            setTurnScreenOn(on && wake);
        } else if (on) {
            getWindow().addFlags(WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED | (wake ? WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON : 0));
        } else {
            getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED | WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON);
        }
    }

    private void callAudio(boolean on, boolean speaker) {
        AudioManager am = getSystemService(AudioManager.class);
        if (on && !callAudioOn) {
            am.registerAudioDeviceCallback(devices, null);
            RaychatService.inCall(this, true);
        }
        if (!on && callAudioOn) am.unregisterAudioDeviceCallback(devices);
        callAudioOn = on;
        callSpeaker = speaker;
        if (on) {
            am.setMode(AudioManager.MODE_IN_COMMUNICATION);
            setVolumeControlStream(AudioManager.STREAM_VOICE_CALL);
            routeAudio();
            return;
        }
        if (Build.VERSION.SDK_INT >= 31) am.clearCommunicationDevice();
        else { am.setSpeakerphoneOn(false); if (am.isBluetoothScoOn()) { am.setBluetoothScoOn(false); am.stopBluetoothSco(); } }
        am.setMode(AudioManager.MODE_NORMAL);
        setVolumeControlStream(AudioManager.USE_DEFAULT_STREAM_TYPE);
        nearEar(false);
        RaychatService.inCall(this, false);
    }

    /** Speaker when asked; otherwise a headset when one is connected, else the earpiece. */
    private void routeAudio() {
        AudioManager am = getSystemService(AudioManager.class);
        boolean headset = false;
        if (Build.VERSION.SDK_INT >= 31) {
            AudioDeviceInfo pick = null, ear = null, spk = null;
            for (AudioDeviceInfo d : am.getAvailableCommunicationDevices()) {
                switch (d.getType()) {
                    case AudioDeviceInfo.TYPE_BUILTIN_SPEAKER: spk = d; break;
                    case AudioDeviceInfo.TYPE_BUILTIN_EARPIECE: ear = d; break;
                    case AudioDeviceInfo.TYPE_WIRED_HEADSET: case AudioDeviceInfo.TYPE_WIRED_HEADPHONES:
                    case AudioDeviceInfo.TYPE_USB_HEADSET: case AudioDeviceInfo.TYPE_BLUETOOTH_SCO: case AudioDeviceInfo.TYPE_BLE_HEADSET:
                        if (pick == null) pick = d;
                        break;
                    default: break;
                }
            }
            headset = pick != null;
            AudioDeviceInfo to = callSpeaker ? spk : (pick != null ? pick : ear);
            if (to != null) am.setCommunicationDevice(to);
        } else {
            for (AudioDeviceInfo d : am.getDevices(AudioManager.GET_DEVICES_OUTPUTS)) {
                int t = d.getType();
                if (t == AudioDeviceInfo.TYPE_WIRED_HEADSET || t == AudioDeviceInfo.TYPE_WIRED_HEADPHONES || t == AudioDeviceInfo.TYPE_USB_HEADSET || t == AudioDeviceInfo.TYPE_BLUETOOTH_SCO) headset = true;
            }
            am.setSpeakerphoneOn(callSpeaker);
            boolean sco = !callSpeaker && am.isBluetoothScoAvailableOffCall() && hasOutput(am, AudioDeviceInfo.TYPE_BLUETOOTH_SCO);
            if (sco && !am.isBluetoothScoOn()) { am.startBluetoothSco(); am.setBluetoothScoOn(true); }
            if (!sco && am.isBluetoothScoOn()) { am.setBluetoothScoOn(false); am.stopBluetoothSco(); }
        }
        nearEar(!callSpeaker && !headset);
    }

    private static boolean hasOutput(AudioManager am, int type) {
        for (AudioDeviceInfo d : am.getDevices(AudioManager.GET_DEVICES_OUTPUTS)) if (d.getType() == type) return true;
        return false;
    }

    /** The screen goes dark against the cheek during an earpiece call, as in a phone call. */
    private void nearEar(boolean on) {
        PowerManager pm = getSystemService(PowerManager.class);
        if (on && proximity == null && pm.isWakeLockLevelSupported(PowerManager.PROXIMITY_SCREEN_OFF_WAKE_LOCK)) {
            proximity = pm.newWakeLock(PowerManager.PROXIMITY_SCREEN_OFF_WAKE_LOCK, "raychat:call");
            proximity.acquire(4 * 60 * 60 * 1000L);
        } else if (!on && proximity != null) {
            if (proximity.isHeld()) proximity.release();
            proximity = null;
        }
    }

    // ---- files: picking, sharing in, saving, opening with another app ----

    private void picked(int res, Intent data) {
        ValueCallback<Uri[]> cb = picking;
        picking = null;
        if (cb == null) return;
        if (res != RESULT_OK || data == null) { cb.onReceiveValue(null); return; }
        List<Uri> out = new ArrayList<>();
        ClipData clip = data.getClipData();
        if (clip != null) for (int i = 0; i < clip.getItemCount(); i++) if (clip.getItemAt(i).getUri() != null) out.add(clip.getItemAt(i).getUri());
        if (out.isEmpty() && data.getData() != null) out.add(data.getData());
        cb.onReceiveValue(out.isEmpty() ? null : out.toArray(new Uri[0]));
    }

    /** Keeps what another app shared with Raychat; true when the intent was a share. */
    private boolean takeShare(Intent i) {
        if (i == null) return false;
        String a = i.getAction();
        if (!Intent.ACTION_SEND.equals(a) && !Intent.ACTION_SEND_MULTIPLE.equals(a)) return false;
        List<Uri> uris = new ArrayList<>();
        if (Intent.ACTION_SEND_MULTIPLE.equals(a)) {
            ArrayList<Parcelable> l = i.getParcelableArrayListExtra(Intent.EXTRA_STREAM);
            if (l != null) for (Parcelable p : l) if (p instanceof Uri) uris.add((Uri) p);
        } else {
            Parcelable p = i.getParcelableExtra(Intent.EXTRA_STREAM);
            if (p instanceof Uri) uris.add((Uri) p);
        }
        for (Uri u : new ArrayList<>(uris)) if (!"content".equals(u.getScheme())) uris.remove(u); // never file:// paths into our own storage
        CharSequence text = i.getCharSequenceExtra(Intent.EXTRA_TEXT);
        sharedFiles = uris;
        sharedText = text == null ? null : text.toString();
        setIntent(new Intent(this, MainActivity.class)); // a rotation or return must not share twice
        return true;
    }

    /**
     * Uploads shared files to the backend (encrypted there, kept until sent or expired) and hands
     * the page their upload ids, so the person picks a chat and sends; nothing is sent here.
     */
    private void deliverShare() {
        if (origin == null || web == null || (sharedFiles.isEmpty() && sharedText == null)) return;
        final List<Uri> files = sharedFiles;
        final String text = sharedText;
        sharedFiles = new ArrayList<>();
        sharedText = null;
        final String o = origin, sec = secret;
        if (!files.isEmpty()) toast(files.size() == 1 ? "Preparing the file…" : "Preparing " + files.size() + " files…");
        new Thread(new Runnable() {
            public void run() {
                final JSONArray items = new JSONArray();
                String err = null;
                for (Uri u : files) {
                    try {
                        items.put(Files.upload(getContentResolver(), u, o, sec));
                    } catch (IOException | JSONException | SecurityException e) {
                        err = e instanceof IOException ? Files.explain((IOException) e) : "Raychat could not read a shared file.";
                    }
                }
                if (text != null) {
                    try { items.put(new JSONObject().put("text", text)); } catch (JSONException ignored) { /* a string always fits */ }
                }
                final String fail = err;
                runOnUiThread(new Runnable() {
                    public void run() {
                        if (fail != null) toast(fail);
                        if (web != null && items.length() > 0) web.evaluateJavascript("globalThis.raychatShared && globalThis.raychatShared(" + items + ")", null);
                    }
                });
            }
        }, "raychat-share").start();
    }

    /** Save: the person picks where (Downloads, a cloud folder…); the copy is theirs and outlives the chat. */
    private void startSave(String path, String name, String mime) {
        saving = new String[]{path, name};
        Intent i = new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                .setType(mime.isEmpty() ? "application/octet-stream" : mime)
                .putExtra(Intent.EXTRA_TITLE, Files.safeName(name));
        try {
            startActivityForResult(i, SAVE);
        } catch (ActivityNotFoundException e) {
            saving = null;
            toast("This phone has no app to save files with.");
        }
    }

    private void saveTo(final Uri dest) {
        final String[] s = saving;
        saving = null;
        if (dest == null || s == null || origin == null) return;
        final String o = origin, sec = secret;
        toast("Saving…");
        new Thread(new Runnable() {
            public void run() {
                String msg;
                try (OutputStream out = getContentResolver().openOutputStream(dest, "w")) {
                    if (out == null) throw new IOException("cannot write there");
                    Files.download(o, sec, s[0], out);
                    msg = "Saved " + s[1];
                } catch (IOException | SecurityException e) {
                    try { DocumentsContract.deleteDocument(getContentResolver(), dest); } catch (Exception ignored) { /* best effort: no half file */ }
                    msg = "Could not save: " + (e instanceof IOException ? Files.explain((IOException) e) : "not allowed there");
                }
                final String m = msg;
                runOnUiThread(new Runnable() { public void run() { toast(m); } });
            }
        }, "raychat-save").start();
    }

    private void startOpen(final String path, final String name, final String mime) {
        if (origin == null) return;
        final String o = origin, sec = secret;
        new Thread(new Runnable() {
            public void run() {
                try {
                    final File f = Files.toOpen(MainActivity.this, o, sec, path, name);
                    runOnUiThread(new Runnable() {
                        public void run() {
                            Intent v = new Intent(Intent.ACTION_VIEW)
                                    .setDataAndType(OpenProvider.uriFor(f), mime.isEmpty() ? "application/octet-stream" : mime)
                                    .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
                            try {
                                startActivity(Intent.createChooser(v, "Open with"));
                            } catch (ActivityNotFoundException e) {
                                toast("No app on this phone opens this kind of file.");
                            }
                        }
                    });
                } catch (final IOException e) {
                    runOnUiThread(new Runnable() { public void run() { toast("Could not open: " + Files.explain(e)); } });
                }
            }
        }, "raychat-open").start();
    }

    private void toast(String s) { Toast.makeText(this, s, Toast.LENGTH_LONG).show(); }

    /** A /file/ path of the backend, as the page gives it; anything else is refused. */
    private static String filePath(String url) {
        return url != null && url.startsWith("/file/") && !url.contains("..") ? url : null;
    }

    /** What the page may ask of Android: share an export, save or open a received file, call audio. */
    final class AndroidBridge {
        /** A call's audio starts (speaker or not) or stops; see callAudio. */
        @JavascriptInterface
        public void callAudio(final boolean on, final boolean speaker) {
            runOnUiThread(new Runnable() { public void run() { MainActivity.this.callAudio(on, speaker); } });
        }

        /** The call screen opened or closed; see overLock. */
        @JavascriptInterface
        public void callScreen(final boolean shown) {
            runOnUiThread(new Runnable() { public void run() { overLock(shown, false); } });
        }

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

        @JavascriptInterface
        public void saveFile(String url, final String name, final String mime) {
            final String p = filePath(url);
            if (p == null) return;
            runOnUiThread(new Runnable() { public void run() { startSave(p, String.valueOf(name), mime == null ? "" : mime); } });
        }

        @JavascriptInterface
        public void openFile(String url, final String name, final String mime) {
            final String p = filePath(url);
            if (p == null) return;
            runOnUiThread(new Runnable() { public void run() { startOpen(p, String.valueOf(name), mime == null ? "" : mime); } });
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
        if (callAudioOn) callAudio(false, false); // the page and its call are going away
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
