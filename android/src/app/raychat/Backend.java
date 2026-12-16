package app.raychat;

import android.content.Context;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;

import org.json.JSONException;
import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.File;
import java.io.IOException;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

/**
 * The Raychat binary (lib/&lt;abi&gt;/libraychat.so, the same Go program Sol runs on desktop) in
 * external mode: started with Sol's loopback API address and this app's token, it keeps the
 * device key in files/data, serves the UI on a free loopback port (its "RAYCHAT_LISTEN" line),
 * and reports new messages and calls ("RAYCHAT_NOTIFY") and read conversations ("RAYCHAT_READ")
 * on stdout, which become notifications. One process per app process; RaychatService keeps it running.
 *
 * Secrets: the token and the per-run UI secret reach the child through its environment, never
 * argv (other users of /proc see argv) or logs; the child unsets them at once. Stdout carries
 * message text and is never logged. Stderr carries no secrets (the Go app never logs message
 * text, keys or bodies) and goes to logcat.
 */
final class Backend {
    /** Exit status of the binary when Sol refused the token. */
    static final int EXIT_UNAUTHORIZED = 3;

    interface Listener {
        /** The UI is served at url; the WebView must send the secret as the raychat_ui cookie. */
        void ready(String url, String secret);
        /** The process could not start or stopped; code is its exit status (-1: did not run). */
        void stopped(int code);
    }

    private static Backend running;
    private static final List<Listener> listeners = new ArrayList<>();
    private static final Handler main = new Handler(Looper.getMainLooper());

    private final Process proc;
    private final String secret;
    private final Context app;
    private volatile String url;
    private volatile int exit = Integer.MIN_VALUE;

    private Backend(Context app, Process proc, String secret) {
        this.app = app;
        this.proc = proc;
        this.secret = secret;
    }

    /** Starts the binary unless it is already running. */
    static synchronized void start(Context c, String api, String token) {
        if (running != null && running.exit == Integer.MIN_VALUE) return;
        Context app = c.getApplicationContext();
        String secret = randomHex(32);
        File bin = new File(app.getApplicationInfo().nativeLibraryDir, "libraychat.so");
        File data = new File(app.getFilesDir(), "data");
        if (!data.isDirectory() && !data.mkdirs()) Log.w("raychat", "cannot make the data directory");
        ProcessBuilder pb = new ProcessBuilder(bin.getPath());
        Map<String, String> env = pb.environment();
        env.clear();
        env.put("SOL_API", api);
        env.put("SOL_APP_TOKEN", token);
        env.put("SOL_APP_DATA", data.getPath());
        env.put("RAYCHAT_UI_SECRET", secret);
        env.put("HOME", app.getFilesDir().getPath());
        env.put("TMPDIR", app.getCacheDir().getPath());
        pb.directory(app.getFilesDir());
        try {
            running = new Backend(app, pb.start(), secret);
        } catch (IOException e) {
            Log.e("raychat", "cannot start the backend: " + e.getMessage());
            running = null;
            main.post(new Runnable() { public void run() { notifyStopped(null, -1); } });
            return;
        }
        running.watch();
    }

    /** Stops the binary; its listeners are not told (whoever stops it knows). */
    static synchronized void stop() {
        if (running != null) {
            Backend b = running;
            running = null;
            b.proc.destroy();
        }
    }

    /** The running backend's {url, secret}, or null: for the call notification's Decline button. */
    static synchronized String[] endpoint() {
        Backend b = running;
        return b == null || b.url == null ? null : new String[]{b.url, b.secret};
    }

    /** Adds l and tells it the current state at once (on the main thread). */
    static synchronized void addListener(final Listener l) {
        if (!listeners.contains(l)) listeners.add(l);
        final Backend b = running;
        if (b != null && b.url != null) {
            main.post(new Runnable() { public void run() { if (has(l) && running == b) l.ready(b.url, b.secret); } });
        }
    }

    static synchronized void removeListener(Listener l) { listeners.remove(l); }

    private static synchronized boolean has(Listener l) { return listeners.contains(l); }

    private static synchronized List<Listener> snapshot() { return new ArrayList<>(listeners); }

    private static synchronized boolean current(Backend b) { return running == b; }

    private static void notifyStopped(Backend b, int code) {
        if (b != null && !current(b)) return; // an old process that was replaced or stopped on purpose
        synchronized (Backend.class) { if (b != null) running = null; }
        for (Listener l : snapshot()) l.stopped(code);
    }

    private void line(String line) {
        if (line.startsWith("RAYCHAT_LISTEN 127.0.0.1:")) {
            if (url != null) return;
            url = "http://" + line.substring("RAYCHAT_LISTEN ".length()).trim();
            main.post(new Runnable() {
                public void run() {
                    if (!current(Backend.this)) return;
                    for (Listener l : snapshot()) l.ready(url, secret);
                }
            });
        } else if (line.startsWith("RAYCHAT_NOTIFY ")) {
            try {
                JSONObject o = new JSONObject(line.substring("RAYCHAT_NOTIFY ".length()));
                String kind = o.optString("kind", ""), peer = o.getString("peer"), name = o.optString("name", "Someone");
                if (kind.equals("call")) {
                    Notifier.call(app, o.getString("id"), peer, name, o.optBoolean("video"), o.optBoolean("can_answer"));
                } else if (kind.equals("call_gone")) {
                    Notifier.callGone(app, o.getString("id"), peer, name, o.optBoolean("video"), o.optBoolean("missed"));
                } else if (kind.isEmpty()) {
                    Notifier.message(app, peer, name, o.getString("text"));
                }
            } catch (JSONException e) {
                Log.w("raychat", "bad notify line"); // never the line itself: it holds message text
            }
        } else if (line.startsWith("RAYCHAT_READ ")) {
            Notifier.read(app, line.substring("RAYCHAT_READ ".length()).trim());
        }
    }

    private void watch() {
        Thread out = new Thread(new Runnable() {
            public void run() {
                try (BufferedReader r = new BufferedReader(new InputStreamReader(proc.getInputStream(), StandardCharsets.UTF_8))) {
                    String l;
                    while ((l = r.readLine()) != null) line(l);
                } catch (IOException ignored) {
                    // the process ended
                }
                int code;
                try { code = proc.waitFor(); } catch (InterruptedException e) { code = -1; }
                exit = code;
                url = null;
                Log.i("raychat", "backend exited with status " + code);
                final int fc = code;
                main.post(new Runnable() { public void run() { notifyStopped(Backend.this, fc); } });
            }
        }, "raychat-out");
        out.setDaemon(true);
        out.start();
        Thread err = new Thread(new Runnable() {
            public void run() {
                try (BufferedReader r = new BufferedReader(new InputStreamReader(proc.getErrorStream(), StandardCharsets.UTF_8))) {
                    String l;
                    while ((l = r.readLine()) != null) Log.i("raychat", l);
                } catch (IOException ignored) {
                    // the process ended
                }
            }
        }, "raychat-err");
        err.setDaemon(true);
        err.start();
    }

    static String randomHex(int n) {
        byte[] b = new byte[n];
        new SecureRandom().nextBytes(b);
        StringBuilder s = new StringBuilder(n * 2);
        for (byte x : b) s.append(String.format("%02x", x & 0xff));
        return s.toString();
    }
}
