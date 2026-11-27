package app.raychat;

import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.ServiceInfo;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;

/**
 * Keeps the Raychat backend running while Raychat is connected, so new messages notify even
 * with the app closed: a foreground service (Android stops background processes otherwise) with
 * a minimal-importance notification. If the backend stops (Sol was restarting, say) it is
 * started again with backoff, 5 s doubling to 5 min; if Sol refused the token, the service
 * forgets it, says so, and stops.
 */
public class RaychatService extends Service implements Backend.Listener {
    private final Handler handler = new Handler(Looper.getMainLooper());
    private long backoff = 5000;
    private final Runnable retry = new Runnable() { public void run() { launch(); } };

    /** Starts (or pokes) the service when Raychat is connected. */
    static void start(Context c) {
        if (connected(c)) c.startForegroundService(new Intent(c, RaychatService.class));
    }

    static SharedPreferences prefs(Context c) { return c.getSharedPreferences("sol", MODE_PRIVATE); }

    static boolean connected(Context c) {
        return prefs(c).getString("api", null) != null && prefs(c).getString("token", null) != null;
    }

    @Override
    public void onCreate() {
        super.onCreate();
        Notifier.channels(this);
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(Notifier.RUNNING_ID, Notifier.running(this), ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE);
        } else {
            startForeground(Notifier.RUNNING_ID, Notifier.running(this));
        }
        Backend.addListener(this);
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (!connected(this)) {
            stopSelf();
            return START_NOT_STICKY;
        }
        launch();
        return START_STICKY;
    }

    private void launch() {
        handler.removeCallbacks(retry);
        if (!connected(this)) {
            stopSelf();
            return;
        }
        Backend.start(this, prefs(this).getString("api", ""), prefs(this).getString("token", ""));
    }

    @Override
    public void ready(String url, String secret) { backoff = 5000; }

    @Override
    public void stopped(int code) {
        if (code == Backend.EXIT_UNAUTHORIZED) {
            prefs(this).edit().remove("api").remove("token").apply();
            Notifier.disconnected(this);
            stopSelf();
            return;
        }
        handler.removeCallbacks(retry);
        handler.postDelayed(retry, backoff);
        backoff = Math.min(backoff * 2, 5 * 60 * 1000);
    }

    @Override
    public void onDestroy() {
        handler.removeCallbacks(retry);
        Backend.removeListener(this);
        Backend.stop();
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) { return null; }
}
