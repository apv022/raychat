package app.raychat;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.util.Log;

import org.json.JSONException;
import org.json.JSONObject;

import java.io.IOException;

/**
 * The ring notification's Decline button: stops the ring at once and declines the call through
 * the running backend (raychat.end_call, as the page's Decline does), so the caller sees
 * "declined" and the person's other devices stop ringing too. Not exported: only Raychat's own
 * notification reaches it.
 */
public class CallReceiver extends BroadcastReceiver {
    static final String DECLINE = "app.raychat.action.DECLINE";

    @Override
    public void onReceive(Context c, Intent i) {
        if (!DECLINE.equals(i.getAction())) return;
        final String call = i.getStringExtra("call");
        if (call == null || call.isEmpty()) return;
        Notifier.stopRing(c, call);
        final String[] ep = Backend.endpoint();
        if (ep == null) return; // no backend: nothing rings here any more either
        final PendingResult done = goAsync();
        new Thread(new Runnable() {
            public void run() {
                try {
                    Files.action(ep[0], ep[1], "raychat.end_call", new JSONObject().put("id", call).put("reason", "declined"));
                } catch (IOException | JSONException e) {
                    Log.w("raychat", "decline: " + e.getMessage());
                } finally {
                    done.finish();
                }
            }
        }, "raychat-decline").start();
    }
}
